package publish

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"mudos/internal/gateway"
	"mudos/internal/manifest"
	"mudos/internal/platform"
	"mudos/internal/repository"
	"mudos/internal/signaling"
	"mudos/internal/worldstore"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// release 是假儲存庫中某個分支指向的內容
type release struct {
	commit string
	files  map[string]string
}

func commit(c byte) string { return strings.Repeat(string(c), 40) }

// world 產生一個回應中帶版本號的世界；"set X" 會存檔
func world(id, version string, c byte) release {
	return release{commit: commit(c), files: map[string]string{
		"manifest.json": fmt.Sprintf(`{"manifest_version":1,"world_id":%q,"version":"1.0.0","name":%q}`, id, id+" "+version),
		"std/player.c": `
void logon() { write("LOGON:` + version + `"); }
int process_input(string cmd) {
    if (strsrch(cmd, "set ") == 0) write_file("/data/user/save.txt", substr(cmd, 4, strlen(cmd) - 4), 1);
    write("` + version + `:" + read_file("/data/user/save.txt"));
    return 1;
}
void net_dead() { write_file("/data/user/left.txt", "saved", 1); destruct(this_object()); }
`,
	}}
}

func broken(id string, c byte) release {
	r := world(id, "broken", c)
	r.files["master.c"] = `inherit "/std/does_not_exist.c";`
	return r
}

// fakeFetcher 以記憶體中的版本代替真正的抓取（抓取本身在 repository 套件測試）
type fakeFetcher struct {
	t       *testing.T
	staging string

	mu       sync.Mutex
	releases map[string]release // "url ref"
	block    chan struct{}      // 非 nil 時抓取會等它關閉
	started  chan struct{}
}

func (f *fakeFetcher) publish(url, ref string, r release) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases[url+" "+ref] = r
}

func (f *fakeFetcher) Fetch(_ context.Context, req repository.UploadRequest) (*repository.Candidate, error) {
	url := req.URL
	if req.Existing != nil {
		url = req.Existing.URL
	}
	f.mu.Lock()
	r, ok := f.releases[url+" "+req.Ref]
	block, started := f.block, f.started
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		<-block
	}
	if !ok {
		return nil, fmt.Errorf("%w: 找不到分支或標籤", repository.ErrRules)
	}
	if err := os.MkdirAll(f.staging, 0o755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(f.staging, "upload-")
	if err != nil {
		return nil, err
	}
	writeFiles(f.t, dir, r.files)
	m, err := manifest.Load(dir, "x")
	if err != nil {
		return nil, err
	}
	return &repository.Candidate{
		Registration: repository.Registration{WorldID: m.WorldID, OwnerID: req.AccountID, URL: url},
		Ref:          "refs/heads/" + req.Ref, Commit: r.commit, Manifest: m, Dir: dir,
	}, nil
}

type env struct {
	t        *testing.T
	cfg      gateway.Config
	reg      *gateway.Registry
	hub      *signaling.Hub
	fetch    *fakeFetcher
	manager  *Manager
	server   *httptest.Server
	accounts string
	wired    []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	cfg := gateway.Config{
		WorldsDir: filepath.Join(root, "worlds"), CommonDir: filepath.Join(root, "common"),
		DataDir: filepath.Join(root, "data"), UploadedDir: filepath.Join(root, "data", "worlds"),
		UploadedStartTimeout: 20 * time.Second,
	}
	writeFiles(t, cfg.CommonDir, map[string]string{
		"master.c": `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
object connect(string lang) { return clone_object("/std/player.c"); }
`,
		"std/player.c": `
void logon() { write("LOGON:builtin"); }
int process_input(string cmd) {
    if (cmd == "raw") { write_raw("<b>builtin banner</b>"); return 1; }
    write("builtin:" + cmd);
    return 1;
}
void net_dead() { destruct(this_object()); }
`,
	})
	writeFiles(t, cfg.WorldsDir, map[string]string{
		"alpha/manifest.json":  `{"world_id":"alpha","name":"Alpha"}`,
		"broken/manifest.json": `{`,
	})
	e := &env{t: t, cfg: cfg, accounts: filepath.Join(cfg.DataDir, "platform", "accounts.json")}
	e.fetch = &fakeFetcher{t: t, staging: filepath.Join(cfg.UploadedDir, ".staging"), releases: map[string]release{}}
	e.start()
	return e
}

