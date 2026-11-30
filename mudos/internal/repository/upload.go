package repository

// 玩家上傳世界的取得與檢查。規則與擁有權設計見 docs/world-publishing.md。
//
// 這條路徑和 worldctl 分開：worldctl 的位址由主機管理者提供，可使用主機的 Git 認證；
// 這裡的位址與分支名稱來自任何登入的玩家，一律視為不可信。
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

	// 以下只供測試替換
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
		port:        443,
		allowed:     publicAddress,
	}
}

// reservedWorldIDs 是資料目錄中另有用途的名稱
var reservedWorldIDs = []string{"platform", "worlds"}

// Registration 是一個上傳世界的登記資料。world_id、擁有者與位址在第一次上傳後固定。
type Registration struct {
	WorldID string `json:"world_id"`
	// OwnerID 是平台帳號的穩定 ID（不是可顯示的名稱）
	OwnerID string `json:"owner_id"`
	URL     string `json:"url"`
}

// UploadRequest 是一次發佈
type UploadRequest struct {
	AccountID   string
	AccountName string
	// URL 只在第一次上傳時提供；更新一律使用登記的位址
	URL string
	// Ref 是分支或標籤名稱
	Ref string
	// Existing 是要更新的世界；nil 表示第一次上傳
	Existing *Registration
}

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

// PublisherName 是帳號在本伺服器上傳時，manifest 的 publisher 應有的值
func (u *Uploader) PublisherName(account string) string {
	return strings.ToLower(account + "@" + u.Host)
}

// canonicalUploadURL 只接受不含認證資訊的 https 位址
func canonicalUploadURL(raw string, port uint16, allowed func(netip.Addr) bool) (string, error) {
	invalid := func(why string) (string, error) { return "", fmt.Errorf("%w: %s", ErrRules, why) }
	if raw == "" || len(raw) > 500 || strings.IndexFunc(raw, func(r rune) bool { return r <= 0x20 || r > 0x7e }) >= 0 {
		return invalid("儲存庫位址無效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.Hostname() == "" {
		return invalid("只接受 https 位址")
	}
	if u.User != nil {
		return invalid("位址中不得含帳號或密碼，只支援公開儲存庫")
	}
	// 檢查原始字串：u.Path 是解碼後的結果，%2e%2e 在那裡已經變成 ..
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "%\\") || slices.Contains(strings.Split(u.Path, "/"), "..") {
		return invalid("位址不得含查詢字串、片段或跳脫字元")
	}
	if p := u.Port(); p != "" && p != strconv.Itoa(int(port)) {
		return invalid("不支援自訂埠號")
	}
	host := strings.ToLower(u.Hostname())
	if a, err := netip.ParseAddr(host); err == nil {
		// IP 位址在代理中仍會再檢查；這裡先給出清楚的錯誤
		if !allowed(a) {
			return invalid("不允許連線到此位址")
		}
	} else if host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return invalid("需要公網主機名稱")
	}
	if strings.Contains(u.Host, "[") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && p != "443" {
		host += ":" + p
	}
	path := strings.TrimRight(u.Path, "/")
	if path == "" {
		return invalid("位址缺少儲存庫路徑")
	}
	return "https://" + host + path, nil
}

var refNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
var objectIDPattern = regexp.MustCompile(`^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// checkRefName 只接受分支或標籤的短名稱。完整 ref（例如 refs/pull/…）與 commit 編號一律拒絕：
// 有些代管平台能經由儲存庫取得他人的 commit，那會讓 publisher 檢查失效。
func checkRefName(name string) error {
	if !refNamePattern.MatchString(name) || objectIDPattern.MatchString(name) ||
		strings.HasPrefix(name, "refs/") || strings.Contains(name, "..") || strings.Contains(name, "//") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") {
		return fmt.Errorf("%w: 請指定分支或標籤名稱（不接受 commit 編號）", ErrRules)
	}
	return nil
}

// uploadGit 以隔離的環境執行 git
type uploadGit struct {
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
		},
	}
}

func (g *uploadGit) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append(slices.Clone(g.config), args...)...)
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
		return "", fmt.Errorf("git 執行失敗: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// resolveRef 將名稱對應到唯一的分支或標籤
func (g *uploadGit) resolveRef(ctx context.Context, repo, name string) (string, error) {
	branch, tag := "refs/heads/"+name, "refs/tags/"+name
	out, err := g.run(ctx, "ls-remote", "--quiet", "--", repo, branch, tag)
	if err != nil {
		return "", err
	}
	var found []string
	for _, line := range strings.Split(out, "\n") {
		if _, ref, ok := strings.Cut(line, "\t"); ok && (ref == branch || ref == tag) {
			found = append(found, ref)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w: 找不到分支或標籤 %q", ErrRules, name)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%w: %q 同時是分支與標籤，請改名其中一個", ErrRules, name)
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

// Fetch 取得並檢查一個版本。呼叫端必須呼叫回傳值的 Close。
//
// 第一次上傳時，呼叫端在登記前還必須在同一把鎖內確認 world_id 尚未被使用；
// 這裡只拒絕保留名稱與內建世界。
func (u *Uploader) Fetch(ctx context.Context, req UploadRequest) (_ *Candidate, err error) {
	if u.Host == "" {
		return nil, errors.New("伺服器未設定公開主機名稱，無法上傳世界")
	}
	if req.AccountID == "" || req.AccountName == "" {
		return nil, errors.New("需要登入平台帳號")
	}
	repo := req.URL
	if prev := req.Existing; prev != nil {
		if prev.OwnerID != req.AccountID {
			return nil, fmt.Errorf("%w: 只有擁有者能更新世界 %q", ErrRules, prev.WorldID)
		}
		if req.URL != "" {
			return nil, fmt.Errorf("%w: 更新使用登記的儲存庫位址，不能更換", ErrRules)
		}
		repo = prev.URL
	}
	if repo, err = canonicalUploadURL(repo, u.Policy.port, u.Policy.allowed); err != nil {
		return nil, err
	}
	if err := checkRefName(req.Ref); err != nil {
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

	// network 在網路步驟失敗時優先回報代理的拒絕原因
	network := func(err error) error {
		if reason := proxy.Err(); reason != nil {
			return reason
		}
		return err
	}
	ref, err := g.resolveRef(ctx, repo, req.Ref)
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
		return nil, fmt.Errorf("%w: %q 沒有指向 commit", ErrRules, req.Ref)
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
	if err := u.checkIdentity(m, req); err != nil {
		return nil, err
	}
	return &Candidate{
		Registration: Registration{WorldID: m.WorldID, OwnerID: req.AccountID, URL: repo},
		Ref:          ref, Commit: snap.commit, Manifest: m, Dir: dir, work: work,
	}, nil
}

// checkIdentity 確認這個版本屬於上傳者與要更新的世界
func (u *Uploader) checkIdentity(m manifest.Manifest, req UploadRequest) error {
	if want := u.PublisherName(req.AccountName); !strings.EqualFold(m.Publisher, want) {
		return fmt.Errorf("%w: manifest 的 publisher 必須是 %q，才能證明你能修改這個儲存庫（目前是 %q）",
			ErrRules, want, m.Publisher)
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
