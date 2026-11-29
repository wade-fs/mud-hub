package signaling

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type tokens struct {
	mu    sync.Mutex
	valid map[string]Account
}

func (k *tokens) auth(token string) (Account, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	a, ok := k.valid[token]
	return a, ok
}

func (k *tokens) revoke(token string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.valid, token)
}

func serveHub(t *testing.T, h *Hub) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { HandleWS(h, w, r) }))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func dialWS(host, token, origin string) (*websocket.Conn, int, error) {
	header := http.Header{}
	if token != "" {
		header.Set("Cookie", SessionCookie+"="+token)
	}
	if origin != "" {
		header.Set("Origin", origin)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+host+"/ws", header)
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	return conn, status, err
}

// readUntil 回傳第一則指定類型的訊息；連線先關閉時回傳 false
func readUntil(conn *websocket.Conn, msgType string) (Message, bool) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m Message
		if conn.ReadJSON(&m) != nil {
			return Message{}, false
		}
		if m.Type == msgType {
			return m, true
		}
	}
}

func TestWebSocketOriginPolicy(t *testing.T) {
	h := newFakeHub(t, newFake("alpha"))
	host := serveHub(t, h)
	for origin, want := range map[string]bool{
		"": true, "http://" + host: true, "http://evil.example": false, "null": false,
	} {
		conn, _, err := dialWS(host, "", origin)
		if (err == nil) != want {
			t.Errorf("origin %q: err=%v", origin, err)
		}
		if conn != nil {
			conn.Close()
		}
	}
	h2 := newFakeHub(t, newFake("beta"))
	h2.SetOriginPolicy(OriginPolicy([]string{"https://play.example/"}))
	conn, _, err := dialWS(serveHub(t, h2), "", "https://play.example")
	if err != nil {
		t.Fatalf("allowed origin refused: %v", err)
	}
	conn.Close()
}

func TestWebSocketRequiresSessionAndDropsRevoked(t *testing.T) {
	k := &tokens{valid: map[string]Account{"t1": {ID: "a1", Name: "alice"}, "t2": {ID: "a2", Name: "bob"}}}
	h := newFakeHub(t, newFake("alpha"))
	h.RequireAuth(k.auth)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	trigger := make(chan struct{}, 1)
	go h.SweepSessions(ctx, time.Hour, trigger)
	host := serveHub(t, h)

	for _, c := range []struct {
		token, origin string
		status        int
	}{{"", "", 401}, {"forged", "", 401}, {"t1", "http://evil.example", 403}} {
		if conn, status, err := dialWS(host, c.token, c.origin); err == nil || status != c.status {
			t.Errorf("%+v: status=%d err=%v", c, status, err)
			if conn != nil {
				conn.Close()
			}
		}
	}
	alice, _, err := dialWS(host, "t1", "http://"+host)
	if err != nil {
		t.Fatal(err)
	}
	defer alice.Close()
	bob, _, err := dialWS(host, "t2", "")
	if err != nil {
		t.Fatal(err)
	}
	defer bob.Close()
	if _, ok := readUntil(alice, "lobby"); !ok {
		t.Fatal("no lobby")
	}

	k.revoke("t1")
	trigger <- struct{}{}
	if _, ok := readUntil(alice, "auth_required"); !ok {
		t.Fatal("revoked session was not told to log in")
	}
	// 伺服器必須關閉連線（不是讀取逾時）
	_ = alice.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := alice.ReadMessage(); err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				t.Fatal("connection still open")
			}
			break
		}
	}
	if err := bob.WriteJSON(Message{Type: "select_world", WorldID: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := readUntil(bob, "world_selected"); !ok {
		t.Fatal("other session was affected")
	}
}
