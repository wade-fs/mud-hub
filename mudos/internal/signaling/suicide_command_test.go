package signaling

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

// 測試用指令：zzbag give 給自己一件物品，zzbag 回報身上有幾件
const bagProbe = `
inherit "/std/object.c";
string *query_verbs() { return ({ "zzbag" }); }
string query_category() { return "General"; }
int main(object me, string verb, string arg) {
    if (arg == "give") {
        object item = clone_object("/std/object.c");
        item->move(me);
    }
    write("BAG=" + sizeof(all_inventory(me)) + "\n");
    return 1;
}
`

// builtinWorldHub 以內建世界的複本啟動一個 hub，並加入測試用指令
func builtinWorldHub(t *testing.T, world string) *Hub {
	t.Helper()
	mudlib := t.TempDir()
	for _, sub := range []string{"common", filepath.Join("worlds", world)} {
		if err := os.CopyFS(filepath.Join(mudlib, sub), os.DirFS(filepath.Join("..", "..", "..", "mudlib", sub))); err != nil {
			t.Fatalf("copy %s: %v", sub, err)
		}
	}
	if err := os.WriteFile(filepath.Join(mudlib, "worlds", world, "cmds", "cmd_zzbag.c"), []byte(bagProbe), 0o644); err != nil {
		t.Fatal(err)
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

// suicide 只有在存檔成功移到備份區之後才清除角色；之後舊角色不可被寫回來。
// 內建世界與範本世界的角色檔各自不同，三者都要檢查。
func TestSuicideBacksUpBeforeDestroyingAnything(t *testing.T) {
	for _, tc := range []struct {
		name       string
		world      string
		platform   bool // 以平台帳號進入（正式環境的登入方式）
		register   []string
		disconnect bool // 倒數期間斷線，否則等待回到登入畫面
		loginText  string
	}{
		{name: "fresh", world: "fresh", register: []string{"doomed", "Secret-123", "Secret-123", "doomed@example.test", "123456"}, loginText: "enter your account name"},
		// 平台帳號回到登入流程時不詢問任何東西，直接建立新角色
		{name: "fresh platform account", world: "fresh", platform: true, register: []string{"doomed@example.test", "123456"}, loginText: "email"},
		{name: "formosa-saga", world: "formosa-saga", register: []string{"2", "doomed", "Secret-123", "doomed@example.test", "123456", "doomed", "1", "1"}, loginText: "Selection"},
		{name: "forgotten-space", world: "forgotten-space", register: []string{"2", "doomed", "Secret-123", "doomed@example.test", "123456", "doomed", "1", "1"}, disconnect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h *Hub
			if tc.world == "fresh" {
				h = templateWorldHub(t, map[string]string{"cmds/cmd_zzbag.c": bagProbe})
			} else {
				h = builtinWorldHub(t, tc.world)
			}
			rt, ok := h.registry.Get(tc.world)
			if !ok {
				t.Fatalf("world %s not loaded", tc.world)
			}
			data := rt.Driver().Config.DataPath
			if tc.platform {
				bound := map[string]string{}
				rt.Driver().Exec(func() {
					rt.Driver().Platform = &driver.PlatformCharacters{
						Character: func(account string) (string, error) { return bound[account], nil },
						Bind:      func(account, character string) error { bound[account] = character; return nil },
					}
				})
			}
			c := joinAs(h, "s-"+tc.world, "acct-"+tc.world, tc.world)

			// collect 送出指令，回傳安靜下來之前收到的文字（不含側欄資料）
			collect := func(line string) string {
				if line != "" {
					h.forward <- Message{Type: "cmd", From: c.ID, Payload: line}
				}
				var lines []string
				quiet := time.NewTimer(3 * time.Second)
				defer quiet.Stop()
				limit := time.After(20 * time.Second)
				for {
					select {
					case m := <-c.Send:
						if m.Type != "ui" && !strings.HasPrefix(m.Payload, "{") {
							lines = append(lines, m.Payload)
							quiet.Reset(1200 * time.Millisecond)
						}
					case <-quiet.C:
						return strings.Join(lines, "\n")
					case <-limit:
						return strings.Join(lines, "\n")
					}
				}
			}
			collect("")
			for _, line := range tc.register {
				collect(line)
			}
			collect("save")
			saves, err := filepath.Glob(filepath.Join(data, "user", "*.o"))
			if err != nil || len(saves) != 1 {
				t.Fatalf("expected one character save: %v err=%v", saves, err)
			}
			save := saves[0]
			id := strings.TrimSuffix(filepath.Base(save), ".o")
			if out := collect("zzbag give"); !strings.Contains(out, "BAG=") || strings.Contains(out, "BAG=0") {
				t.Fatalf("no item to lose: %q", out)
			}
			bag := regexp.MustCompile(`BAG=\d+`).FindString(collect("zzbag"))

			// 備份區建不出來（同名的一般檔案擋住）：什麼都不能少
			blocker := filepath.Join(data, "backup")
			if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			out := collect("suicide -f")
			if !strings.Contains(out, "沒有任何變動") && !strings.Contains(out, "are unchanged") {
				t.Errorf("failed backup is not reported: %q", out)
			}
			if _, err := os.Stat(save); err != nil {
				t.Fatalf("save lost after a failed backup: %v", err)
			}
			if out := collect("zzbag"); !strings.Contains(out, bag) {
				t.Errorf("items lost after a failed backup: had %s, now %q", bag, out)
			}
			if err := os.Remove(blocker); err != nil {
				t.Fatal(err)
			}

			// 成功：存檔移到備份區
			// collect 在 1.2 秒沒有新訊息時返回，仍在 3 秒倒數之內
			if out := collect("suicide -f"); !strings.Contains(out, "再見了") && !strings.Contains(out, "Goodbye") {
				t.Fatalf("suicide did not complete: %q", out)
			}
			if tc.disconnect {
				h.unregister <- c
				time.Sleep(5 * time.Second)
			} else {
				h.forward <- Message{Type: "cmd", From: c.ID, Payload: "save"}
				if out := collect("") + collect(""); !strings.Contains(out, tc.loginText) {
					t.Errorf("not back at the login screen: %q", out)
				}
			}
			if tc.platform {
				// 刪除角色時 email 已釋出；換一個地址，避開重寄冷卻
				collect("doomed2@example.test")
				collect("123456")
				if out := collect("zzbag"); !strings.Contains(out, "BAG=0") {
					t.Errorf("the new character still has the old items: %q", out)
				}
			} else if _, err := os.Stat(save); !os.IsNotExist(err) {
				t.Errorf("the old character was written back: err=%v", err)
			}
			backups, err := os.ReadDir(filepath.Join(data, "backup", "user"))
			if err != nil || len(backups) != 1 || !regexp.MustCompile(`^`+regexp.QuoteMeta(id)+`_\d{8}_\d{6}\.o$`).MatchString(backups[0].Name()) {
				t.Errorf("backup: %v err=%v", backups, err)
			}
		})
	}
}
