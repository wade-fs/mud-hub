package repository

// 玩家上傳世界的取得與檢查。規則與作者、同意的設計見 docs/world-publishing.md。
//
// 這條路徑和 worldctl 分開：worldctl 的位址由主機管理者提供，可使用主機的 Git 認證；
// 這裡的位址來自任何登入的玩家，儲存庫內容與分支名稱來自遠端，一律視為不可信。
//
// 誰貼網址不代表任何身分：作者是 GitHub 儲存庫的擁有者；能否併入由儲存庫的內容決定
// （manifest 的 publish），只有能修改儲存庫的人能加上或移除。
// 通過檢查只代表內容的形式合格，世界程式仍然沒有沙盒。

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mudos/internal/manifest"
)

// defaultGitMemory 依 docs/world-publishing.md 記載的實測決定
const defaultGitMemory = 64 << 20

// UploadPolicy 是上傳的限制
type UploadPolicy struct {
	// Limits 套用在該版本的所有檔案，不排除任何目錄
	Limits Limits
	// MaxDownload 是單次抓取可下載的位元組上限
	MaxDownload int64
	// Timeout 是單次抓取的總時間上限
	Timeout time.Duration
	// ReserveFree 是抓取後磁碟仍須保留給存檔的空間；0 表示不檢查
	ReserveFree int64
	// GitMemory 是每個 git 程序能配置的記憶體上限（只在 Unix）；0 表示不限制
	GitMemory int64

	// 以下只供測試替換
	host     string
	port     uint16
	allowed  func(netip.Addr) bool
	extraEnv []string
}

// DefaultUploadPolicy 回傳預設限制
func DefaultUploadPolicy() UploadPolicy {
	const total = 50 << 20
	return UploadPolicy{
		Limits:      Limits{Files: 5_000, FileBytes: 20 << 20, TotalBytes: total},
		MaxDownload: total + 5<<20, // 加上通訊協定與 TLS 的額外負擔
		Timeout:     2 * time.Minute,
		ReserveFree: 200 << 20,
		GitMemory:   defaultGitMemory,
		host:        repositoryHost,
		port:        443,
		allowed:     publicAddress,
	}
}

// reservedWorldIDs 是資料目錄中另有用途的名稱
var reservedWorldIDs = []string{"platform", "worlds"}

// repositoryHost 是唯一接受的代管平台：作者由它的網址結構決定
const repositoryHost = "github.com"

// Registration 是一個上傳世界的登記資料。三者在第一次併入後固定。
type Registration struct {
	WorldID string `json:"world_id"`
	// Author 是 GitHub 儲存庫擁有者（取自網址）
	Author string `json:"author"`
	// URL 是正規化的儲存庫位址；同一位址就是同一個世界
	URL string `json:"url"`
}

// UploadRequest 是一次併入或更新。版本一律是儲存庫的預設分支，請求者無法指定。
type UploadRequest struct {
	// URL 只在併入時提供；更新一律使用登記的位址
	URL string
	// Existing 是要更新的世界
	Existing *Registration
}

// ErrNoConsent 表示儲存庫沒有（或撤回了）併入本伺服器的標記
var ErrNoConsent = errors.New("儲存庫沒有同意併入本站")

// ConsentError 是缺少同意標記的錯誤。URL 讓呼叫端能找出已併入的世界。
type ConsentError struct {
	URL, Want, Found string
}

func (e *ConsentError) Error() string {
	return fmt.Sprintf("%v: %v。manifest.json 要有 \"publish\": %q（目前是 %q）", ErrRules, ErrNoConsent, e.Want, e.Found)
}

// Unwrap 讓 errors.Is 同時認得 ErrRules 與 ErrNoConsent
func (e *ConsentError) Unwrap() []error { return []error{ErrRules, ErrNoConsent} }

// Candidate 是已取得並通過檢查、尚未生效的版本
type Candidate struct {
	Registration Registration
	Ref          string // 完整名稱，例如 refs/tags/v1
	Commit       string
	Manifest     manifest.Manifest
	// Dir 是檔案所在的暫存目錄，Close 之後即刪除
	Dir  string
	work string
}

// Close 丟棄暫存檔案
func (c *Candidate) Close() { _ = os.RemoveAll(c.work) }

// Uploader 取得玩家上傳的世界。同一時間只進行一個抓取。
type Uploader struct {
	// StagingDir 是專用的暫存目錄，Sweep 會清空其中的抓取目錄
	StagingDir string
	// Host 是本伺服器的公開主機名稱，來自伺服器設定（不可取自請求標頭）
	Host string
	// BuiltinIDs 是映像內建世界的 world_id，不可被上傳使用
	BuiltinIDs []string
	Policy     UploadPolicy

	busy sync.Mutex
}

