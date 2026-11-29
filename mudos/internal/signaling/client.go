package signaling

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// maxClientMessageBytes 單一 WebSocket 訊息上限（需容納網頁編輯器存檔）
const maxClientMessageBytes = 1 << 20

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type Client struct {
	ID       string
	Username string
	Language string
	IsP2P    bool
	WorldID  string
	Conn     *websocket.Conn
	Hub      *Hub
	Send     chan Message

	session *worldSession // 僅限 Hub.Run() 的 goroutine 存取

	sendMu     sync.Mutex // 保護 Send 的寫入與關閉（輸出來自多個 goroutine）
	sendClosed bool
}

// trySend 非阻塞送出；Send 已關閉或緩衝區已滿時丟棄
func (c *Client) trySend(msg Message) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.sendClosed {
		return
	}
	select {
	case c.Send <- msg:
	default:
	}
}

func (c *Client) closeSend() {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if !c.sendClosed {
		c.sendClosed = true
		close(c.Send)
	}
}

func HandleWS(hub *Hub, w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	// 1. 從 URL 查詢參數中獲取資訊
	q := r.URL.Query()
	username := q.Get("username")
	if username == "" {
		username = "Anonymous"
	}
	isP2P := q.Get("p2p") == "true"
	worldID := strings.TrimSpace(q.Get("world"))

	// 2. 獲取瀏覽器語言 (Accept-Language)
	lang := r.Header.Get("Accept-Language")
	if lang != "" {
		if pos := strings.Index(lang, ","); pos != -1 {
			lang = lang[:pos]
		}
	}

	conn.SetReadLimit(maxClientMessageBytes)

	client := &Client{
		ID:       uuid.NewString(),
		Username: username,
		Language: lang,
		IsP2P:    isP2P,
		WorldID:  worldID,
		Conn:     conn,
		Hub:      hub,
		Send:     make(chan Message, 256),
	}

	hub.register <- client

	go client.writeLoop()
	go client.readLoop()
}

func (c *Client) readLoop() {
	defer func() {
		c.Hub.unregister <- c
		c.Conn.Close()
	}()

	for {
		_, data, err := c.Conn.ReadMessage()
		if err != nil {
			return
		}

		var msg Message
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}

		// 伺服器安全性處理：強制綁定發送者 ID，Username 則於 Hub.Run() 內依 Session 狀態補齊
		msg.From = c.ID
		c.Hub.forward <- msg
	}
}

func (c *Client) writeLoop() {
	for msg := range c.Send {
		if err := c.Conn.WriteJSON(msg); err != nil {
			return
		}
	}
}
