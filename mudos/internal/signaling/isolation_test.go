package signaling

import (
	"strings"
	"sync"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

// fakeRuntime 讓測試能控制世界的阻塞行為並觀察收到的訊息
type fakeRuntime struct {
	id      string
	block   chan struct{} // 非 nil 時，ProcessCommand("hang") 會等到它關閉
	entered chan struct{}

	mu      sync.Mutex
	chats   []string
	outputs map[*driver.PlayerConnection]func(string)
}

func newFake(id string) *fakeRuntime {
	return &fakeRuntime{id: id, entered: make(chan struct{}, 1), outputs: map[*driver.PlayerConnection]func(string){}}
}

func (f *fakeRuntime) WorldID() string                 { return f.id }
func (f *fakeRuntime) Manifest() gateway.WorldManifest { return gateway.WorldManifest{WorldID: f.id} }
func (f *fakeRuntime) Info() gateway.WorldInfo         { return gateway.WorldInfo{WorldID: f.id} }
func (f *fakeRuntime) ThemeDir() string                { return "" }
func (f *fakeRuntime) Driver() *driver.Driver          { return nil }
func (f *fakeRuntime) Stop()                           {}
func (f *fakeRuntime) CloseEditor(*driver.PlayerConnection) {
}
func (f *fakeRuntime) SetCallbacks(func(string, string), func(string), func(string, string)) {}
func (f *fakeRuntime) SaveWebFile(*driver.PlayerConnection, string, string) (bool, string, string) {
	return true, "", ""
}
func (f *fakeRuntime) AttachSession(sid, user, lang string, out func(string), attached func()) (*driver.PlayerConnection, error) {
	p := driver.NewPlayerConnection(nil, nil)
	f.mu.Lock()
	f.outputs[p] = out
	f.mu.Unlock()
	attached()
	return p, nil
}
func (f *fakeRuntime) DetachSession(p *driver.PlayerConnection) { p.Shutdown() }
func (f *fakeRuntime) ProcessCommand(p *driver.PlayerConnection, in string) {
	if in == "hang" {
		f.entered <- struct{}{}
		<-f.block
	}
	f.mu.Lock()
	out := f.outputs[p]
	f.mu.Unlock()
	out(f.id + ":" + in)
}
func (f *fakeRuntime) ReceiveP2PMessage(sender, content string) {
	f.mu.Lock()
	f.chats = append(f.chats, sender+":"+content)
	f.mu.Unlock()
}
func (f *fakeRuntime) gotChats() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.chats, ",")
}

func newFakeHub(t *testing.T, worlds ...*fakeRuntime) *Hub {
	t.Helper()
	reg := gateway.NewRegistry()
	for _, w := range worlds {
		if err := reg.Register(w); err != nil {
			t.Fatal(err)
		}
	}
	h := NewGatewayHub(reg)
	go h.Run()
	return h
}

func join(h *Hub, id, world string) *Client {
	c := &Client{ID: id, WorldID: world, Send: make(chan Message, 64)}
	h.register <- c
	return c
}

func waitFor(t *testing.T, c *Client, typ, payload string) {
	t.Helper()
	waitWithin(t, c, typ, payload, 2*time.Second)
}

func waitWithin(t *testing.T, c *Client, typ, payload string, limit time.Duration) {
	t.Helper()
	deadline := time.After(limit)
	for {
		select {
		case m := <-c.Send:
			if m.Type == typ && strings.Contains(m.Payload, payload) {
				return
			}
		case <-deadline:
			t.Fatalf("client %s: timeout waiting for %s %q", c.ID, typ, payload)
		}
	}
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStuckWorldDoesNotBlockOtherWorld(t *testing.T) {
	a, b := newFake("alpha"), newFake("beta")
	a.block = make(chan struct{})
	h := newFakeHub(t, a, b)
	ca := join(h, "ca", "alpha")
	waitFor(t, ca, "world_selected", "")

	h.forward <- Message{Type: "cmd", From: "ca", Payload: "hang"}
	<-a.entered

	cb := join(h, "cb", "beta")
	waitFor(t, cb, "world_selected", "")
	h.forward <- Message{Type: "cmd", From: "cb", Payload: "look"}
	waitFor(t, cb, "mud_text", "beta:look")

	// 卡住期間玩家仍可離開；離開後舊世界的遲到輸出不得送達
	h.forward <- Message{Type: "select_world", From: "ca", WorldID: "beta"}
	waitFor(t, ca, "world_selected", "")
	close(a.block)
	h.forward <- Message{Type: "cmd", From: "ca", Payload: "after"}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-ca.Send:
			if strings.Contains(m.Payload, "alpha:") {
				t.Fatalf("stale output from old world: %+v", m)
			}
			if strings.Contains(m.Payload, "beta:after") {
				return
			}
		case <-deadline:
			t.Fatal("timeout waiting for beta:after")
		}
	}
}

func TestRemoteAndLocalChatReachAllWorlds(t *testing.T) {
	a, b := newFake("alpha"), newFake("beta")
	h := newFakeHub(t, a, b)

	h.DeliverRemoteChat("remote", "hi") // 遠端節點路徑
	h.BroadcastChat("local", "yo")      // 本機路徑

	for _, w := range []*fakeRuntime{a, b} {
		eventually(t, func() bool {
			got := w.gotChats()
			return strings.Contains(got, "remote:hi") && strings.Contains(got, "local:yo")
		}, w.id+" should receive both chats")
	}
}

func TestBrowserClientCannotRelay(t *testing.T) {
	a, b := newFake("alpha"), newFake("beta")
	h := newFakeHub(t, a, b)
	attacker := join(h, "attacker", "alpha")
	waitFor(t, attacker, "world_selected", "")
	victim := join(h, "victim", "beta")
	waitFor(t, victim, "world_selected", "")

	h.forward <- Message{Type: "chat", From: "attacker", Payload: "dist_msg|x|*|cmd|{}"}
	h.forward <- Message{Type: "mud_html", From: "attacker", To: "victim", Payload: "<img>"}
	h.forward <- Message{Type: "cmd", From: "victim", Payload: "marker"}

	deadline := time.After(2 * time.Second)
	for done := false; !done; {
		select {
		case m := <-victim.Send:
			if m.Type == "chat" || m.Type == "mud_html" {
				t.Fatalf("browser message relayed: %+v", m)
			}
			done = strings.Contains(m.Payload, "beta:marker")
		case <-deadline:
			t.Fatal("timeout")
		}
	}
	h.DeliverRemoteChat("sync", "done")
	eventually(t, func() bool { return strings.Contains(a.gotChats(), "sync:done") }, "sync")
	if got := a.gotChats() + b.gotChats(); strings.Contains(got, "dist_msg") {
		t.Fatalf("browser chat reached worlds: %s", got)
	}
}

// 節點連線（cmd/fsmud 作為信令 Hub 時）的 WebRTC 信令轉送必須維持可用
func TestP2PNodeSignalingStillRelayed(t *testing.T) {
	h := newFakeHub(t, newFake("alpha"))
	n1 := &Client{ID: "n1", IsP2P: true, Send: make(chan Message, 64)}
	n2 := &Client{ID: "n2", IsP2P: true, Send: make(chan Message, 64)}
	h.register <- n1
	h.register <- n2
	for _, typ := range []string{"offer", "answer", "candidate"} {
		h.forward <- Message{Type: typ, From: "n1", To: "n2", Payload: "sig-" + typ}
		waitFor(t, n2, typ, "sig-"+typ)
	}
	h.forward <- Message{Type: "chat", From: "n1", Payload: "node-chat"}
	waitFor(t, n2, "chat", "node-chat")
}
