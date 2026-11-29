package signaling

import (
	"strings"
	"sync"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, s)
}

func (l *eventLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.events, " ")
}

// slowSave 讓 DetachSession（net_dead 存檔）停住直到 gate 關閉
type slowSave struct {
	*fakeRuntime
	log  *eventLog
	gate chan struct{}
}

func (s *slowSave) DetachSession(p *driver.PlayerConnection) {
	s.log.add("save-start:" + s.id)
	if s.gate != nil {
		<-s.gate
	}
	s.log.add("save-done:" + s.id)
	s.fakeRuntime.DetachSession(p)
}

func (s *slowSave) AttachSession(sid, user, lang string, identity *driver.PlatformIdentity, out func(string), attached func()) (*driver.PlayerConnection, error) {
	s.log.add("enter:" + s.id + ":" + sid)
	return s.fakeRuntime.AttachSession(sid, user, lang, identity, out, attached)
}

func orderHub(t *testing.T) (*Hub, *eventLog, chan struct{}) {
	t.Helper()
	log := &eventLog{}
	gate := make(chan struct{})
	reg := gateway.NewRegistry()
	for _, w := range []gateway.WorldRuntime{
		&slowSave{fakeRuntime: newFake("alpha"), log: log, gate: gate},
		&slowSave{fakeRuntime: newFake("beta"), log: log},
	} {
		if err := reg.Register(w); err != nil {
			t.Fatal(err)
		}
	}
	h := NewGatewayHub(reg)
	h.releaseTimeout = 500 * time.Millisecond
	go h.Run()
	return h, log, gate
}

func joinAs(h *Hub, id, account, world string) *Client {
	c := &Client{ID: id, WorldID: world, Account: Account{ID: account, Name: account}, Send: make(chan Message, 256)}
	h.register <- c
	return c
}

func TestSecondLoginWaitsForTheFirstToSave(t *testing.T) {
	h, log, gate := orderHub(t)
	first := joinAs(h, "c1", "acct", "alpha")
	waitFor(t, first, "world_selected", "")

	// 另一條連線登入同一帳號，進入另一個世界
	second := joinAs(h, "c2", "acct", "beta")
	waitFor(t, first, "session_replaced", "")
	eventually(t, func() bool { return strings.Contains(log.String(), "save-start:alpha") }, "save started")
	time.Sleep(150 * time.Millisecond)
	if strings.Contains(log.String(), "enter:beta") {
		t.Fatalf("entered before the save finished: %s", log)
	}
	close(gate)
	waitFor(t, second, "world_selected", "")
	if got := log.String(); strings.Index(got, "save-done:alpha") > strings.Index(got, "enter:beta") {
		t.Fatalf("order: %s", got)
	}
}

// 等待中又切換世界或換連線，都不能跳過尚未完成的存檔
func TestSwitchingWhileWaitingCannotSkipTheSave(t *testing.T) {
	h, log, gate := orderHub(t)
	first := joinAs(h, "c1", "acct", "alpha")
	waitFor(t, first, "world_selected", "")

	h.forward <- Message{Type: "select_world", From: "c1", WorldID: "beta"}
	h.forward <- Message{Type: "leave_world", From: "c1"}
	h.forward <- Message{Type: "select_world", From: "c1", WorldID: "beta"}
	third := joinAs(h, "c3", "acct", "beta")
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(log.String(), "enter:beta") {
		t.Fatalf("skipped the pending save: %s", log)
	}
	// 逾時時拒絕進入
	waitFor(t, third, "world_error", "")
	h.forward <- Message{Type: "select_world", From: "c3", WorldID: "beta"}
	waitFor(t, third, "world_error", "")
	if strings.Contains(log.String(), "enter:beta") {
		t.Fatalf("entered after a timeout: %s", log)
	}
	close(gate)
	eventually(t, func() bool { return strings.Contains(log.String(), "save-done:alpha") }, "save done")
	h.forward <- Message{Type: "select_world", From: "c3", WorldID: "beta"}
	waitFor(t, third, "world_selected", "")
}

func TestOtherAccountsAndAnonymousClientsDoNotWait(t *testing.T) {
	h, _, gate := orderHub(t)
	defer close(gate)
	a := joinAs(h, "c1", "acct-a", "alpha")
	waitFor(t, a, "world_selected", "")
	h.forward <- Message{Type: "leave_world", From: "c1"} // alpha 的 worker 停在存檔
	b := joinAs(h, "c2", "acct-b", "beta")
	waitFor(t, b, "world_selected", "")
	anon := join(h, "c3", "beta")
	waitFor(t, anon, "world_selected", "")
}
