package federation

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startClient(t *testing.T, url, name string, mutate func(*ClientConfig)) (*Client, *Identity, chan Inbound) {
	t.Helper()
	id := newID(t)
	got := make(chan Inbound, 64)
	cfg := ClientConfig{Identity: id, URL: url, Name: name, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond, Handler: func(m Inbound) { got <- m }}
	if mutate != nil {
		mutate(&cfg)
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.Start()
	t.Cleanup(c.Stop)
	return c, id, got
}

func receive(t *testing.T, ch chan Inbound) Inbound {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no message")
		return Inbound{}
	}
}

func TestClientsExchangeMessages(t *testing.T) {
	h := startRelay(t, nil)
	a, aID, aGot := startClient(t, h.url, "甲站\x1b", nil)
	b, bID, bGot := startClient(t, h.url, "乙站", func(c *ClientConfig) { c.HubID = h.id.NodeID() })
	eventually(t, "peers", func() bool { return a.Peers()[bID.NodeID()] == "乙站" && b.Peers()[aID.NodeID()] == "甲站" })

	if err := a.Send(Address{NodeID: Broadcast, WorldID: Broadcast}, "alpha", TypeWorldChat, ChatPayload{Sender: "甲", Text: "哈囉"}); err != nil {
		t.Fatal(err)
	}
	m := receive(t, bGot)
	if m.NodeName != "甲站" || m.Envelope.From.NodeID != aID.NodeID() || m.Envelope.From.WorldID != "alpha" || text(m.Envelope) != "哈囉" {
		t.Fatalf("%+v", m)
	}
	if len(aGot) != 0 {
		t.Error("sender received its own broadcast")
	}
	if err := a.Send(Address{NodeID: Broadcast}, "alpha", TypeNodeOffline, NodePayload{}); err == nil {
		t.Error("client sent a hub-only type")
	}
	b.Stop()
	b.Stop() // 可重複呼叫
	eventually(t, "offline", func() bool { return len(a.Peers()) == 0 })
	if err := b.Send(Address{NodeID: Broadcast}, "alpha", TypeWorldChat, ChatPayload{}); !errors.Is(err, ErrNotConnected) {
		t.Errorf("send after stop: %v", err)
	}
}

func TestClientRejectsPinnedHubMismatch(t *testing.T) {
	h := startRelay(t, nil)
	c, _, _ := startClient(t, h.url, "n", func(c *ClientConfig) { c.HubID = newID(t).NodeID() })
	time.Sleep(300 * time.Millisecond)
	if c.Connected() || h.relay.NodeCount() != 0 {
		t.Fatal("connected to a hub that does not match the pinned id")
	}
}

// 惡意 Hub：竄改、偽造、重播的訊息都不得交給 Handler
func TestClientDoesNotTrustHub(t *testing.T) {
	hubID, other, self := newID(t), newID(t), newID(t)
	var got []string
	c, err := NewClient(ClientConfig{Identity: self, URL: "ws://hub.invalid/federation", Handler: func(m Inbound) { got = append(got, text(m.Envelope)) }})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	make_ := func(signer *Identity, to, msgType string, payload any) []byte {
		env, err := NewEnvelope(Address{}, Address{NodeID: to}, msgType, payload, now)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := Seal(signer, env)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	feed := func(raw []byte) { c.receive(raw, hubID.Public(), now) }
	chatMsg := make_(other, Broadcast, TypeWorldChat, ChatPayload{Text: "real"})

	feed(chatMsg) // 尚未收到 node.online：未知寄件者
	// 節點不能自己宣告他人上線
	feed(make_(other, Broadcast, TypeNodeOnline, NodePayload{NodeID: other.NodeID(), PublicKey: other.Public()}))
	feed(chatMsg)
	// Hub 提供與 ID 不符的公鑰
	feed(make_(hubID, Broadcast, TypeNodeOnline, NodePayload{NodeID: other.NodeID(), PublicKey: self.Public()}))
	if len(got) != 0 || len(c.Peers()) != 0 {
		t.Fatalf("accepted without a valid announcement: %v %v", got, c.Peers())
	}
	feed(make_(hubID, self.NodeID(), TypeNodeOnline, NodePayload{NodeID: other.NodeID(), PublicKey: other.Public()}))
	feed(chatMsg)
	feed(chatMsg)                                                                         // 重播
	feed(make_(other, newID(t).NodeID(), TypeWorldChat, ChatPayload{Text: "not for us"})) // 他人的單播
	feed(make_(hubID, Broadcast, TypeWorldChat, ChatPayload{Text: "hub is not a peer"}))
	c.receive(make_(other, Broadcast, TypeWorldChat, ChatPayload{Text: "old"}), hubID.Public(), now.Add(DefaultTTL+time.Second))
	if len(got) != 1 || got[0] != "real" {
		t.Fatalf("delivered %q", got)
	}
}

func TestClientReconnectsAndStops(t *testing.T) {
	hubID := newID(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	serve := func(l net.Listener) (*Relay, *http.Server) {
		relay, err := NewRelay(RelayConfig{Identity: hubID, Hosts: []string{addr}})
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: relay}
		go srv.Serve(l)
		return relay, srv
	}
	listener.Close() // Hub 一開始不在線上

	before := runtime.NumGoroutine()
	c, _, _ := startClient(t, "ws://"+addr+"/federation", "n", nil)
	started := time.Now()
	if err := c.Send(Address{NodeID: Broadcast}, "a", TypeWorldChat, ChatPayload{}); !errors.Is(err, ErrNotConnected) || time.Since(started) > time.Second {
		t.Fatalf("send while offline: %v", err)
	}
	for round := 0; round < 3; round++ {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Skipf("port reuse: %v", err)
		}
		relay, srv := serve(l)
		eventually(t, "connect", c.Connected)
		relay.Close()
		srv.Close()
		eventually(t, "disconnect", func() bool { return !c.Connected() })
	}
	done := make(chan struct{})
	go func() { c.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not return")
	}
	eventually(t, "no leaked goroutines", func() bool { return runtime.NumGoroutine() <= before+1 })
}

