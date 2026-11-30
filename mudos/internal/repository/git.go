package repository

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// scpPattern 比對 user@host:path 形式的 SSH 位址
var scpPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^:]`)

// normalizeSource 檢查儲存庫位址，並將本機路徑轉為絕對路徑。
// 只接受 https、ssh 與本機路徑；認證沿用主機的 Git 設定，位址中不得含密碼。
func normalizeSource(repo string) (string, error) {
	if repo == "" || strings.HasPrefix(repo, "-") || strings.ContainsAny(repo, "\n\r\x00") {
		return "", errors.New("儲存庫位址無效")
	}
	if strings.Contains(repo, "::") { // git 的遠端輔助程式語法，例如 ext::
		return "", errors.New("不支援的傳輸協定")
	}
	if strings.Contains(repo, "://") {
		u, err := url.Parse(repo)
		if err != nil {
			return "", errors.New("儲存庫位址無效")
		}
		_, hasPassword := u.User.Password()
		switch u.Scheme {
		case "https":
			if u.User != nil {
				return "", errors.New("位址中不得含帳號或密碼，請使用主機的 Git 認證設定")
			}
		case "ssh":
			if hasPassword {
				return "", errors.New("位址中不得含密碼，請使用主機的 SSH 金鑰")
			}
		case "file":
		default:
			return "", fmt.Errorf("不支援的傳輸協定 %q（僅 https、ssh、本機路徑）", u.Scheme)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("位址不得含查詢字串")
		}
		return repo, nil
	}
	if scpPattern.MatchString(repo) {
		return repo, nil
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return "", fmt.Errorf("找不到本機儲存庫 %s", repo)
	}
	return abs, nil
}

func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_ALLOW_PROTOCOL=https:ssh:file",
		"GIT_TERMINAL_PROMPT=0", // 需要輸入密碼時直接失敗
	)
	return cmd
}

func git(ctx context.Context, args ...string) ([]byte, error) {
	cmd := gitCommand(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// snapshot 是儲存庫中某個 commit 的內容
type snapshot struct {
	gitDir  string
	commit  string
	entries []entry
	blobs   map[string]string // path → object id
	// command 建立讀取物件用的 git 指令；nil 時使用主機環境
	command func(context.Context, ...string) *exec.Cmd
}

// treeMode 將 git 的檔案模式轉為 checkEntries 使用的類型
func treeMode(mode string) fs.FileMode {
	switch mode {
	case "100644", "100664":
		return 0o644
	case "100755":
		return 0o755
	case "120000":
		return fs.ModeSymlink
	case "160000":
		return fs.ModeIrregular
	}
	return fs.ModeDevice
}

// fetch 取得儲存庫並列出 ref 所指 commit（的 subdir 子目錄）中的檔案。
// 呼叫端負責刪除 workDir。儲存庫本身的下載大小沒有上限。
func fetch(ctx context.Context, repo, ref, subdir, workDir string) (*snapshot, error) {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, ": \n\x00") {
		return nil, errors.New("ref 無效")
	}
	gitDir := filepath.Join(workDir, "repo.git")
	if _, err := git(ctx, "clone", "--bare", "--quiet", "--no-local", "--", repo, gitDir); err != nil {
		return nil, err
	}
	out, err := git(ctx, "--git-dir", gitDir, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("找不到 ref %q", ref)
	}
	s := &snapshot{gitDir: gitDir, commit: strings.TrimSpace(string(out)), blobs: map[string]string{}}

	tree := s.commit
	if subdir != "" && subdir != "." {
		clean := path.Clean(subdir)
		if checkPath(clean) != "" {
			return nil, errors.New("子目錄路徑無效")
		}
		tree += ":" + clean
	}
	listing, err := git(ctx, "--git-dir", gitDir, "ls-tree", "-r", "-z", "-l", "--full-tree", tree)
	if err != nil {
		return nil, fmt.Errorf("讀取目錄 %q 失敗: %w", subdir, err)
	}
	for _, line := range strings.Split(string(listing), "\x00") {
		if line == "" {
			continue
		}
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return nil, fmt.Errorf("無法解析 git 輸出 %q", line)
		}
		e := entry{path: name, mode: treeMode(fields[0])}
		if fields[3] != "-" {
			if e.size, err = strconv.ParseInt(fields[3], 10, 64); err != nil {
				return nil, err
			}
		}
		s.entries = append(s.entries, e)
		s.blobs[name] = fields[2]
	}
	return s, nil
}

// extract 將內容寫到不存在的目錄 dest。直接讀取 Git 物件，不建立工作目錄，
// 因此儲存庫的過濾器與匯出屬性不會生效。須先通過 checkEntries。
func (s *snapshot) extract(ctx context.Context, dest string) (err error) {
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := s.command
	if command == nil {
		command = gitCommand
	}
	cmd := command(ctx, "--git-dir", s.gitDir, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		stdin.Close()
		if err != nil {
			cancel()
		}
		if waitErr := cmd.Wait(); err == nil {
			err = waitErr
		}
	}()

	reader := bufio.NewReader(stdout)
	for _, e := range s.entries {
		if _, err := fmt.Fprintln(stdin, s.blobs[e.path]); err != nil {
			return err
		}
		header, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[1] != "blob" || fields[2] != strconv.FormatInt(e.size, 10) {
			return fmt.Errorf("非預期的 git 物件: %q", header)
		}
		name := filepath.FromSlash(e.path)
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		// O_EXCL：不分大小寫的檔案系統上，名稱衝突時失敗而非覆寫
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, e.mode.Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(f, reader, e.size)
		if closeErr := f.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return copyErr
		}
		if _, err := reader.Discard(1); err != nil { // 物件後的換行
			return err
		}
	}
	return nil
}
