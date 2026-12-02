package signaling

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mudos/internal/gateway"
)

// 測試用指令：回報房間裡的玩家與自己的狀態，或產生要轉交的物品、讓角色死亡
const bodyProbe = `
inherit "/std/object.c";
string *query_verbs() { return ({ "zzbody" }); }
string query_category() { return "General"; }
int main(object me, string verb, string arg) {
    if (arg == "apple") {
        object apple = clone_object("/std/item.c");
        apple->set_name("蘋果", ({ "apple" }));
        apple->set_id(({ "apple" }));
        apple->set_short("蘋果");
        move_object(apple, me);
    }
    if (arg == "die") me->die();
    string *here = ({ });
    foreach (object ob in all_inventory(environment(me))) {
        if (userp(ob)) here += ({ ob->get_id() });
    }
    write("STATE here=" + implode(sort_array(here, 1), ",") + " bag=" + sizeof(all_inventory(me)) + "\n");
    return 1;
}
`

type bodyPlayer struct {
	t     *testing.T
	h     *Hub
	c     *Client
	world string // Client.WorldID 由 hub 的 goroutine 改寫，測試不直接讀它
}

const bodyQuiet = 900 * time.Millisecond

// text 回傳訊息的文字內容；側欄資料回傳空字串
func (p *bodyPlayer) text(m Message) string {
	if m.Type == "ui" || strings.HasPrefix(m.Payload, "{") {
		return ""
	}
	return m.Payload
}

// until 收下訊息直到出現指定內容。回應快慢不一定，要確認的畫面不能靠固定的等待時間
func (p *bodyPlayer) until(pattern *regexp.Regexp) (found, all string) {
	limit := time.After(30 * time.Second)
	for {
		select {
		case m := <-p.c.Send:
			if text := p.text(m); text != "" {
				all += text + "\n"
				if found = pattern.FindString(all); found != "" {
					return found, all
				}
			}
		case <-limit:
			return "", all
		}
	}
}

// output 等到有回應，再收到安靜下來為止
func (p *bodyPlayer) output() string { return p.collect(10 * time.Second) }

// pending 收下目前會到達的訊息；用在預期沒有輸出的地方
func (p *bodyPlayer) pending() string { return p.collect(bodyQuiet) }

func (p *bodyPlayer) collect(first time.Duration) string {
	var lines []string
	quiet := time.NewTimer(first)
	defer quiet.Stop()
	limit := time.After(30 * time.Second)
	for {
		select {
		case m := <-p.c.Send:
			if text := p.text(m); text != "" {
				lines = append(lines, text)
				quiet.Reset(bodyQuiet)
			}
		case <-quiet.C:
			return strings.Join(lines, "\n")
		case <-limit:
			return strings.Join(lines, "\n")
		}
	}
}

func (p *bodyPlayer) send(line string) string {
	p.h.forward <- Message{Type: "cmd", From: p.c.ID, Payload: line}
	return p.output()
}

// state 回傳探針的結果列；輸入若被別的處理函式接走，就不會有這一列
func (p *bodyPlayer) state(arg string) string {
	p.t.Helper()
	p.h.forward <- Message{Type: "cmd", From: p.c.ID, Payload: strings.TrimSpace("zzbody " + arg)}
	line, out := p.until(regexp.MustCompile(`STATE here=\S* bag=\d+`))
	if line == "" {
		p.t.Fatalf("command did not run: %q", out)
	}
	return line
}

func connectPlayer(t *testing.T, h *Hub, clientID, name, world string) *bodyPlayer {
	t.Helper()
	p := &bodyPlayer{t: t, h: h, c: joinAs(h, clientID, "account-"+name, world), world: world}
	if found, out := p.until(regexp.MustCompile(`Selection: `)); found == "" {
		t.Fatalf("no login screen: %q", out)
	}
	return p
}

func (p *bodyPlayer) create(name string) {
	lines := []string{"2", name, "Secret-123", name + "@example.test", "123456", name, "1"}
	if p.world == "formosa-saga" {
		lines = append(lines, "1") // 種族之後還要選天賦
	}
	for _, line := range lines {
		p.send(line)
	}
}

func (p *bodyPlayer) relogin(name string) {
	for _, line := range []string{"2", name, "Secret-123"} {
		p.send(line)
	}
}

func bodyWorldHub(t *testing.T, world string, edit func(worldDir, commonDir string)) *Hub {
	t.Helper()
	mudlib := t.TempDir()
	for _, sub := range []string{"common", filepath.Join("worlds", world)} {
		if err := os.CopyFS(filepath.Join(mudlib, sub), os.DirFS(filepath.Join("..", "..", "..", "mudlib", sub))); err != nil {
			t.Fatalf("copy %s: %v", sub, err)
		}
	}
	if err := os.WriteFile(filepath.Join(mudlib, "worlds", world, "cmds", "cmd_zzbody.c"), []byte(bodyProbe), 0o644); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(filepath.Join(mudlib, "worlds", world), filepath.Join(mudlib, "common"))
	}
	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir: filepath.Join(mudlib, "worlds"), CommonDir: filepath.Join(mudlib, "common"), DataDir: t.TempDir(), Email: testMail(),
	})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	t.Cleanup(reg.StopAll)
	h := NewGatewayHub(reg)
	go h.Run()
	return h
}