// ErrBusy 表示另一個抓取正在進行
var ErrBusy = errors.New("另一個世界正在上傳，請稍後再試")

const workPrefix = "upload-"

// Sweep 刪除先前中斷所留下的暫存目錄。伺服器啟動時呼叫。
func (u *Uploader) Sweep() error {
	u.busy.Lock()
	defer u.busy.Unlock()
	entries, err := os.ReadDir(u.StagingDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), workPrefix) {
			if err := os.RemoveAll(filepath.Join(u.StagingDir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

var (
	// GitHub 的帳號與儲存庫名稱（轉成小寫之後）
	authorPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)
	repoNamePattern = regexp.MustCompile(`^[a-z0-9._-]{1,100}$`)
	branchPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
)

// canonicalRepoURL 只接受 https://github.com/<擁有者>/<儲存庫>，回傳唯一的寫法與擁有者。
// GitHub 不分大小寫，一律轉成小寫，同一個儲存庫才只會是一個世界。
func canonicalRepoURL(raw, host string, port uint16) (canonical, author string, err error) {
	invalid := func(why string) (string, string, error) { return "", "", fmt.Errorf("%w: %s", ErrRules, why) }
	expected := "只接受 https://" + repositoryHost + "/<帳號>/<儲存庫> 這種網址"
	if raw == "" || len(raw) > 500 || strings.IndexFunc(raw, func(r rune) bool { return r <= 0x20 || r > 0x7e }) >= 0 {
		return invalid("儲存庫位址無效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" {
		return invalid(expected)
	}
	if u.User != nil {
		return invalid("位址中不得含帳號或密碼，只支援公開儲存庫")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "%\\") {
		return invalid("位址不得含查詢字串、片段或跳脫字元")
	}
	if !strings.EqualFold(u.Hostname(), host) {
		return invalid(expected)
	}
	if p := u.Port(); p != "" && p != strconv.Itoa(int(port)) {
		return invalid("不支援自訂埠號")
	}
	parts := strings.Split(strings.ToLower(strings.TrimSuffix(u.Path, "/")), "/")
	if len(parts) != 3 || parts[0] != "" {
		return invalid(expected + "（不要附上分支或子目錄的路徑）")
	}
	author, name := parts[1], strings.TrimSuffix(parts[2], ".git")
	if !authorPattern.MatchString(author) || !repoNamePattern.MatchString(name) || name == "." || name == ".." {
		return invalid(expected)
	}
	authority := strings.ToLower(host)
	if port != 443 {
		authority += ":" + strconv.Itoa(int(port))
	}
	return "https://" + authority + "/" + author + "/" + name, author, nil
}

// uploadGit 以隔離的環境執行 git
type uploadGit struct {
	memory int64
	work   string
	config []string
	env    []string
}

// newUploadGit 從空白環境開始：主機的 git 設定、認證與代理變數都不得影響抓取
func newUploadGit(work, proxyURL string, extra []string) *uploadGit {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + work,
		"TMPDIR=" + work,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_ALLOW_PROTOCOL=https",
		"GIT_TERMINAL_PROMPT=0",
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"), "TEMP="+work, "TMP="+work)
	}
	return &uploadGit{
		work: work,
		env:  append(env, extra...),
		config: []string{
			"-c", "http.proxy=" + proxyURL,
			"-c", "credential.helper=",
			"-c", "http.followRedirects=false",
			"-c", "fetch.fsckObjects=true",
			// git 與伺服器在同一個記憶體限制內。大檔案改用串流處理，並限制執行緒與快取
			// （執行緒數預設依主機 CPU 數，容器的 CPU 限制不會反映在上面）
			"-c", "core.bigFileThreshold=1m",
			"-c", "pack.threads=1",
			"-c", "core.deltaBaseCacheLimit=8m",
			"-c", "core.packedGitWindowSize=8m",
			"-c", "core.packedGitLimit=64m",
		},
	}
}

func (g *uploadGit) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := limitedGit(ctx, g.memory, append(slices.Clone(g.config), args...))
	cmd.Env = g.env
	cmd.Dir = g.work
	// 逾時後子程序仍可能握著管線；代理關閉會讓它們結束
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// limitedBuffer 只保留前 max 位元組
type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (g *uploadGit) run(ctx context.Context, args ...string) (string, error) {
	cmd := g.command(ctx, args...)
	stdout, stderr := &limitedBuffer{max: 64 << 10}, &limitedBuffer{max: 2 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if message := stderr.String(); g.memory > 0 && strings.Contains(message, "Out of memory") {
			return "", fmt.Errorf("%w: 解開這個儲存庫需要的記憶體超過上限（通常是因為很大的檔案，包括不在最新版本大小限制內的內容）", ErrRules)
		}
		return "", fmt.Errorf("git 執行失敗: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// defaultBranch 回傳遠端 HEAD 指向的分支。併入與更新只取這個分支：其他分支、標籤與
// 尚未合併的 PR 都不是儲存庫認定的成果，也不能讓請求者挑選。
func (g *uploadGit) defaultBranch(ctx context.Context, repo string) (string, error) {
	out, err := g.run(ctx, "ls-remote", "--quiet", "--symref", "--", repo, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		target, name, ok := strings.Cut(line, "\t")
		ref, symbolic := strings.CutPrefix(target, "ref: ")
		if !ok || !symbolic || name != "HEAD" {
			continue
		}
		branch, isBranch := strings.CutPrefix(ref, "refs/heads/")
		if !isBranch || !branchPattern.MatchString(branch) || strings.Contains(branch, "..") {
			return "", fmt.Errorf("%w: 不支援這個預設分支名稱 %q", ErrRules, ref)
		}
		return ref, nil
	}
	return "", fmt.Errorf("%w: 儲存庫沒有預設分支（可能是空的）", ErrRules)
}

// list 讀取 commit 的檔案清單。邊讀邊檢查數量與大小：很小的儲存庫可以展開成
// 極大量的路徑，不能先把整份清單讀進記憶體。
func (g *uploadGit) list(ctx context.Context, gitDir, commit string, limits Limits) (*snapshot, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := g.command(ctx, "--git-dir", gitDir, "ls-tree", "-r", "-z", "-l", "--full-tree", commit)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &snapshot{gitDir: gitDir, commit: commit, blobs: map[string]string{}, command: g.command}
	parseErr := parseTree(bufio.NewReaderSize(stdout, 8<<10), s, limits)
	if parseErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, parseErr
	}
	return s, waitErr
}

// parseTree 解析 ls-tree -z -l 的輸出。單筆超過緩衝區大小（過長的路徑）即拒絕。
func parseTree(r *bufio.Reader, s *snapshot, limits Limits) error {
	var total int64
	for {
		raw, err := r.ReadSlice(0)
		if errors.Is(err, io.EOF) && len(raw) == 0 {
			return nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			return fmt.Errorf("%w: 路徑過長", ErrRules)
		}
		if err != nil {
			return err
		}
		meta, name, ok := strings.Cut(string(raw[:len(raw)-1]), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return errors.New("無法解析 git 輸出")
		}
		e := entry{path: name, mode: treeMode(fields[0])}
		if fields[3] != "-" {
			if e.size, err = strconv.ParseInt(fields[3], 10, 64); err != nil {
				return err
			}
		}
		s.entries = append(s.entries, e)
		s.blobs[name] = fields[2]
		if len(s.entries) > limits.Files {
			return fmt.Errorf("%w: 檔案數超過上限 %d", ErrRules, limits.Files)
		}
		if total += e.size; total > limits.TotalBytes {
			return fmt.Errorf("%w: 總大小超過上限 %d 位元組", ErrRules, limits.TotalBytes)
		}
	}
}

func (u *Uploader) checkFreeSpace() error {
	if u.Policy.ReserveFree == 0 {
		return nil
	}
	free, known, err := freeSpace(u.StagingDir)
	if err != nil || !known {
		return err
	}
	// 下載的 pack 與解開的檔案同時存在
	need := u.Policy.ReserveFree + u.Policy.MaxDownload + u.Policy.Limits.TotalBytes
	if free < need {
		return fmt.Errorf("磁碟空間不足：需要 %d 位元組，剩餘 %d", need, free)
	}
	return nil
}

// Fetch 取得並檢查儲存庫預設分支的最新版本。呼叫端必須呼叫回傳值的 Close。
//
// 第一次併入時，呼叫端在登記前還必須在同一把鎖內確認 world_id 尚未被使用；
// 這裡只拒絕保留名稱與內建世界。
func (u *Uploader) Fetch(ctx context.Context, req UploadRequest) (_ *Candidate, err error) {
	if u.Host == "" {
		return nil, errors.New("伺服器未設定公開主機名稱，無法併入世界")
	}
	repo := req.URL
	if prev := req.Existing; prev != nil {
		if req.URL != "" {
			return nil, fmt.Errorf("%w: 更新使用登記的儲存庫位址，不能更換", ErrRules)
		}
		repo = prev.URL
	}
	repo, author, err := canonicalRepoURL(repo, u.Policy.host, u.Policy.port)
	if err != nil {
		return nil, err
	}

	if !u.busy.TryLock() {
		return nil, ErrBusy
	}
	defer u.busy.Unlock()

	if err := os.MkdirAll(u.StagingDir, 0o755); err != nil {
		return nil, err
	}
	if err := u.checkFreeSpace(); err != nil {
		return nil, err
	}
	staging, err := filepath.Abs(u.StagingDir)
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(staging, workPrefix)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(work)
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, u.Policy.Timeout)
	defer cancel()
	proxy, err := startProxy(proxyRules{
		maxBytes: u.Policy.MaxDownload, port: u.Policy.port, allowed: u.Policy.allowed,
		resolve: resolveHost, dial: dialAddress,
	})
	if err != nil {
		return nil, err
	}
	defer proxy.Close()
	g := newUploadGit(work, proxy.URL(), u.Policy.extraEnv)
	g.memory = u.Policy.GitMemory

	// network 在網路步驟失敗時優先回報代理的拒絕原因
	network := func(err error) error {
		if reason := proxy.Err(); reason != nil {
			return reason
		}
		return err
	}
	ref, err := g.defaultBranch(ctx, repo)
	if err != nil {
		return nil, network(err)
	}
	gitDir := filepath.Join(work, "repo.git")
	if _, err := g.run(ctx, "init", "--quiet", "--bare", gitDir); err != nil {
		return nil, err
	}
	if _, err := g.run(ctx, "--git-dir", gitDir, "fetch", "--quiet", "--depth=1", "--no-tags",
		"--no-recurse-submodules", "--", repo, ref); err != nil {
		return nil, network(err)
	}
	if reason := proxy.Err(); reason != nil {
		return nil, reason
	}
	out, err := g.run(ctx, "--git-dir", gitDir, "rev-parse", "--verify", "--quiet", "FETCH_HEAD^{commit}")
	if err != nil {
		return nil, fmt.Errorf("%w: %q 沒有指向 commit", ErrRules, ref)
	}
	snap, err := g.list(ctx, gitDir, strings.TrimSpace(out), u.Policy.Limits)
	if err != nil {
		return nil, err
	}
	if err := checkEntries(snap.entries, u.Policy.Limits); err != nil {
		return nil, err
	}
	dir := filepath.Join(work, "world")
	if err := snap.extract(ctx, dir); err != nil {
		return nil, err
	}
	// 下載的 pack 檢查完即不需要
	if err := os.RemoveAll(gitDir); err != nil {
		return nil, err
	}
	m, err := checkManifest(dir)
	if err != nil {
		return nil, err
	}
	if err := u.checkIdentity(m, repo, req); err != nil {
		return nil, err
	}
	return &Candidate{
		Registration: Registration{WorldID: m.WorldID, Author: author, URL: repo},
		Ref:          ref, Commit: snap.commit, Manifest: m, Dir: dir, work: work,
	}, nil
}

// maxShownMark 是錯誤訊息中顯示儲存庫所寫標記的字數上限：內容由作者決定，且會顯示給其他人
const maxShownMark = 100

func shorten(s string, runes int) string {
	if r := []rune(s); len(r) > runes {
		return string(r[:runes]) + "…"
	}
	return s
}

// checkIdentity 確認儲存庫同意併入本站，而且這個版本是要更新的世界。
// 同意標記每次抓取都檢查：儲存庫移除它之後，就不能再更新。
func (u *Uploader) checkIdentity(m manifest.Manifest, repo string, req UploadRequest) error {
	if !strings.EqualFold(m.Publish, u.Host) {
		return &ConsentError{URL: repo, Want: strings.ToLower(u.Host), Found: shorten(m.Publish, maxShownMark)}
	}
	if req.Existing != nil {
		if m.WorldID != req.Existing.WorldID {
			return fmt.Errorf("%w: 此版本的 world_id 是 %q，要更新的世界是 %q", ErrRules, m.WorldID, req.Existing.WorldID)
		}
		return nil
	}
	taken := func(id string) bool { return strings.EqualFold(id, m.WorldID) }
	if slices.ContainsFunc(reservedWorldIDs, taken) || slices.ContainsFunc(u.BuiltinIDs, taken) {
		return fmt.Errorf("%w: world_id %q 為保留名稱或內建世界", ErrRules, m.WorldID)
	}
	return nil
}
