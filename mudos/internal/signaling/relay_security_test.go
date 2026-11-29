package signaling

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// drainUntilMarker 讓瀏覽器自己下一個指令作為時間標記，回傳標記到達前收到的所有訊息。
func drainUntilMarker(t *testing.T, h *Hub, c *Client, marker string) []Message {
	t.Helper()
	h.forward <- Message{Type: "cmd", From: c.ID, Payload: marker}
	var seen []Message
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-c.Send:
			if strings.Contains(m.Payload, marker) {
				return seen
			}
			seen = append(seen, m)
		case <-deadline:
			t.Fatalf("timeout waiting for marker %s", marker)
		}
	}
}

// 回歸測試：自行宣告的節點不得把任何訊息送到瀏覽器，也不得得知瀏覽器的 ID
func TestSelfDeclaredNodeCannotReachBrowsers(t *testing.T) {
	world := newFake("alpha")
	h := newFakeHub(t, world)
	inWorld := join(h, "victim", "alpha")
	waitFor(t, inWorld, "world_selected", "")
	lobby := join(h, "lobby-browser", "")
	waitFor(t, lobby, "lobby", "")

	rogue := &Client{ID: "rogue", IsP2P: true, Send: make(chan Message, 64)}
	h.register <- rogue

	for _, typ := range []string{"mud_html", "mud_text", "edit_file", "world_left", "offer"} {
		h.forward <- Message{Type: typ, From: "rogue", To: "victim", Payload: "<img src=x onerror=alert(1)>"}
	}
	h.forward <- Message{Type: "chat", From: "rogue", Username: "srvA", Payload: "fs_session|srvA|srvB|input|sid|secret"}
	h.BroadcastChat("local-sender", "fs_session|local|x|input|sid|local-secret")

	for _, m := range drainUntilMarker(t, h, inWorld, "marker-1") {
		t.Errorf("victim received relayed message: %+v", m)
	}
	// 大廳中的瀏覽器：送一個一定會回應的訊息作為標記
	h.forward <- Message{Type: "select_world", From: "lobby-browser", WorldID: "no-such-world"}
	deadline := time.After(2 * time.Second)
	for done := false; !done; {
		select {
		case m := <-lobby.Send:
			if m.Type == "world_error" {
				done = true
			} else {
				t.Errorf("lobby browser received: %+v", m)
			}
		case <-deadline:
			t.Fatal("timeout")
		}
	}
	// 節點收到的訊息中不得出現任何瀏覽器 ID
	for {
		select {
		case m := <-rogue.Send:
			if m.From == "victim" || m.From == "lobby-browser" {
				t.Errorf("node learned browser id: %+v", m)
			}
			continue
		default:
		}
		break
	}
}

func TestOversizedWebSocketMessageIsRejected(t *testing.T) {
	h := newFakeHub(t, newFake("alpha"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { HandleWS(h, w, r) }))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	_ = conn.WriteJSON(Message{Type: "cmd", Payload: strings.Repeat("a", maxClientMessageBytes+1)})
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
				t.Fatalf("expected close 1009 (message too big), got %v", err)
			}
			return
		}
	}
}