func TestClientSendNeverBlocks(t *testing.T) {
	h := startRelay(t, nil)
	c, _, _ := startClient(t, h.url, "n", func(c *ClientConfig) { c.RatePerSecond, c.Burst = 1, 3 })
	eventually(t, "connect", c.Connected)
	var busy int
	started := time.Now()
	for i := 0; i < 500; i++ {
		if err := c.Send(Address{NodeID: Broadcast}, "a", TypeWorldChat, ChatPayload{Text: "x"}); errors.Is(err, ErrBusy) {
			busy++
		}
	}
	if busy < 490 || time.Since(started) > 3*time.Second {
		t.Fatalf("busy=%d in %s", busy, time.Since(started))
	}
}

func TestClientsShareWorldInfo(t *testing.T) {
	h := startRelay(t, nil)
	a, aID, _ := startClient(t, h.url, "a", func(c *ClientConfig) {
		c.Worlds = []WorldPayload{{WorldID: "alpha", Name: "甲界\x1b[x]"}, {WorldID: "beta", Name: "乙界"}, {WorldID: "../bad"}}
	})
	b, _, bGot := startClient(t, h.url, "b", nil)
	_ = a
	eventually(t, "world info", func() bool {
		n := b.Nodes()
		return len(n) == 1 && n[0].NodeID == aID.NodeID() && len(n[0].Worlds) == 2 &&
			n[0].Worlds[0] == PeerWorld{WorldID: "alpha", Name: "甲界［x］"}
	})
	if len(bGot) != 0 {
		t.Error("world.info must not reach the message handler")
	}
}

// Hub 伺服器以迴路位址連回自己；其他節點不能使用該主機名稱
func TestRelaySelfHostOnlyForHubKey(t *testing.T) {
	hubID := newID(t)
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	relay, err := NewRelay(RelayConfig{Identity: hubID, Hosts: []string{"hub.example"}, SelfHost: addr})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = relay
	srv.Start()
	t.Cleanup(func() { relay.Close(); srv.Close() })
	h := testHub{relay: relay, id: hubID, url: "ws://" + addr, host: addr}

	if _, err := dialRaw(h, newID(t), addr); err == nil {
		t.Error("another node used the loopback host name")
	}
	self, err := dialRaw(h, hubID, addr)
	if err != nil {
		t.Fatalf("hub could not join itself: %v", err)
	}
	self.Close()
}

func TestClientsShareNodeStatus(t *testing.T) {
	h := startRelay(t, nil)
	var online atomic.Int64
	online.Store(2)
	startClient(t, h.url, "a", func(c *ClientConfig) {
		c.Worlds = []WorldPayload{{WorldID: "alpha", Name: "甲"}, {WorldID: "beta", Name: "乙"}}
		c.StatusInterval = 100 * time.Millisecond
		c.Status = func() []WorldStatus {
			return []WorldStatus{{WorldID: "alpha", Online: int(online.Load())}, {WorldID: "beta", Online: -5}}
		}
	})
	b, _, bGot := startClient(t, h.url, "b", nil)
	see := func(want int) func() bool {
		return func() bool {
			n := b.Nodes()
			return len(n) == 1 && len(n[0].Worlds) == 2 && n[0].Worlds[0].Online == want && n[0].Worlds[1].Online == 0
		}
	}
	eventually(t, "initial status", see(2))
	online.Store(7) // 定期公告更新
	eventually(t, "periodic status", see(7))
	if len(bGot) != 0 {
		t.Error("node.status must not reach the message handler")
	}
}
