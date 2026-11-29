package federation

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type testHub struct {
	relay *Relay
	id    *Identity
	url   string
	host  string
}

func startRelay(t *testing.T, mutate func(*RelayConfig)) testHub {
	t.Helper()
	hubID := newID(t)
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	cfg := RelayConfig{Identity: hubID, Hosts: []string{host}, RatePerSecond: 1000, Burst: 1000}
	if mutate != nil {
		mutate(&cfg)
	}
	relay, err := NewRelay(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = relay
	srv.Start()
	t.Cleanup(func() { relay.Close(); srv.Close() })
	return testHub{relay: relay, id: hubID, url: "ws://" + host, host: host}
}

// rawNode 直接操作協議，用來模擬惡意或故障的節點
type rawNode struct {
	t    *testing.T
	id   *Identity
	ws   *websocket.Conn
	keys map[string][]byte
}

func dialRaw(h testHub, id *Identity, audience string) (*websocket.Conn, error) {
	ws, _, err := websocket.DefaultDialer.Dial(h.url, nil)
	if err != nil {
		return nil, err
	}
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var c Challenge
	if err := ws.ReadJSON(&c); err != nil {
		return nil, err
	}
	hello, err := Answer(id, c, audience, "測試", h.id.NodeID())
	if err != nil {
		return nil, err
	}
	if err := ws.WriteJSON(hello); err != nil {
		return nil, err
	}
	var w Welcome
	if err := ws.ReadJSON(&w); err != nil {
		return nil, err
	}
	return ws, nil
}

func join(t *testing.T, h testHub) *rawNode {
	t.Helper()
	id := newID(t)
	ws, err := dialRaw(h, id, h.host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return &rawNode{t: t, id: id, ws: ws}
}

// next 讀取下一則訊息（不驗證）
func (n *rawNode) next() (Envelope, []byte) {
	n.t.Helper()
	_ = n.ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, raw, err := n.ws.ReadMessage()
	if err != nil {
		n.t.Fatalf("read: %v", err)
	}
	var f Frame
	var env Envelope
	if err := json.Unmarshal(raw, &f); err != nil {
		n.t.Fatal(err)
	}
	if err := json.Unmarshal(f.Envelope, &env); err != nil {
		n.t.Fatal(err)
	}
	return env, raw
}

func (n *rawNode) expect(msgType string) (Envelope, []byte) {
	n.t.Helper()
	env, raw := n.next()
	if env.Type != msgType {
		n.t.Fatalf("got %s %s, want %s", env.Type, env.Payload, msgType)
	}
	return env, raw
}

func (n *rawNode) expectError(code string) {
	n.t.Helper()
	env, _ := n.expect(TypeError)
	var p ErrorPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil || p.Code != code {
		n.t.Fatalf("error %s, want %s", env.Payload, code)
	}
}

func (n *rawNode) frame(signer *Identity, to, msgType, text string) []byte {
	n.t.Helper()
	env, err := NewEnvelope(Address{WorldID: "alpha"}, Address{NodeID: to}, msgType, ChatPayload{Sender: "甲", Text: text}, time.Now())
	if err != nil {
		n.t.Fatal(err)
	}
	raw, err := Seal(signer, env)
	if err != nil {
		n.t.Fatal(err)
	}
	return raw
}

func (n *rawNode) write(raw []byte) {
	n.t.Helper()
	if err := n.ws.WriteMessage(websocket.TextMessage, raw); err != nil {
		n.t.Fatal(err)
	}
}

func text(env Envelope) string {
	var p ChatPayload
	_ = json.Unmarshal(env.Payload, &p)
	return p.Text
}

func TestRelayRoutesAndAnnouncesNodes(t *testing.T) {
	h := startRelay(t, nil)
	a, b := join(t, h), join(t, h)

	online, raw := a.expect(TypeNodeOnline)
	// 上下線通知由 Hub 簽章，附公鑰且指紋相符
	if _, err := Open(raw, keys(h.id), time.Now()); err != nil {
		t.Fatalf("hub signature: %v", err)
	}
	var p NodePayload
	_ = json.Unmarshal(online.Payload, &p)
	if p.NodeID != b.id.NodeID() || NodeID(p.PublicKey) != p.NodeID {
		t.Fatalf("node.online %+v", p)
	}
	b.expect(TypeNodeOnline)
	c := join(t, h)
	a.expect(TypeNodeOnline)
	b.expect(TypeNodeOnline)
	c.expect(TypeNodeOnline)
	c.expect(TypeNodeOnline)

	sent := a.frame(a.id, Broadcast, TypeWorldChat, "大家好")
	a.write(sent)
	for _, n := range []*rawNode{b, c} {
		_, got := n.expect(TypeWorldChat)
		if string(got) != string(sent) {
			t.Fatal("relay modified the frame")
		}
	}
	// 單播只到目標
	a.write(a.frame(a.id, b.id.NodeID(), TypeWorldChat, "只給 b"))
	a.write(a.frame(a.id, Broadcast, TypeWorldChat, "之後的廣播"))
	if env, _ := b.expect(TypeWorldChat); text(env) != "只給 b" {
		t.Fatal(text(env))
	}
	// c 下一則就是廣播，代表沒收到單播；a 沒收到自己的廣播
	if env, _ := c.expect(TypeWorldChat); text(env) != "之後的廣播" {
		t.Fatal("unicast leaked: " + text(env))
	}
	c.ws.Close()
	offline, _ := a.expect(TypeNodeOffline)
	_ = json.Unmarshal(offline.Payload, &p)
	if p.NodeID != c.id.NodeID() {
		t.Fatalf("offline %+v", p)
	}
}

func TestRelayRejectsForgedAndReplayedMessages(t *testing.T) {
	h := startRelay(t, nil)
	victim, rogue := join(t, h), join(t, h)
	victim.expect(TypeNodeOnline)
	rogue.expect(TypeNodeOnline)

	// 原封不動轉送他人的訊框
	captured := victim.frame(victim.id, Broadcast, TypeWorldChat, "原始訊息")
	victim.write(captured)
	rogue.expect(TypeWorldChat)
	rogue.write(captured)
	rogue.expectError("unknown_sender")
	// 自己簽章但宣稱是受害者
	forged := rogue.frame(rogue.id, Broadcast, TypeWorldChat, "冒充")
	var f Frame
	_ = json.Unmarshal(forged, &f)
	f.Envelope = []byte(strings.Replace(string(f.Envelope), rogue.id.NodeID(), victim.id.NodeID(), 1))
	forged, _ = json.Marshal(f)
	rogue.write(forged)
	rogue.expectError("unknown_sender")
	// 偽造 Hub 專屬類型
	rogue.write(rogue.frame(rogue.id, Broadcast, TypeNodeOffline, ""))
	rogue.expectError("malformed")
	// 重播
	victim.write(captured)
	victim.expectError("replay")
	// 不存在的目標
	rogue.write(rogue.frame(rogue.id, newID(t).NodeID(), TypeWorldChat, "x"))
	rogue.expectError("unknown_target")

	rogue.write(rogue.frame(rogue.id, Broadcast, TypeWorldChat, "正常"))
	if env, _ := victim.expect(TypeWorldChat); text(env) != "正常" {
		t.Fatal("a rejected message reached the victim: " + text(env))
	}
}

func TestRelayHandshakeRefusals(t *testing.T) {
	blocklist := filepath.Join(t.TempDir(), "blocked")
	h := startRelay(t, func(c *RelayConfig) { c.BlocklistPath = blocklist; c.MaxNodes = 2 })
	banned := newID(t)
	if err := os.WriteFile(blocklist, []byte("# 封鎖名單\n"+banned.NodeID()+" # spam\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dialRaw(h, banned, h.host); err == nil {
		t.Error("blocked node accepted")
	}
	if _, err := dialRaw(h, newID(t), "other-hub.example"); err == nil {
		t.Error("wrong audience accepted")
	}
	// 瀏覽器（帶 Origin）不得連入
	if _, _, err := websocket.DefaultDialer.Dial(h.url, map[string][]string{"Origin": {"http://" + h.host}}); err == nil {
		t.Error("browser origin accepted")
	}
	first := join(t, h)
	join(t, h)
	if _, err := dialRaw(h, newID(t), h.host); err == nil {
		t.Error("node limit not enforced")
	}
	// 同一金鑰重連會取代舊連線，不佔新名額
	again, err := dialRaw(h, first.id, h.host)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	defer again.Close()
	if n := h.relay.NodeCount(); n != 2 {
		t.Errorf("nodes=%d", n)
	}
}

func TestRelayDropsBlockedAndAbusiveNodes(t *testing.T) {
	blocklist := filepath.Join(t.TempDir(), "blocked")
	h := startRelay(t, func(c *RelayConfig) {
		c.BlocklistPath = blocklist
		c.RatePerSecond, c.Burst, c.MaxViolations = 1, 2, 5
		c.PingInterval = 50 * time.Millisecond
	})
	closed := func(n *rawNode) bool {
		_ = n.ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			if _, _, err := n.ws.ReadMessage(); err != nil {
				return !strings.Contains(err.Error(), "timeout")
			}
		}
	}
	flooder := join(t, h)
	for i := 0; i < 20; i++ {
		if err := flooder.ws.WriteMessage(websocket.TextMessage, flooder.frame(flooder.id, Broadcast, TypeWorldChat, "spam")); err != nil {
			break
		}
	}
	if !closed(flooder) {
		t.Error("flooding node was not disconnected")
	}
	later := join(t, h)
	if err := os.WriteFile(blocklist, []byte(later.id.NodeID()), 0o600); err != nil {
		t.Fatal(err)
	}
	if !closed(later) {
		t.Error("node added to the blocklist stayed connected")
	}
}

func TestRelaySlowNodeDoesNotBlockOthers(t *testing.T) {
	h := startRelay(t, func(c *RelayConfig) { c.RatePerSecond, c.Burst = 100000, 100000 })
	sender, fast := join(t, h), join(t, h)
	sender.expect(TypeNodeOnline)
	fast.expect(TypeNodeOnline)
	join(t, h) // 從不讀取
	sender.expect(TypeNodeOnline)
	fast.expect(TypeNodeOnline)

	body := strings.Repeat("a", 16*1024)
	// 總量遠超過佇列與 socket 緩衝；fast 逐一接收
	for i := 0; i < 800; i++ {
		sender.write(sender.frame(sender.id, Broadcast, TypeWorldChat, body))
		for {
			env, _ := fast.next()
			if env.Type == TypeWorldChat {
				break
			}
		}
	}
}

func TestRelayIdleTimeout(t *testing.T) {
	h := startRelay(t, func(c *RelayConfig) { c.PingInterval, c.IdleTimeout = 50*time.Millisecond, 200*time.Millisecond })
	join(t, h) // 不讀取就不會回 pong
	deadline := time.Now().Add(3 * time.Second)
	for h.relay.NodeCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("silent node was not removed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRelayAllowlist(t *testing.T) {
	friend, stranger := newID(t), newID(t)
	path := filepath.Join(t.TempDir(), "allow")
	if err := os.WriteFile(path, []byte(friend.NodeID()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := OpenNodeList(path, true)
	if err != nil {
		t.Fatal(err)
	}
	h := startRelay(t, func(c *RelayConfig) { c.Allow, c.PingInterval = list, 50*time.Millisecond })

	if ws, err := dialRaw(h, stranger, h.host); err == nil {
		ws.Close()
		t.Fatal("unlisted node joined")
	}
	// Hub 自己的節點不必列在清單中
	self, err := dialRaw(h, h.id, h.host)
	if err != nil {
		t.Fatalf("hub's own node refused: %v", err)
	}
	defer self.Close()
	member, err := dialRaw(h, friend, h.host)
	if err != nil {
		t.Fatalf("listed node refused: %v", err)
	}
	defer member.Close()

	// 從清單移除後，在下一次心跳被中斷
	if err := os.WriteFile(path, []byte("# empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = member.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := member.ReadMessage(); err != nil {
			if strings.Contains(err.Error(), "timeout") {
				t.Fatal("removed node stayed connected")
			}
			break
		}
	}
	// 客戶端看到連線關閉時，Hub 可能尚未將節點移出清單
	deadline := time.Now().Add(5 * time.Second)
	for h.relay.NodeCount() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("nodes = %d, want only the hub's own", h.relay.NodeCount())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
