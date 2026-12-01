package signaling

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"mudos/internal/gateway"
)

// 隨專案出貨的舊版世界（fantasy-space）要能在多世界 gateway 裡啟動，
// 並走它自己的登入流程：guest 直接進入世界，看到最新消息
func TestLegacyWorldGuestLoginThroughGateway(t *testing.T) {
	worlds, err := filepath.Abs("../../../mudlib/worlds")
	if err != nil {
		t.Fatal(err)
	}
	common := filepath.Join(worlds, "..", "common")
	if _, err := os.Stat(filepath.Join(worlds, "fantasy-space", "manifest.json")); err != nil {
		t.Skip("fantasy-space not present")
	}
	reg, err := gateway.LoadWorlds(gateway.Config{WorldsDir: worlds, CommonDir: common, DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	defer reg.StopAll()
	if _, ok := reg.Get("fantasy-space"); !ok {
		t.Fatal("fantasy-space did not start")
	}

	hub := NewGatewayHub(reg)
	go hub.Run()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) { HandleWS(hub, w, r) })
	gateway.RegisterHTTPHandlers(mux, reg, "")
	srv := httptest.NewServer(mux)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws?username=legacytester", nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	readUntilType(t, conn, "lobby")
	if err := conn.WriteJSON(Message{Type: "select_world", WorldID: "fantasy-space"}); err != nil {
		t.Fatal(err)
	}
	readUntilType(t, conn, "world_selected")
	waitLegacyText(t, conn, "guest")
	if err := conn.WriteJSON(Message{Type: "cmd", Payload: "guest"}); err != nil {
		t.Fatal(err)
	}
	waitLegacyText(t, conn, "最新消息")
}

// 舊版世界載入較慢，其他套件同時執行時 3 秒不夠
func waitLegacyText(t *testing.T, conn *websocket.Conn, substr string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	_ = conn.SetReadDeadline(deadline)
	for time.Now().Before(deadline) {
		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("read ws waiting for %q: %v", substr, err)
		}
		if msg.Type == "mud_text" && strings.Contains(msg.Payload, substr) {
			return
		}
	}
	t.Fatalf("timeout waiting for mud_text containing %q", substr)
}
