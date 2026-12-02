package platformlink

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"mudos/driver"
	"mudos/internal/emailverify"
	"mudos/internal/gateway"
	"mudos/internal/platform"
	"mudos/internal/signaling"
)

const password = "platform-pass-1"

type server struct {
	t        *testing.T
	url      string
	host     string
	data     string
	accounts string
	stop     func()
}

type options struct {
	world    string
	admins   string
	disabled bool // 不啟用平台認證
	optOut   bool // 世界未宣告 features.platform_auth
}

// startServer 以真實世界啟動完整伺服器；root 保存世界資料與帳號檔，重啟時沿用
func startServer(t *testing.T, root string, o options) *server {
	t.Helper()
	data := filepath.Join(root, o.world)
	drv := driver.New(driver.DriverConfig{MudLibPath: "../../../mudlib/worlds/" + o.world, CommonPath: "../../../mudlib/common", DataPath: data, MasterFile: "master.c", Email: testMail()})
	if err := drv.Start(); err != nil {
		t.Fatal(err)
	}
	hub := signaling.NewHub(drv)
	go hub.Run()
	manifest := gateway.WorldManifest{WorldID: "world-" + strings.Trim(o.world, "_"), Features: map[string]any{}}
	if !o.optOut {
		manifest.Features["platform_auth"] = true
	}
	accounts := filepath.Join(root, "platform", "accounts.json")
	svc, err := Start(Config{
		Options:             Options{Enabled: !o.disabled, Registration: true, Admins: o.admins},
		DefaultAccountsPath: accounts, Hub: hub,
		Worlds: []gateway.WorldRuntime{gateway.NewDriverRuntime(manifest, drv, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) { signaling.HandleWS(hub, w, r) })
	svc.Register(mux)
	srv := httptest.NewServer(mux)
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			svc.Stop()
			srv.Close()
			drv.Stop()
		}
	}
	t.Cleanup(stop)
	return &server{t: t, url: srv.URL, host: strings.TrimPrefix(srv.URL, "http://"), data: data, accounts: accounts, stop: stop}
}

type browser struct {
	s      *server
	client *http.Client
}

func (s *server) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{s: s, client: &http.Client{Jar: jar}}
}

func (b *browser) post(path, body string, want int) {
	b.s.t.Helper()
	resp, err := b.client.Post(b.s.url+path, "application/json", strings.NewReader(body))
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		b.s.t.Fatalf("%s: %d %s, want %d", path, resp.StatusCode, raw, want)
	}
}

func (b *browser) auth(action, name string, want int) {
	b.s.t.Helper()
	b.post("/api/auth/"+action, `{"name":"`+name+`","password":"`+password+`"}`, want)
}

type conn struct {
	t      *testing.T
	ws     *websocket.Conn
	got    chan signaling.Message
	closed chan struct{}
}

func (b *browser) connect() *conn {
	b.s.t.Helper()
	u, _ := url.Parse(b.s.url)
	header := http.Header{"Origin": {b.s.url}}
	for _, c := range b.client.Jar.Cookies(u) {
		header.Add("Cookie", c.Name+"="+c.Value)
	}
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+b.s.host+"/ws", header)
	if err != nil {
		b.s.t.Fatal(err)
	}
	b.s.t.Cleanup(func() { ws.Close() })
	c := &conn{t: b.s.t, ws: ws, got: make(chan signaling.Message, 4096), closed: make(chan struct{})}
	go func() {
		defer close(c.closed)
		for {
			var m signaling.Message
			if ws.ReadJSON(&m) != nil {
				return
			}
			c.got <- m
		}
	}()
	return c
}

// quiet 收集輸出直到靜止
func (c *conn) quiet() string {
	var out strings.Builder
	for {
		select {
		case m := <-c.got:
			if m.Type == "mud_text" && !strings.HasPrefix(strings.TrimSpace(m.Payload), "{") {
				out.WriteString(m.Payload)
			}
		case <-time.After(700 * time.Millisecond):
			return out.String()
		}
	}
}

func (c *conn) say(lines ...string) string {
	var out strings.Builder
	for _, line := range lines {
		if err := c.ws.WriteJSON(signaling.Message{Type: "cmd", Payload: line}); err != nil {
			c.t.Fatal(err)
		}
		out.WriteString(c.quiet())
	}
	return out.String()
}

