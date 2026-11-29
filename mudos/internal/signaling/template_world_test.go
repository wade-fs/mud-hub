package signaling

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/internal/gateway"
)

// templateWorldHub 以真實的 _template 與 common 建立一個新世界（等同 new_world.py 的結果）
func templateWorldHub(t *testing.T) *Hub {
	t.Helper()
	mudlib := filepath.Join("..", "..", "..", "mudlib")
	worlds := t.TempDir()
	dir := filepath.Join(worlds, "fresh")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(mudlib, "worlds", "_template"))); err != nil {
		t.Fatalf("copy template: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeGatewayTestFile(t, filepath.Join(dir, "manifest.json"), strings.Replace(string(raw), `"_template"`, `"fresh"`, 1))

	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir: worlds, CommonDir: filepath.Join(mudlib, "common"), DataDir: t.TempDir(),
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
