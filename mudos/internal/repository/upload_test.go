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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUploadURLs(t *testing.T) {
	policy := DefaultUploadPolicy()
	for raw, want := range map[string]string{
		"https://example.com/a/b.git":      "https://example.com/a/b.git",
		"https://Example.COM:443/a/b.git/": "https://example.com/a/b.git",
		"https://8.8.8.8/a":                "https://8.8.8.8/a",
	} {
		if got, err := canonicalUploadURL(raw, policy.port, policy.allowed); err != nil || got != want {
			t.Errorf("%s: %q, %v", raw, got, err)
		}
	}
	local := t.TempDir()
	for _, bad := range []string{
		"", "http://example.com/a", "ssh://git@example.com/a", "git@example.com:a/b.git", "file:///srv/repo", local,
		"git://example.com/a", "ext::sh -c id", "-oProxyCommand=x", "https://user@example.com/a", "https://user:pw@example.com/a",
		"https://example.com:8443/a", "https://example.com/a?token=1", "https://example.com/a#x", "https://example.com/%2e%2e/a",
		"https://example.com", "https://example.com/a/../b", "https://example.com/a\\b", "https://localhost/a", "https://x.localhost/a", "https://intranet/a",
		"https://127.0.0.1/a", "https://10.0.0.1/a", "https://169.254.169.254/a", "https://100.64.0.1/a",
		"https://[::1]/a", "https://[::ffff:127.0.0.1]/a", "https://example.com/a b",
	} {
		if got, err := canonicalUploadURL(bad, policy.port, policy.allowed); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestUploadRefNames(t *testing.T) {
	for _, ok := range []string{"main", "v1.0.0", "release/2", "dev_x"} {
		if err := checkRefName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "-b", "--upload-pack=x", "HEAD~1", "main^", "a..b", "refs/pull/1/head", "refs/heads/main", "a b", "a:b", "*",
		strings.Repeat("a", 40), strings.Repeat("A1", 32), "x.lock", "x/", "@{-1}",
	} {
		if err := checkRefName(bad); err == nil {
			t.Errorf("%q accepted", bad)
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
		if g.redirect != "" && strings.HasPrefix(r.URL.Path, "/moved.git/") {
			http.Redirect(w, r, g.redirect+strings.TrimPrefix(r.URL.Path, "/moved.git")+"?"+r.URL.RawQuery, http.StatusFound)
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
	bare := filepath.Join(g.root, name+".git")
	run(g.t, g.root, "clone", "-q", "--bare", work, bare)
	run(g.t, work, "remote", "add", "origin", bare)
	return work, g.server.URL + "/" + name + ".git"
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
	policy.allowed = func(a netip.Addr) bool { g.checked.Add(1); return a.IsLoopback() }
	policy.extraEnv = []string{"GIT_SSL_CAINFO=" + g.caFile}
	return &Uploader{StagingDir: filepath.Join(g.t.TempDir(), "staging"), Host: "mud.example.com",
		BuiltinIDs: []string{"forgotten-space"}, Policy: policy}
}

func uploadManifest(id, publisher string) string {
	return fmt.Sprintf(`{"manifest_version":1,"world_id":%q,"version":"1.0.0","name":"U","requires":{"driver_api":1},"publisher":%q}`, id, publisher)
}

const alicePublisher = "alice@mud.example.com"

func alice(address, ref string) UploadRequest {
	return UploadRequest{AccountID: "id-alice", AccountName: "alice", URL: address, Ref: ref}
}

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

func TestUploadFirstVersionAndUpdate(t *testing.T) {
	g := newGitServer(t)
	work, address := g.publish("w", map[string]string{
		"manifest.json": uploadManifest("alice-world", alicePublisher), "chapters/one.md": "story",
	})
	u := g.uploader()

	first, err := u.Fetch(context.Background(), alice(address, "main"))
	if err != nil {
		t.Fatal(err)
	}
	// git 若繞過代理，位址檢查與下載上限都不會生效
	if g.checked.Load() == 0 {
		t.Fatal("git did not go through the download proxy")
	}
	want := Registration{WorldID: "alice-world", OwnerID: "id-alice", URL: address}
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

	// 以附註標籤更新同一個世界
	writeFiles(t, work, map[string]string{"new.c": "// v2"})
	commit := commitAll(t, work, "v2")
	run(t, work, "tag", "-a", "-m", "v2", "v2")
	run(t, work, "push", "-q", "origin", "main", "v2")
	next, err := u.Fetch(context.Background(), UploadRequest{AccountID: "id-alice", AccountName: "alice", Ref: "v2", Existing: &want})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if next.Registration != want || next.Ref != "refs/tags/v2" || next.Commit != commit {
		t.Errorf("update = %+v %s %s", next.Registration, next.Ref, next.Commit)
	}
}

func TestUploadOwnership(t *testing.T) {
	g := newGitServer(t)
	u := g.uploader()
	publish := func(name, manifest string) string {
		_, address := g.publish(name, map[string]string{"manifest.json": manifest})
		return address
	}
	mine := publish("mine", uploadManifest("alice-world", alicePublisher))
	rejected(t, u, alice(publish("none", goodManifest), "main"), "publisher 必須是")
	rejected(t, u, alice(publish("bob", uploadManifest("x", "bob@mud.example.com")), "main"), "publisher 必須是")
	rejected(t, u, alice(publish("otherhost", uploadManifest("x", "alice@evil.example.com")), "main"), "publisher 必須是")
	for i, id := range []string{"platform", "worlds", "forgotten-space"} {
		rejected(t, u, alice(publish(fmt.Sprint("reserved", i), uploadManifest(id, alicePublisher)), "main"), "保留名稱或內建世界")
	}

	registered := &Registration{WorldID: "alice-world", OwnerID: "id-alice", URL: mine}
	before := g.requests.Load()
	// 另一個帳號，即使儲存庫寫著他的名字
	rejected(t, u, UploadRequest{AccountID: "id-bob", AccountName: "bob", Ref: "main", Existing: registered}, "只有擁有者")
	// 更新不能換位址
	rejected(t, u, UploadRequest{AccountID: "id-alice", AccountName: "alice", URL: mine, Ref: "main", Existing: registered}, "不能更換")
	if g.requests.Load() != before {
		t.Error("ownership failures must not contact the repository")
	}
	// 同一儲存庫改了 world_id
	other := &Registration{WorldID: "first-name", OwnerID: "id-alice", URL: mine}
	rejected(t, u, UploadRequest{AccountID: "id-alice", AccountName: "alice", Ref: "main", Existing: other}, "要更新的世界是")
}

func TestUploadOnlyBranchesAndTags(t *testing.T) {
	g := newGitServer(t)
	work, address := g.publish("w", map[string]string{"manifest.json": uploadManifest("w", alicePublisher)})
	u := g.uploader()
	rejected(t, u, alice(address, run(t, work, "rev-parse", "HEAD")), "不接受 commit 編號")
	rejected(t, u, alice(address, "HEAD"), "找不到分支或標籤")
	rejected(t, u, alice(address, "missing"), "找不到分支或標籤")
	run(t, work, "tag", "main")
	run(t, work, "push", "-q", "origin", "refs/tags/main")
	rejected(t, u, alice(address, "main"), "同時是分支與標籤")
}

func TestUploadSizeAndContentLimits(t *testing.T) {
	g := newGitServer(t)
	noise := make([]byte, 600<<10) // 無法壓縮
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	_, big := g.publish("big", map[string]string{"manifest.json": uploadManifest("w", alicePublisher), "chapters/art.bin": string(noise)})
	_, bomb := g.publish("bomb", map[string]string{"manifest.json": uploadManifest("w", alicePublisher), "zeros.txt": strings.Repeat("0", 600<<10)})
	_, many := g.publish("many", map[string]string{"manifest.json": uploadManifest("w", alicePublisher), "a": "", "b": "", "c": ""})
	linkWork := newRepo(t, map[string]string{"manifest.json": uploadManifest("w", alicePublisher)})
	if err := os.Symlink("/etc/passwd", filepath.Join(linkWork, "leak")); err != nil {
		t.Skip("symlinks not supported")
	}
	commitAll(t, linkWork, "link")
	run(t, g.root, "clone", "-q", "--bare", linkWork, filepath.Join(g.root, "link.git"))

	u := g.uploader()
	u.Policy.MaxDownload = 200 << 10
	rejected(t, u, alice(big, "main"), "下載量超過上限")

	u = g.uploader()
	u.Policy.Limits.TotalBytes = 500 << 10
	rejected(t, u, alice(big, "main"), "總大小超過上限")  // chapters/ 也計入
	rejected(t, u, alice(bomb, "main"), "總大小超過上限") // 壓縮後很小，仍以展開大小計算

	u = g.uploader()
	u.Policy.Limits.Files = 3
	rejected(t, u, alice(many, "main"), "檔案數超過上限")

	rejected(t, g.uploader(), alice(g.server.URL+"/link.git", "main"), "不允許符號連結")
}

func TestUploadNetworkIsolation(t *testing.T) {
	g := newGitServer(t)
	_, address := g.publish("w", map[string]string{"manifest.json": uploadManifest("w", alicePublisher)})

	// 正式的位址規則拒絕迴路位址，而且在連到伺服器之前
	u := g.uploader()
	u.Policy.allowed = publicAddress
	host := strings.Replace(address, "127.0.0.1", "localtest.example.invalid", 1)
	before := g.requests.Load()
	if _, err := u.Fetch(context.Background(), alice(address, "main")); err == nil {
		t.Fatal("loopback accepted")
	}
	if _, err := u.Fetch(context.Background(), alice(host, "main")); err == nil {
		t.Fatal("unresolvable host accepted")
	}
	if g.requests.Load() != before {
		t.Fatal("blocked address reached the server")
	}
	assertEmptyStaging(t, u)

	// 不跟隨轉址
	g.redirect = address
	rejected(t, g.uploader(), alice(g.server.URL+"/moved.git", "main"), "git 執行失敗")
	g.redirect = ""

	// 主機的環境變數不得影響抓取：沒有信任測試憑證時，即使主機要求略過驗證也必須失敗
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	u = g.uploader()
	u.Policy.extraEnv = nil
	rejected(t, u, alice(address, "main"), "git 執行失敗")
}

func TestUploadOneAtATimeAndSweep(t *testing.T) {
	u := &Uploader{StagingDir: t.TempDir(), Host: "mud.example.com", Policy: DefaultUploadPolicy()}
	u.busy.Lock()
	if _, err := u.Fetch(context.Background(), alice("https://example.com/a.git", "main")); !errors.Is(err, ErrBusy) {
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
	if _, err := u.Fetch(context.Background(), alice("https://example.com/a.git", "main")); err == nil || !strings.Contains(err.Error(), "磁碟空間不足") {
		t.Errorf("err = %v", err)
	}

	u.Host = ""
	if _, err := u.Fetch(context.Background(), alice("https://example.com/a.git", "main")); err == nil {
		t.Error("accepted without a configured host")
	}
}