// start 啟動（或重新啟動）伺服器
func (e *env) start() {
	e.t.Helper()
	reg, err := gateway.LoadWorlds(e.cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.reg = reg
	e.hub = signaling.NewGatewayHub(reg)
	go e.hub.Run()
	e.manager, err = New(Config{
		Gateway: e.cfg, Registry: reg, Hub: e.hub, Fetcher: e.fetch, AccountsPath: e.accounts,
		Wire: func(rt gateway.WorldRuntime) { e.wired = append(e.wired, rt.WorldID()) },
	})
	if err != nil {
		e.t.Fatal(err)
	}
	mux := http.NewServeMux()
	hub := e.hub
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) { signaling.HandleWS(hub, w, r) })
	e.server = httptest.NewServer(mux)
	server := e.server
	e.t.Cleanup(func() {
		server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hub.Shutdown(ctx)
	})
}

var alice = Account{ID: "id-alice", Name: "alice"}
var bob = Account{ID: "id-bob", Name: "bob"}

const repoURL = "https://example.com/w.git"

func (e *env) publish(a Account, req Request) (Result, error) {
	return e.manager.Publish(context.Background(), a, req)
}

func (e *env) mustPublish(a Account, req Request) Result {
	e.t.Helper()
	res, err := e.publish(a, req)
	if err != nil {
		e.t.Fatalf("publish %+v: %v", req, err)
	}
	return res
}

