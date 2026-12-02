package signaling

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/emailverify"
)

type loginWorld struct {
	t    *testing.T
	h    *Hub
	data string
	n    int
}

// testMail 是固定認證碼的 email 服務，讓測試能走完建角的認證步驟
func testMail() *emailverify.Service {
	svc, _ := emailverify.FixedCodeService("123456", "admin@example.test")
	return svc
}

type loginConn struct {
	w  *loginWorld
	c  *Client
	id string
}

func startLoginWorld(t *testing.T, world string) *loginWorld {
	t.Helper()
	data := t.TempDir()
	d := driver.New(driver.DriverConfig{MudLibPath: "../../../mudlib/worlds/" + world, CommonPath: "../../../mudlib/common", DataPath: data, MasterFile: "master.c", Email: testMail()})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Stop)
	h := NewHub(d)
	go h.Run()
	return &loginWorld{t: t, h: h, data: data}
}

// settle 收集輸出直到靜止
func (c *loginConn) settle() string {
	var out strings.Builder
	for {
		select {
		case m := <-c.c.Send:
			if text := strings.TrimSpace(m.Payload); m.Type == "mud_text" && !strings.HasPrefix(text, "{") {
				out.WriteString(m.Payload)
			}
		case <-time.After(700 * time.Millisecond):
			return out.String()
		}
	}
}

func (c *loginConn) say(lines ...string) string {
	var out strings.Builder
	for _, line := range lines {
		c.w.h.forward <- Message{Type: "cmd", From: c.id, Payload: line}
		out.WriteString(c.settle())
	}
	return out.String()
}

// expect 送出一行後等到出現 want 之一為止。密碼比對很慢（尤其在 -race 下），
// 不能以輸出靜止判斷結果。
func (c *loginConn) expect(line string, want ...string) string {
	c.w.t.Helper()
	c.w.h.forward <- Message{Type: "cmd", From: c.id, Payload: line}
	var out strings.Builder
	deadline := time.After(60 * time.Second)
	for {
		select {
		case m := <-c.c.Send:
			if m.Type == "mud_text" {
				out.WriteString(m.Payload)
			}
			for _, w := range want {
				if strings.Contains(out.String(), w) {
					return out.String() + c.settle()
				}
			}
		case <-deadline:
			c.w.t.Fatalf("after %q: none of %v in %q", line, want, out.String())
		}
	}
}

// login 回傳送出密碼後的輸出；結果必定是成功或密碼錯誤
func (c *loginConn) login(password string) string {
	c.w.t.Helper()
	return c.expect(password, loggedIn, wrongPassword)
}

// connect 建立連線並選擇語言
func (w *loginWorld) connect() *loginConn {
	w.n++
	c := &loginConn{w: w, id: "conn" + strings.Repeat("x", w.n)}
	c.c = &Client{ID: c.id, Username: "Anonymous", Send: make(chan Message, 4096)}
	w.h.register <- c.c
	c.settle()
	c.say("2")
	return c
}

func (w *loginWorld) register(id, password string) {
	c := w.connect()
	c.say(id)
	c.say(password, id+"@example.test", "123456", "暱稱"+id, "1", "1", "1")
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(w.savePath(id)); err == nil {
			c.settle()
			return
		} else if time.Now().After(deadline) {
			w.t.Fatalf("registration of %s did not create a save file: %v", id, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (w *loginWorld) savePath(id string) string { return filepath.Join(w.data, "user", id+".o") }

func (w *loginWorld) save(id string) (string, map[string]any) {
	w.t.Helper()
	raw, err := os.ReadFile(w.savePath(id))
	if err != nil {
		w.t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		w.t.Fatal(err)
	}
	return string(raw), m
}

const (
	loggedIn      = "登入成功"
	wrongPassword = "密碼錯誤，"
)

// 回歸測試：真實世界的登入流程
func TestWorldLoginSecurity(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space"} {
		t.Run(world, func(t *testing.T) {
			t.Parallel()
			w := startLoginWorld(t, world)
			w.register("zzvictim", "VictimPass!1")
			before, saved := w.save("zzvictim")
			hash, _ := saved["password"].(string)
			if !strings.HasPrefix(hash, "$2") {
				t.Fatalf("password is not stored as bcrypt")
			}

			attempt := func(id, password string) string {
				c := w.connect()
				c.say(id)
				return c.login(password)
			}

			// 雜湊不是密碼
			if out := attempt("zzvictim", hash); strings.Contains(out, loggedIn) {
				t.Error("logged in with the stored hash as the password")
			}
			if _, now := w.save("zzvictim"); now["password"] != hash {
				t.Error("stored password changed after a rejected login")
			}
			if out := attempt("zzvictim", "VictimPass!1"); !strings.Contains(out, loggedIn) {
				t.Errorf("original password no longer works: %q", out)
			}

			// 舊的明文存檔仍可登入，並升級為 bcrypt
			plain := strings.Replace(before, hash, "OldPlainPass", 1)
			if err := os.WriteFile(w.savePath("zzvictim"), []byte(plain), 0o600); err != nil {
				t.Fatal(err)
			}
			if out := attempt("zzvictim", "OldPlainPass"); !strings.Contains(out, loggedIn) {
				t.Errorf("plaintext save cannot log in: %q", out)
			}
			if _, now := w.save("zzvictim"); !strings.HasPrefix(now["password"].(string), "$2") {
				t.Error("plaintext password was not upgraded")
			}

			// 密碼連續錯誤後中斷，之後輸入正確密碼也無效
			w.register("zzlimit", "LimitPass!1")
			c := w.connect()
			c.say("zzlimit")
			for i := 1; i <= 4; i++ {
				if out := c.login("wrong" + strings.Repeat("!", i)); !strings.Contains(out, wrongPassword) {
					t.Fatalf("attempt %d: %q", i, out)
				}
			}
			// 第 5 次隨即中斷連線，提示訊息可能來不及送出
			c.say("wrong-last")
			c.w.h.forward <- Message{Type: "cmd", From: c.id, Payload: "LimitPass!1"}
			// 否定檢查需等得夠久，足以讓密碼比對完成
			window := time.After(15 * time.Second)
			for done := false; !done; {
				select {
				case m := <-c.c.Send:
					if strings.Contains(m.Payload, loggedIn) {
						t.Error("still able to try passwords after 5 failures")
					}
				case <-window:
					done = true
				}
			}

			// 帳號名稱不得含路徑或其他字元
			for _, id := range []string{"../zzescape", "zz/escape", "zz escape", strings.Repeat("z", 33), "中文帳號"} {
				w.connect().say(id, "EscPass!1", "暱稱", "1", "1", "1")
			}
			_ = filepath.WalkDir(w.data, func(path string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() && (strings.Contains(path, "escape") || strings.Contains(path, "zzzzzzzz") || strings.Contains(path, "中文")) {
					t.Errorf("invalid account id created %s", path)
				}
				return nil
			})
		})
	}
}
