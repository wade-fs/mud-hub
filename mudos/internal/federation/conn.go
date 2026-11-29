package federation

import (
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// wsConn 包裝握手完成後的連線：所有資料與 ping 都由單一寫入 goroutine 送出
// （gorilla/websocket 不允許並行寫入），寫入有逾時，送出佇列不阻塞呼叫者。
type wsConn struct {
	ws     *websocket.Conn
	queue  chan []byte
	done   chan struct{}
	once   sync.Once
	timing Timing
}

// healthy 非 nil 時於每次心跳呼叫，回傳 false 即中斷連線
func newWSConn(ws *websocket.Conn, timing Timing, queueSize int, healthy func() bool) *wsConn {
	c := &wsConn{ws: ws, queue: make(chan []byte, queueSize), done: make(chan struct{}), timing: timing}
	extend := func() error { return ws.SetReadDeadline(time.Now().Add(timing.IdleTimeout)) }
	_ = extend()
	ws.SetPongHandler(func(string) error { return extend() })
	ws.SetPingHandler(func(data string) error {
		_ = ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(timing.WriteTimeout))
		return extend()
	})
	go c.writeLoop(healthy)
	return c
}

func (c *wsConn) writeLoop(healthy func() bool) {
	ping := time.NewTicker(c.timing.PingInterval)
	defer ping.Stop()
	defer c.close()
	for {
		select {
		case <-c.done:
			return
		case frame := <-c.queue:
			_ = c.ws.SetWriteDeadline(time.Now().Add(c.timing.WriteTimeout))
			if err := c.ws.WriteMessage(websocket.TextMessage, frame); err != nil {
				return
			}
		case <-ping.C:
			if healthy != nil && !healthy() {
				return
			}
			if err := c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(c.timing.WriteTimeout)); err != nil {
				return
			}
		}
	}
}

// send 排入送出佇列；已關閉或佇列已滿時回傳 false。永不阻塞。
func (c *wsConn) send(frame []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.queue <- frame:
		return true
	default:
		return false
	}
}

func (c *wsConn) read() ([]byte, error) {
	_, data, err := c.ws.ReadMessage()
	if err == nil {
		err = c.ws.SetReadDeadline(time.Now().Add(c.timing.IdleTimeout))
	}
	return data, err
}

func (c *wsConn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.ws.Close()
	})
}