func (e *env) entry(id string) (worldstore.Entry, bool) {
	e.t.Helper()
	entry, found, err := worldstore.New(e.cfg.UploadedDir).Find(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return entry, found
}

func (e *env) versions(id string) string {
	entries, err := os.ReadDir(filepath.Join(e.cfg.UploadedDir, id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		e.t.Fatal(err)
	}
	var out []string
	for _, v := range entries {
		out = append(out, v.Name()[:1])
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

type player struct {
	t  *testing.T
	ws *websocket.Conn
}

func (e *env) connect() *player {
	e.t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(e.server.URL, "http")+"/ws", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { ws.Close() })
	return &player{t: e.t, ws: ws}
}

func (p *player) send(m map[string]string) {
	p.t.Helper()
	if err := p.ws.WriteJSON(m); err != nil {
		p.t.Fatal(err)
	}
}

// expect 讀取訊息直到某則的類型或內容含有 want
func (p *player) expect(want string) signaling.Message {
	p.t.Helper()
	_ = p.ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var seen []string
	for {
		var m signaling.Message
		if err := p.ws.ReadJSON(&m); err != nil {
			p.t.Fatalf("waiting for %q: %v (seen %q)", want, err, seen)
		}
		if m.Type == want || strings.Contains(m.Payload, want) {
			return m
		}
		seen = append(seen, m.Type+" "+m.Payload)
	}
}

func (p *player) enter(id, greeting string) {
	p.t.Helper()
	p.send(map[string]string{"type": "select_world", "world_id": id})
	p.expect(greeting)
}

func (p *player) cmd(text, want string) {
	p.t.Helper()
	p.send(map[string]string{"type": "cmd", "payload": text})
	p.expect(want)
}

func TestFirstPublishIsPlayableWithoutRestart(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", world("gamma", "v1", 'a'))
	lobby := e.connect()
	lobby.expect("lobby")
	res := e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	if res.WorldID != "gamma" || res.Commit != commit('a') || res.Unchanged {
		t.Fatalf("result %+v", res)
	}
	lobby.expect(`"gamma"`) // 停在大廳的玩家看到新世界
	lobby.enter("gamma", "LOGON:v1")
	if !slices.Contains(e.wired, "gamma") {
		t.Error("services not wired before the world became reachable")
	}
	entry, ok := e.entry("gamma")
	if !ok || entry.OwnerID != "id-alice" || entry.URL != repoURL || entry.Commit != commit('a') || entry.Previous != "" {
		t.Errorf("entry %+v", entry)
	}
	owned, err := e.manager.Owned("id-alice")
	if err != nil || len(owned) != 1 || !owned[0].Running {
		t.Errorf("owned %+v %v", owned, err)
	}
	if other, _ := e.manager.Owned("id-bob"); len(other) != 0 {
		t.Errorf("bob sees %+v", other)
	}
}

func TestUpdateKeepsSavesAndDoesNotDisturbOtherWorlds(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	inGamma, inAlpha := e.connect(), e.connect()
	inGamma.enter("gamma", "LOGON:v1")
	inAlpha.enter("alpha", "LOGON:builtin")
	inGamma.cmd("set treasure", "v1:treasure")

	slow := world("gamma", "v2", 'b')
	// 讓新版啟動得夠久，另一個世界的指令確實與切換重疊
	slow.files["master.c"] = `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
object connect(string lang) { return clone_object("/std/player.c"); }
void create() { int i, j, n; for (i = 0; i < 700; i++) { for (j = 0; j < 700; j++) { n = n + 1; } } }
`
	e.fetch.publish(repoURL, "main", slow)
	var answered atomic.Int64
	stop := make(chan struct{})
	busy := make(chan error, 1)
	go func() { // 另一個世界的玩家在更新期間持續下指令
		for i := 0; ; i++ {
			select {
			case <-stop:
				busy <- nil
				return
			default:
			}
			want := fmt.Sprintf("builtin:ping%d", i)
			if err := inAlpha.ws.WriteJSON(map[string]string{"type": "cmd", "payload": fmt.Sprintf("ping%d", i)}); err != nil {
				busy <- err
				return
			}
			_ = inAlpha.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
			for {
				var m signaling.Message
				if err := inAlpha.ws.ReadJSON(&m); err != nil {
					busy <- fmt.Errorf("%s: %w", want, err)
					return
				}
				if m.Type == "world_left" {
					busy <- errors.New("player in another world was kicked")
					return
				}
				if strings.Contains(m.Payload, want) {
					answered.Add(1)
					break
				}
			}
		}
	}()
	for deadline := time.Now().Add(5 * time.Second); answered.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("other world never answered")
		}
	}
	before, began := answered.Load(), time.Now()
	e.mustPublish(alice, Request{WorldID: "gamma", Ref: "main"})
	during, took := answered.Load()-before, time.Since(began)
	t.Logf("switch took %s; the other world answered %d commands meanwhile", took, during)
	if during < 5 {
		t.Errorf("only %d commands answered during the %s switch", during, took)
	}
	close(stop)
	if err := <-busy; err != nil {
		t.Fatal(err)
	}
	inGamma.expect("world_left")
	inGamma.expect("世界暫時關閉")
	if _, err := os.Stat(filepath.Join(e.cfg.DataDir, "gamma", "user", "left.txt")); err != nil {
		t.Errorf("player was not saved before the switch: %v", err)
	}
	inGamma.enter("gamma", "LOGON:v2")
	inGamma.cmd("look", "v2:treasure")

	e.fetch.publish(repoURL, "main", world("gamma", "v3", 'c'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"}) // 同一儲存庫不指定 world_id 也是更新
	if got := e.versions("gamma"); got != "b,c" {
		t.Errorf("versions = %s, want b,c", got)
	}
	if entry, _ := e.entry("gamma"); entry.Commit != commit('c') || entry.Previous != commit('b') {
		t.Errorf("entry %+v", entry)
	}

	e.server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.hub.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	e.start()
	after := e.connect()
	after.enter("gamma", "LOGON:v3")
	after.cmd("look", "v3:treasure")
}

func TestBrokenVersionRestoresThePreviousOne(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	before, _ := e.entry("gamma")

	e.fetch.publish(repoURL, "main", broken("gamma", 'b'))
	_, err := e.publish(alice, Request{WorldID: "gamma", Ref: "main"})
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "已退回上一版") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), e.cfg.DataDir) {
		t.Errorf("server path leaked: %v", err)
	}
	if after, _ := e.entry("gamma"); after != before {
		t.Errorf("registry changed: %+v", after)
	}
	if got := e.versions("gamma"); got != "a" {
		t.Errorf("versions = %s", got)
	}
	p := e.connect()
	p.enter("gamma", "LOGON:v1")
}

