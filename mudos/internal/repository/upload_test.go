package repository

import (
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRepositoryURLs(t *testing.T) {
	policy := DefaultUploadPolicy()
	const want = "https://github.com/wade-fs/my.world_1"
	// 同一個儲存庫的各種寫法都得到同一個位址，才會是同一個世界
	for _, raw := range []string{
		want, want + ".git", want + "/", want + ".git/", "https://github.com:443/wade-fs/my.world_1",
		"https://GitHub.COM/Wade-FS/My.World_1.GIT",
	} {
		got, author, err := canonicalRepoURL(raw, policy.host, policy.port)
		if err != nil || got != want || author != "wade-fs" {
			t.Errorf("%s: %q %q %v", raw, got, author, err)
		}
	}
	local := t.TempDir()
	for _, bad := range []string{
		"", "http://github.com/a/b", "ssh://git@github.com/a/b", "git@github.com:a/b.git", "file:///srv/repo", local,
		"git://github.com/a/b", "ext::sh -c id", "-oProxyCommand=x", "https://user@github.com/a/b", "https://user:pw@github.com/a/b",
		"https://github.com:8443/a/b", "https://github.com/a/b?token=1", "https://github.com/a/b#x", "https://github.com/a/%2e%2e",
		"https://github.com", "https://github.com/a", "https://github.com/a/b/tree/dev", "https://github.com//b",
		"https://github.com/a//", "https://github.com/a/..", "https://github.com/a/.git", "https://github.com/../b",
		"https://github.com/-a/b", "https://github.com/a_b/c", "https://github.com/a/b\\c", "https://github.com/a/b c",
		"https://github.com/a/" + strings.Repeat("b", 480),
		// 作者由網址結構決定，因此只接受 github.com 本身
		"https://gitlab.com/a/b", "https://www.github.com/a/b", "https://github.com.evil.example/a/b",
		"https://evil.example/github.com/a", "https://raw.githubusercontent.com/a/b", "https://127.0.0.1/a/b", "https://[::1]/a/b",
	} {
		if got, _, err := canonicalRepoURL(bad, policy.host, policy.port); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

// gitServer 是本機的 HTTPS git 伺服器，讓測試走與正式相同的抓取路徑
type gitServer struct {
	t        *testing.T
	root     string
	server   *httptest.Server
	caFile   string
	requests atomic.Int64
	checked  atomic.Int64 // 代理檢查位址的次數
	redirect string
}

func newGitServer(t *testing.T) *gitServer {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend not available")
	}
	g := &gitServer{t: t, root: t.TempDir()}
	handler := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + g.root, "GIT_HTTP_EXPORT_ALL=1"}}
	g.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.requests.Add(1)
		if g.redirect != "" && strings.HasPrefix(r.URL.Path, "/tester/moved/") {
			http.Redirect(w, r, g.redirect+strings.TrimPrefix(r.URL.Path, "/tester/moved")+"?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(g.server.Close)
	g.caFile = filepath.Join(t.TempDir(), "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: g.server.Certificate().Raw})
	if err := os.WriteFile(g.caFile, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	return g
}

// publish 建立一個工作儲存庫與伺服器上的對應副本
func (g *gitServer) publish(name string, files map[string]string) (work, address string) {
	g.t.Helper()
	work = newRepo(g.t, files)
	bare := filepath.Join(g.root, "tester", name)
	run(g.t, g.root, "clone", "-q", "--bare", work, bare)
	run(g.t, work, "remote", "add", "origin", bare)
	return work, g.server.URL + "/tester/" + name
}

func (g *gitServer) uploader() *Uploader {
	g.t.Helper()
	address, err := url.Parse(g.server.URL)
	if err != nil {
		g.t.Fatal(err)
	}
	_, portText, err := net.SplitHostPort(address.Host)
	if err != nil {
		g.t.Fatal(err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		g.t.Fatal(err)
	}
	policy := DefaultUploadPolicy()
	policy.ReserveFree = 0
	policy.port = uint16(port)
	policy.host = address.Hostname()
	policy.allowed = func(a netip.Addr) bool { g.checked.Add(1); return a.IsLoopback() }
	policy.extraEnv = []string{"GIT_SSL_CAINFO=" + g.caFile}
	return &Uploader{StagingDir: filepath.Join(g.t.TempDir(), "staging"), Host: "mud.example.com",
		BuiltinIDs: []string{"forgotten-space"}, Policy: policy}
}

// uploadManifest 的 publish 是儲存庫同意併入的伺服器
func uploadManifest(id, publish string) string {
	return fmt.Sprintf(`{"manifest_version":1,"world_id":%q,"version":"1.0.0","name":"U","requires":{"driver_api":1},"publish":%q}`, id, publish)
}

const consent = "mud.example.com"

func request(address string) UploadRequest { return UploadRequest{URL: address} }

func assertEmptyStaging(t *testing.T, u *Uploader) {
	t.Helper()
	entries, err := os.ReadDir(u.StagingDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("staging not empty: %v", entries)
	}
}

func rejected(t *testing.T, u *Uploader, req UploadRequest, want string) {
	t.Helper()
	c, err := u.Fetch(context.Background(), req)
	if err == nil {
		c.Close()
		t.Fatalf("accepted, want error containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
	assertEmptyStaging(t, u)
}

func TestUploadTakesTheDefaultBranch(t *testing.T) {
	g := newGitServer(t)
	work, address := g.publish("w", map[string]string{
		"manifest.json": uploadManifest("some-world", "MUD.example.com"), "chapters/one.md": "story",
	})
	u := g.uploader()

	first, err := u.Fetch(context.Background(), request(address+".git"))
	if err != nil {
		t.Fatal(err)
	}
	// git 若繞過代理，位址檢查與下載上限都不會生效
	if g.checked.Load() == 0 {
		t.Fatal("git did not go through the download proxy")
	}
	// 作者是儲存庫擁有者，與誰提交請求無關
	want := Registration{WorldID: "some-world", Author: "tester", URL: address}
	if first.Registration != want || first.Ref != "refs/heads/main" || first.Commit != run(t, work, "rev-parse", "HEAD") {
		t.Errorf("candidate = %+v %s %s", first.Registration, first.Ref, first.Commit)
	}
	if data, err := os.ReadFile(filepath.Join(first.Dir, "chapters/one.md")); err != nil || string(data) != "story" {
		t.Errorf("content: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(first.Dir, ".git")); err == nil {
		t.Error(".git extracted")
	}
	first.Close()
	assertEmptyStaging(t, u)

	writeFiles(t, work, map[string]string{"new.c": "// v2"})
	released := commitAll(t, work, "v2")
	run(t, work, "push", "-q", "origin", "main")
	// 其他分支與標籤（以及尚未合併的內容）不會被取用
	run(t, work, "checkout", "-q", "-b", "dev")
	writeFiles(t, work, map[string]string{"unmerged.c": "// dev"})
	commitAll(t, work, "dev")
	run(t, work, "tag", "v9")
	run(t, work, "push", "-q", "origin", "dev", "v9")
	next, err := u.Fetch(context.Background(), UploadRequest{Existing: &want})
	if err != nil {
		t.Fatal(err)
	}
	if next.Registration != want || next.Ref != "refs/heads/main" || next.Commit != released {
		t.Errorf("update = %+v %s %s", next.Registration, next.Ref, next.Commit)
	}
	next.Close()

	// 儲存庫改用另一個預設分支後跟著改
	bare := filepath.Join(g.root, "tester", "w")
	run(t, bare, "symbolic-ref", "HEAD", "refs/heads/dev")
	moved, err := u.Fetch(context.Background(), UploadRequest{Existing: &want})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Ref != "refs/heads/dev" {
		t.Errorf("ref = %s", moved.Ref)
	}
	moved.Close()

	run(t, bare, "symbolic-ref", "HEAD", "refs/heads/gone")
	rejected(t, u, request(address), "沒有預設分支")
}

func TestUploadNeedsTheRepositorysConsent(t *testing.T) {
	g := newGitServer(t)
	u := g.uploader()
	publish := func(name, manifest string) string {
		_, address := g.publish(name, map[string]string{"manifest.json": manifest})
		return address
	}
	for name, manifest := range map[string]string{
		"none":      goodManifest,
		"empty":     uploadManifest("x", ""),
		"otherhost": uploadManifest("x", "evil.example.com"),
		"account":   uploadManifest("x", "alice@mud.example.com"),
	} {
		address := publish(name, manifest)
		_, err := u.Fetch(context.Background(), request(address+".git"))
		var noConsent *ConsentError
		if !errors.As(err, &noConsent) || !errors.Is(err, ErrRules) || !errors.Is(err, ErrNoConsent) ||
			noConsent.URL != address || !strings.Contains(err.Error(), `"publish": "mud.example.com"`) {
			t.Errorf("%s: %v", name, err)
		}
		assertEmptyStaging(t, u)
	}
	// 標記內容由作者決定，訊息只顯示開頭
	_, err := u.Fetch(context.Background(), request(publish("long", uploadManifest("x", strings.Repeat("長", 5000)))))
	var long *ConsentError
	if !errors.As(err, &long) || len([]rune(long.Found)) != maxShownMark+1 || len(err.Error()) > 1000 {
		t.Errorf("long mark: %v", err)
	}
	for i, id := range []string{"platform", "worlds", "forgotten-space"} {
		rejected(t, u, request(publish(fmt.Sprint("reserved", i), uploadManifest(id, consent))), "保留名稱或內建世界")
	}

	mine := publish("mine", uploadManifest("some-world", consent))
	registered := &Registration{WorldID: "some-world", Author: "tester", URL: mine}
	before := g.requests.Load()
	// 更新不能換位址
	rejected(t, u, UploadRequest{URL: mine, Existing: registered}, "不能更換")
	if g.requests.Load() != before {
		t.Error("refused request must not contact the repository")
	}
	// 同一儲存庫改了 world_id
	other := &Registration{WorldID: "first-name", Author: "tester", URL: mine}
	rejected(t, u, UploadRequest{Existing: other}, "要更新的世界是")
}

func TestUploadSizeAndContentLimits(t *testing.T) {
	g := newGitServer(t)
	noise := make([]byte, 600<<10) // 無法壓縮
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	_, big := g.publish("big", map[string]string{"manifest.json": uploadManifest("w", consent), "chapters/art.bin": string(noise)})
	_, bomb := g.publish("bomb", map[string]string{"manifest.json": uploadManifest("w", consent), "zeros.txt": strings.Repeat("0", 600<<10)})
	_, many := g.publish("many", map[string]string{"manifest.json": uploadManifest("w", consent), "a": "", "b": "", "c": ""})
	linkWork := newRepo(t, map[string]string{"manifest.json": uploadManifest("w", consent)})
	if err := os.Symlink("/etc/passwd", filepath.Join(linkWork, "leak")); err != nil {
		t.Skip("symlinks not supported")
	}
	commitAll(t, linkWork, "link")
	run(t, g.root, "clone", "-q", "--bare", linkWork, filepath.Join(g.root, "tester", "link"))

	u := g.uploader()
	u.Policy.MaxDownload = 200 << 10
	rejected(t, u, request(big), "下載量超過上限")

	u = g.uploader()
	u.Policy.Limits.TotalBytes = 500 << 10
	rejected(t, u, request(big), "總大小超過上限")  // chapters/ 也計入
	rejected(t, u, request(bomb), "總大小超過上限") // 壓縮後很小，仍以展開大小計算

	u = g.uploader()
	u.Policy.Limits.Files = 3
	rejected(t, u, request(many), "檔案數超過上限")

	rejected(t, g.uploader(), request(g.server.URL+"/tester/link"), "不允許符號連結")
}

// 很小的下載可能需要大量記憶體才能解開（彼此相似的大檔案以差異儲存）。
// git 與伺服器在同一個記憶體限制內，必須由 git 自己失敗，不能等到系統終止整個服務。
func TestUploadGitMemoryIsLimited(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit is only verified on Linux")
	}
	if DefaultUploadPolicy().GitMemory <= 0 {
		t.Fatal("no default git memory limit")
	}
	g := newGitServer(t)
	big := make([]byte, 96<<20)
	_, bomb := g.publish("bomb", map[string]string{
		"manifest.json": uploadManifest("w", consent),
		"a.bin":         string(big), "b.bin": "x" + string(big[1:]), "c.bin": "y" + string(big[1:]),
	})
	u := g.uploader()
	u.Policy.GitMemory = 48 << 20
	rejected(t, u, request(bomb), "需要的記憶體超過上限")
}

func TestUploadNetworkIsolation(t *testing.T) {
	g := newGitServer(t)
	_, address := g.publish("w", map[string]string{"manifest.json": uploadManifest("w", consent)})

	// 正式的位址規則拒絕迴路位址，而且在連到伺服器之前
	u := g.uploader()
	u.Policy.allowed = publicAddress
	host := strings.Replace(address, "127.0.0.1", "localtest.example.invalid", 1)
	before := g.requests.Load()
	if _, err := u.Fetch(context.Background(), request(address)); err == nil {
		t.Fatal("loopback accepted")
	}
	u.Policy.host = "localtest.example.invalid"
	if _, err := u.Fetch(context.Background(), request(host)); err == nil {
		t.Fatal("unresolvable host accepted")
	}
	if g.requests.Load() != before {
		t.Fatal("blocked address reached the server")
	}
	assertEmptyStaging(t, u)

	// 不跟隨轉址
	g.redirect = address
	rejected(t, g.uploader(), request(g.server.URL+"/tester/moved"), "git 執行失敗")
	g.redirect = ""

	// 主機的環境變數不得影響抓取：沒有信任測試憑證時，即使主機要求略過驗證也必須失敗
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	u = g.uploader()
	u.Policy.extraEnv = nil
	rejected(t, u, request(address), "git 執行失敗")
}

func TestUploadOneAtATimeAndSweep(t *testing.T) {
	u := &Uploader{StagingDir: t.TempDir(), Host: "mud.example.com", Policy: DefaultUploadPolicy()}
	u.busy.Lock()
	if _, err := u.Fetch(context.Background(), request("https://github.com/a/b")); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v", err)
	}
	u.busy.Unlock()

	writeFiles(t, u.StagingDir, map[string]string{workPrefix + "old/file": "x", "keep/file": "y"})
	if err := u.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.StagingDir, workPrefix+"old")); !errors.Is(err, os.ErrNotExist) {
		t.Error("leftover not removed")
	}
	if _, err := os.Stat(filepath.Join(u.StagingDir, "keep/file")); err != nil {
		t.Error("unrelated directory removed")
	}

	u.Policy.ReserveFree = 1 << 62
	if _, err := u.Fetch(context.Background(), request("https://github.com/a/b")); err == nil || !strings.Contains(err.Error(), "磁碟空間不足") {
		t.Errorf("err = %v", err)
	}

	u.Host = ""
	if _, err := u.Fetch(context.Background(), request("https://github.com/a/b")); err == nil {
		t.Error("accepted without a configured host")
	}
}
