package signaling

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/internal/gateway"
)

// templateWorldHub 實際執行 new_world.py 與 validate_world.py 建立新世界（在暫存副本中），
// 再以未經修改的 Gateway 載入。這是 Phase 2 完成標準的自動驗證。
// extra 是載入前要加進新世界的檔案（相對於世界目錄）
func templateWorldHub(t *testing.T, extra ...map[string]string) *Hub {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	repo := filepath.Join("..", "..", "..", "mudlib")
	mudlib := t.TempDir()
	for _, sub := range []string{"tools", "common", filepath.Join("worlds", "_template")} {
		if err := os.CopyFS(filepath.Join(mudlib, sub), os.DirFS(filepath.Join(repo, sub))); err != nil {
			t.Fatalf("copy %s: %v", sub, err)
		}
	}
	for _, args := range [][]string{{"new_world.py", "fresh", "--name", "新世界"}, {"validate_world.py", "fresh"}} {
		cmd := exec.Command(python, append([]string{"-B", args[0]}, args[1:]...)...)
		cmd.Dir = filepath.Join(mudlib, "tools")
		if out, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(out), "[WARN]") {
			t.Fatalf("%v: err=%v\n%s", args, err, out)
		}
	}
	worlds := filepath.Join(mudlib, "worlds")
	for _, files := range extra {
		for name, content := range files {
			full := filepath.Join(worlds, "fresh", name)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir: worlds, CommonDir: filepath.Join(mudlib, "common"), DataDir: t.TempDir(), Email: testMail(),
	})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	t.Cleanup(reg.StopAll)
	h := NewGatewayHub(reg)
	go h.Run()
	return h
}

func TestTemplateWorldRegisterAndLogin(t *testing.T) {
	h := templateWorldHub(t)
	// 流程含多次 bcrypt 與首次房間載入，在 -race 下需要較長時間
	wait := func(c *Client, typ, payload string) {
		t.Helper()
		waitWithin(t, c, typ, payload, 30*time.Second)
	}
	send := func(c *Client, cmd string) { h.forward <- Message{Type: "cmd", From: c.ID, Payload: cmd} }
	connect := func(id string) *Client {
		c := join(h, id, "fresh")
		wait(c, "world_selected", "")
		return c
	}

	// 兩次密碼不同 → 拒絕
	c := connect("mismatch")
	send(c, "newbie")
	send(c, "Secret-123")
	send(c, "Secret-999")
	wait(c, "world_left", "")

	// 註冊
	c = connect("register")
	send(c, "newbie")
	send(c, "Secret-123")
	send(c, "Secret-123")
	send(c, "newbie@example.test")
	send(c, "123456")
	wait(c, "mud_text", "帳號建立完成")
	send(c, "look")
	wait(c, "mud_text", "廣場")
	h.unregister <- c

	// 錯誤密碼 → 拒絕
	c = connect("wrong")
	send(c, "newbie")
	send(c, "Wrong-123")
	wait(c, "world_left", "")

	// 重新登入
	c = connect("again")
	send(c, "newbie")
	send(c, "Secret-123")
	wait(c, "mud_text", "歡迎回來")
}