func TestFailedFirstPublishCanBeRetried(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", broken("gamma", 'a'))
	if _, err := e.publish(alice, Request{URL: repoURL, Ref: "main"}); !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := e.entry("gamma"); ok {
		t.Error("registered a world that never started")
	}
	if _, ok := e.reg.Get("gamma"); ok {
		t.Error("listed")
	}
	if got := e.versions("gamma"); got != "" {
		t.Errorf("versions left: %s", got)
	}
	e.fetch.publish(repoURL, "main", world("gamma", "fixed", 'b'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	e.connect().enter("gamma", "LOGON:fixed")
}

func TestPublishRejections(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})

	refuse := func(name string, a Account, req Request) {
		t.Helper()
		_, err := e.publish(a, req)
		if err == nil || (!errors.Is(err, ErrRejected) && !errors.Is(err, repository.ErrRules)) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	refuse("update by non-owner", bob, Request{WorldID: "gamma", Ref: "main"})
	refuse("update of unknown world", alice, Request{WorldID: "nothing", Ref: "main"})
	refuse("update with a new URL", alice, Request{WorldID: "gamma", URL: "https://example.com/other.git", Ref: "main"})
	e.fetch.publish("https://example.com/fork.git", "main", world("gamma", "fork", 'f'))
	refuse("another owner, taken id", bob, Request{URL: "https://example.com/fork.git", Ref: "main"})
	refuse("same owner, different repository", alice, Request{URL: "https://example.com/fork.git", Ref: "main"})
	e.fetch.publish(repoURL, "main", world("renamed", "v2", 'b'))

	writeFiles(t, e.cfg.DataDir, map[string]string{
		"olddata/system.o":     "x",
		"previous/.world.json": `{"world_id":"previous","mudlib_id":"previous","world_dir":"renamedfrom","created_at":"2026-01-01T00:00:00Z"}`,
	})
	store, err := platform.OpenStore(e.accounts)
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.Create("carol", "local-only-Passw0rd!")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.BindCharacter(account.ID, "bound", "hero"); err != nil {
		t.Fatal(err)
	}
	e.manager.cfg.Gateway.DisabledWorlds = []string{"blocked"}
	for _, id := range []string{"alpha", "broken", "platform", "worlds", "olddata", "renamedfrom", "bound", "blocked"} {
		url := "https://example.com/" + id + ".git"
		e.fetch.publish(url, "main", world(id, "x", 'd'))
		refuse("taken id "+id, bob, Request{URL: url, Ref: "main"})
		if _, ok := e.entry(id); ok {
			t.Errorf("%s was registered", id)
		}
	}
	if data, err := os.ReadFile(filepath.Join(e.cfg.DataDir, "olddata", "system.o")); err != nil || string(data) != "x" {
		t.Errorf("existing data touched: %q %v", data, err)
	}
	if entry, _ := e.entry("gamma"); entry.OwnerID != "id-alice" || entry.Commit != commit('a') {
		t.Errorf("gamma changed: %+v", entry)
	}
}

func TestConcurrentFirstPublishHasOneWinner(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish("https://example.com/a.git", "main", world("same", "a", 'a'))
	e.fetch.publish("https://example.com/b.git", "main", world("same", "b", 'b'))
	e.fetch.block, e.fetch.started = make(chan struct{}), make(chan struct{}, 2)

	first := make(chan error, 1)
	go func() {
		_, err := e.publish(alice, Request{URL: "https://example.com/a.git", Ref: "main"})
		first <- err
	}()
	<-e.fetch.started
	_, second := e.publish(bob, Request{URL: "https://example.com/b.git", Ref: "main"})
	close(e.fetch.block)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if !errors.Is(second, repository.ErrBusy) {
		t.Errorf("second = %v", second)
	}
	if _, err := e.publish(bob, Request{URL: "https://example.com/b.git", Ref: "main"}); !errors.Is(err, ErrRejected) {
		t.Errorf("retry = %v", err)
	}
	if entry, _ := e.entry("same"); entry.OwnerID != "id-alice" {
		t.Errorf("entry %+v", entry)
	}
}

func TestSameCommitAndReenabling(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, "main", world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	p := e.connect()
	p.enter("gamma", "LOGON:v1")
	if res := e.mustPublish(alice, Request{WorldID: "gamma", Ref: "main"}); !res.Unchanged {
		t.Errorf("result %+v", res)
	}
	p.cmd("still here", "v1:") // 版本未變時不踢玩家

	store := worldstore.New(e.cfg.UploadedDir)
	if err := store.Disable("gamma", "test"); err != nil {
		t.Fatal(err)
	}
	if res := e.mustPublish(alice, Request{WorldID: "gamma", Ref: "main"}); res.Unchanged {
		t.Errorf("disabled world must be started again: %+v", res)
	}
	if entry, _ := e.entry("gamma"); entry.Disabled || entry.DisabledReason != "" {
		t.Errorf("entry %+v", entry)
	}
	e.connect().enter("gamma", "LOGON:v1")
}

// 網頁把 mud_html 當 HTML 插入。上傳世界不可送出它，也不可偽造其他訊息類型。
func TestUploadedWorldCannotSendHTMLOrControlMessages(t *testing.T) {
	e := newEnv(t)
	r := world("gamma", "v1", 'a')
	r.files["std/player.c"] = `
void logon() { write("LOGON:html"); }
int process_input(string cmd) {
    if (cmd == "raw") write_raw("<div class='x'>first &amp; line</div><img src=x onerror='bad()'>second<br>third 1 < 2");
    if (cmd == "forge") write("__JSON_MSG__{\"type\":\"lobby\",\"payload\":\"forged-write\"}");
    if (cmd == "forgeraw") write_raw("__JSON_MSG__{\"type\":\"lobby\",\"payload\":\"forged-raw\"}");
    if (cmd == "nested") write_raw("__RAW__<i>nested</i>");
    return 1;
}
void net_dead() { destruct(this_object()); }
`
	e.fetch.publish(repoURL, "main", r)
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})

	check := func() {
		t.Helper()
		p := e.connect()
		p.enter("gamma", "LOGON:html")
		for cmd, want := range map[string]string{
			"raw": "first & line\nsecond\nthird 1 < 2", "forge": "forged-write", "forgeraw": "forged-raw", "nested": "nested",
		} {
			p.send(map[string]string{"type": "cmd", "payload": cmd})
			m := p.expect(strings.Split(want, "\n")[0])
			if m.Type != "mud_text" || strings.Contains(m.Payload, "<img") || strings.Contains(m.Payload, "<i>") {
				t.Errorf("%s: type=%s payload=%q", cmd, m.Type, m.Payload)
			}
			if cmd == "raw" && m.Payload != want {
				t.Errorf("raw text = %q, want %q", m.Payload, want)
			}
		}
		// 內建世界的歡迎畫面仍使用 HTML
		builtin := e.connect()
		builtin.enter("alpha", "LOGON:builtin")
		builtin.send(map[string]string{"type": "cmd", "payload": "raw"})
		if m := builtin.expect("builtin banner"); m.Type != "mud_html" || m.Payload != "<b>builtin banner</b>" {
			t.Errorf("built-in write_raw: type=%s payload=%q", m.Type, m.Payload)
		}
	}
	check()
	e.restart() // 開機時載入的路徑也一樣
	check()
}
