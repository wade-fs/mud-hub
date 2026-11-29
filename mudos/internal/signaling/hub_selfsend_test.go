package signaling

import (
	"testing"
	"time"

	"mudos/internal/gateway"
)

// Run() 不得阻塞寫入自己的 forward channel：世界以 p2p_broadcast 塞滿它時，
// 節點註冊不能讓 Hub 卡死（否則持有執行鎖並等待廣播的世界也會一起凍結）。
func TestNodeRegistrationDoesNotDeadlockFullHub(t *testing.T) {
	reg := gateway.NewRegistry()
	if err := reg.Register(newFake("alpha")); err != nil {
		t.Fatal(err)
	}
	h := NewGatewayHub(reg)
	h.forward = make(chan Message) // Run() 啟動前替換：沒有緩衝，等同永遠是滿的
	go h.Run()

	sent := make(chan struct{})
	go func() {
		h.register <- &Client{ID: "node", IsP2P: true, Send: make(chan Message, 64)}
		h.register <- &Client{ID: "after", WorldID: "alpha", Send: make(chan Message, 64)}
		close(sent)
	}()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("hub deadlocked while registering a node")
	}
}