type save struct {
	Role       string   `json:"role"`
	Password   string   `json:"password"`
	WritePaths []string `json:"write_paths"`
}

// waitSave 等到角色存檔滿足條件
func (s *server) waitSave(id string, ok func(save) bool) save {
	s.t.Helper()
	var v save
	deadline := time.Now().Add(30 * time.Second)
	for {
		raw, err := os.ReadFile(filepath.Join(s.data, "user", id+".o"))
		v = save{}
		if err == nil && json.Unmarshal(raw, &v) == nil && ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("save %s: %s %v", id, raw, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func exists(save) bool { return true }

// until 收集輸出直到出現其中一個標記。密碼運算與建角在 -race 下很慢，
// 不能以輸出靜止判斷結果。
func (c *conn) until(markers ...string) string {
	c.t.Helper()
	var out strings.Builder
	deadline := time.After(60 * time.Second)
	for {
		for _, m := range markers {
			if strings.Contains(out.String(), m) {
				return out.String() + c.quiet()
			}
		}
		select {
		case m := <-c.got:
			if m.Type == "mud_text" {
				out.WriteString(m.Payload)
			}
		case <-deadline:
			c.t.Fatalf("none of %v in %q", markers, out.String())
		}
	}
}

// 測試用的 email 服務：認證碼固定，每個角色用不同的 email
func testMail() *emailverify.Service {
	svc, _ := emailverify.FixedCodeService("123456", "admin@example.test")
	return svc
}

var mailSeq atomic.Int64

// verifyEmail 送出一個新地址與固定認證碼。呼叫時 email 提示應已出現
func verifyEmail(c *conn) string {
	c.t.Helper()
	return c.say(fmt.Sprintf("p%d@example.test", mailSeq.Add(1)), "123456")
}

// waitVerifyEmail 等 email 提示出現再認證
func waitVerifyEmail(c *conn) string {
	c.t.Helper()
	return c.until("email") + verifyEmail(c)
}

const (
	nicknamePrompt = "請輸入您在遊戲中的暱稱"
	enteredWorld   = "登入成功"
)

// play 進入世界並完成建角，回傳過程中的輸出
func play(world string, c *conn) string {
	c.t.Helper()
	if world == "_template" {
		out := c.until("email", "歡迎回來")
		if strings.Contains(out, "email") && !strings.Contains(out, "歡迎回來") {
			out += verifyEmail(c)
		}
		if strings.Contains(out, "帳號建立完成") || strings.Contains(out, "歡迎回來") {
			return out
		}
		return out + c.until("帳號建立完成", "歡迎回來")
	}
	// 看到語言選單後才輸入：進入世界前（例如等待上一個工作階段存檔）的輸入不會被保留
	c.until("Selection:")
	if err := c.ws.WriteJSON(signaling.Message{Type: "cmd", Payload: "2"}); err != nil {
		c.t.Fatal(err)
	}
	out := c.until("email", enteredWorld)
	if !strings.Contains(out, enteredWorld) {
		out += verifyEmail(c)
		if !strings.Contains(out, nicknamePrompt) && !strings.Contains(out, enteredWorld) {
			out += c.until(nicknamePrompt, enteredWorld)
		}
	}
	if !strings.Contains(out, enteredWorld) {
		out += c.say("測試暱稱", "1", "1")
		if !strings.Contains(out, enteredWorld) {
			out += c.until(enteredWorld)
		}
	}
	return out
}

func saveNow(c *conn) { c.ws.Close(); time.Sleep(1500 * time.Millisecond) }

func TestPlatformAccountsInRealWorlds(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space", "_template"} {
		t.Run(world, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			// 世界裡原本就有同名的舊角色，平台帳號不得接手
			legacy := filepath.Join(root, world, "user", "bob.o")
			if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
				t.Fatal(err)
			}
			legacyContent := `{"id":"bob","password":"legacy-password","role":"god"}`
			if err := os.WriteFile(legacy, []byte(legacyContent), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := platform.OpenStore(filepath.Join(root, "platform", "accounts.json"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Create("boss", password); err != nil {
				t.Fatal(err)
			}
			s := startServer(t, root, options{world: world, admins: "boss"})

			// 一般帳號：不詢問帳號密碼；即使是第一個玩家也不是管理者
			alice := s.browser()
			alice.auth("register", "alice", 200)
			c := alice.connect()
			out := play(world, c)
			if strings.Contains(out, "請輸入密碼") || strings.Contains(out, "輸入您的帳號") {
				t.Errorf("world asked for credentials: %q", out)
			}
			created := s.waitSave("alice", exists)
			if created.Role == "god" || created.Password != "" || slices.Contains(created.WritePaths, "/") {
				t.Errorf("new platform character: %+v", created)
			}
			saveNow(c)

			// 再次連線直接進入同一角色
			again := alice.connect()
			if out := play(world, again); strings.Contains(out, nicknamePrompt) {
				t.Errorf("second visit asked to create again: %q", out)
			}
			saveNow(again)

			bob := s.browser()
			bob.auth("register", "bob", 200)
			bc := bob.connect()
			play(world, bc)
			s.waitSave("bob_2", exists)
			if raw, _ := os.ReadFile(legacy); string(raw) != legacyContent {
				t.Errorf("legacy save was modified: %s", raw)
			}
			saveNow(bc)

			boss := s.browser()
			boss.auth("register", "boss", 403) // 管理者名稱不能自行註冊
			boss.auth("login", "boss", 200)
			ac := boss.connect()
			play(world, ac)
			s.waitSave("boss", func(v save) bool { return v.Role == "god" })
			saveNow(ac)

			list, _ := store.List()
			got := map[string]string{}
			for _, a := range list {
				got[a.Name] = a.Characters["world-"+strings.Trim(world, "_")]
			}
			if got["alice"] != "alice" || got["bob"] != "bob_2" || got["boss"] != "boss" {
				t.Errorf("bindings: %v", got)
			}
			s.stop()

			// 從管理者設定移除後重新登入：降級並收回根目錄寫入權限
			demoted := startServer(t, root, options{world: world})
			b := demoted.browser()
			b.auth("login", "boss", 200)
			dc := b.connect()
			play(world, dc)
			saveNow(dc)
			demoted.waitSave("boss", func(v save) bool { return v.Role != "god" && !slices.Contains(v.WritePaths, "/") })
			demoted.stop()

			// 停用平台認證後，平台建立的角色沒有世界密碼可用
			plain := startServer(t, root, options{world: world, disabled: true})
			for _, guess := range []string{"", "0", password} {
				pc := plain.browser().connect()
				if world != "_template" {
					pc.until("Selection:")
					pc.say("2")
				} else {
					pc.until("account name", "帳號")
				}
				out := pc.say("alice", guess, guess)
				time.Sleep(3 * time.Second) // 否定檢查：讓密碼比對有時間完成
				out += pc.quiet()
				if strings.Contains(out, "登入成功") || strings.Contains(out, "歡迎回來") {
					t.Errorf("logged into a platform character with world password %q: %q", guess, out)
				}
			}
		})
	}
}

func TestPlatformAuthIsOnByDefault(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	o := RegisterFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if !o.Enabled || !o.Registration || o.Admins != "" {
		t.Fatalf("defaults: %+v", o)
	}
}

// 未啟用平台認證時，第一個註冊者不得自動取得管理者權限
func TestFirstWorldRegistrationIsNotAdmin(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space", "_template"} {
		t.Run(world, func(t *testing.T) {
			t.Parallel()
			s := startServer(t, t.TempDir(), options{world: world, disabled: true})
			c := s.browser().connect()
			if world != "_template" {
				c.until("Selection:")
			} else {
				c.until("account name", "帳號")
			}
			if world == "_template" {
				c.say("firstuser", "FirstPass!1", "FirstPass!1")
				verifyEmail(c)
			} else {
				c.say("2", "firstuser", "FirstPass!1")
				verifyEmail(c)
				c.say("暱稱", "1", "1")
			}
			v := s.waitSave("firstuser", exists)
			if v.Role == "god" || slices.Contains(v.WritePaths, "/") {
				t.Errorf("first registrant: %+v", v)
			}
		})
	}
}

// 世界未宣告支援時，仍使用自己的登入流程
func TestWorldWithoutPlatformSupportKeepsItsLogin(t *testing.T) {
	s := startServer(t, t.TempDir(), options{world: "_template", optOut: true})
	b := s.browser()
	b.auth("register", "carol", 200)
	c := b.connect()
	if out := c.quiet(); !strings.Contains(out, "account name") && !strings.Contains(out, "帳號") {
		t.Errorf("expected the world's own prompt: %q", out)
	}
}