// 有人停在登入畫面時，別人找玩家的指令不可以執行到對方的登入流程
func TestLoginScreenDoesNotCaptureAnotherPlayersInput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, world string
		oldHandler  bool // 登入腳本仍把輸入函式命名為 get_id（舊版或自行複製的世界）
	}{
		{name: "forgotten-space", world: "forgotten-space"},
		{name: "formosa-saga", world: "formosa-saga"},
		{name: "old login script", world: "forgotten-space", oldHandler: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var edit func(string, string)
			if tc.oldHandler {
				edit = func(worldDir, _ string) {
					path := filepath.Join(worldDir, "std", "login.c")
					src, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), "login.c")
					if err != nil {
						t.Fatal(err)
					}
					old := strings.ReplaceAll(string(src), "input_account_id", "get_id")
					if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			h := bodyWorldHub(t, tc.world, edit)
			a := connectPlayer(t, h, "a", "alicex", tc.world)
			a.create("alicex")
			a.state("")
			waiting := connectPlayer(t, h, "b", "bobby", tc.world)

			a.send("follow nobody")
			a.state("") // 呼叫者的下一句輸入仍然是指令
			if out := waiting.pending(); out != "" {
				t.Errorf("the player at the login screen got output: %q", out)
			}
			waiting.create("bobby")
			if got := a.state(""); !strings.Contains(got, "here=alicex,bobby ") {
				t.Errorf("the waiting player could not finish creating a character: %s", got)
			}
		})
	}
}

// 離線的角色要離開世界：不留分身，重新登入後給他的物品仍在他身上
func TestOfflinePlayerLeavesNoBody(t *testing.T) {
	t.Parallel()
	for _, world := range []string{"forgotten-space", "formosa-saga"} {
		for _, way := range []string{"disconnect", "leave_world"} {
			t.Run(world+"/"+way, func(t *testing.T) {
				t.Parallel()
				h := bodyWorldHub(t, world, nil)
				a := connectPlayer(t, h, "a", "alicex", world)
				a.create("alicex")
				b := connectPlayer(t, h, "b", "bobby", world)
				b.create("bobby")
				b.send("follow alicex")
				before := regexp.MustCompile(`bag=\d+`).FindString(b.state(""))
				if world == "forgotten-space" && before != "bag=1" {
					t.Errorf("a new herbalist should carry one basket: %s", before)
				}

				if way == "disconnect" {
					h.unregister <- b.c
				} else {
					h.forward <- Message{Type: "leave_world", From: b.c.ID}
				}
				a.pending()
				if got := a.state(""); !strings.Contains(got, "here=alicex ") {
					t.Fatalf("a body stayed behind: %s", got)
				}
				count := func(line string) string { return regexp.MustCompile(`bag=\d+`).FindString(line) }
				// formosa-saga 沒有 give 指令，轉交只在 forgotten-space 檢查
				hasGive := world == "forgotten-space"
				had := count(a.state("apple"))
				if hasGive {
					a.send("give apple to bobby")
					if got := count(a.state("")); got != had {
						t.Errorf("gave an item to an offline player: %s -> %s", had, got)
					}
				}

				for round := 1; round <= 3; round++ {
					b = connectPlayer(t, h, "b"+strings.Repeat("x", round), "bobby", world)
					b.relogin("bobby")
					if got := b.state(""); got != "STATE here=alicex,bobby "+before {
						t.Fatalf("relogin %d changed the character: %s (bag before: %s)", round, got, before)
					}
					if round < 3 {
						h.unregister <- b.c
						a.pending()
					}
				}

				if !hasGive {
					return
				}
				a.send("give apple to bobby")
				if got := count(a.state("")); got == had {
					t.Errorf("give did not move the item: %s", got)
				}
				if got := count(b.state("")); got == before {
					t.Errorf("the live character did not receive the item: %s", got)
				}
			})
		}
	}
}

// 死亡後、復活前就離線，重新登入時要復活，不能停在死亡狀態
func TestReloginAfterDyingOfflineRevives(t *testing.T) {
	t.Parallel()
	for _, world := range []string{"forgotten-space", "formosa-saga"} {
		t.Run(world, func(t *testing.T) {
			t.Parallel()
			h := bodyWorldHub(t, world, nil)
			a := connectPlayer(t, h, "a", "alicex", world)
			a.create("alicex")
			rt, ok := h.registry.Get(world)
			if !ok {
				t.Fatalf("world %s not loaded", world)
			}
			save := filepath.Join(rt.Driver().Config.DataPath, "user", "alicex.o")
			dead := func() bool {
				data, err := os.ReadFile(save)
				if err != nil {
					t.Fatal(err)
				}
				return strings.Contains(string(data), `"is_dead": 1`)
			}
			a.state("die")
			h.unregister <- a.c
			time.Sleep(4 * time.Second) // 超過復活的等待時間
			if !dead() {
				t.Fatal("expected the save to be left in the dead state")
			}

			a = connectPlayer(t, h, "a2", "alicex", world)
			a.relogin("alicex")
			a.state("")
			if dead() {
				t.Error("still dead after logging in again")
			}
		})
	}
}
