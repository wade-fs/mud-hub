package signaling

import (
	"context"
	"time"
)

// Account 是通過平台認證的身分
type Account struct {
	ID    string
	Name  string
	Admin bool
}

// SessionCookie 是保存平台工作階段的 Cookie 名稱
const SessionCookie = "mud_session"

// Authenticator 驗證平台工作階段 token。可由任何 goroutine 呼叫。
type Authenticator func(token string) (Account, bool)

type kickRequest struct {
	token  string
	reason string
}

// RequireAuth 要求 /ws 帶有有效的工作階段。須在 Run() 與接受連線之前呼叫。
func (h *Hub) RequireAuth(auth Authenticator) { h.auth = auth }

// SweepSessions 中斷工作階段已失效（登出、改密碼、停用、過期）的連線，直到 ctx 結束。
// trigger 收到值時立即檢查。驗證在呼叫端 goroutine 進行，不佔用 Hub。
func (h *Hub) SweepSessions(ctx context.Context, interval time.Duration, trigger <-chan struct{}) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-trigger:
		}
		reply := make(chan []string, 1)
		select {
		case h.tokenRequests <- reply:
		case <-ctx.Done():
			return
		}
		for _, token := range <-reply {
			if _, ok := h.auth(token); !ok {
				select {
				case h.kicks <- kickRequest{token: token, reason: "登入已失效，請重新登入"}:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// drop 中斷一個客戶端（僅限 Run() 的 goroutine 呼叫）
func (h *Hub) drop(client *Client, msgType, reason string) {
	h.sendToClient(client, Message{Type: msgType, From: "system", To: client.ID, Payload: reason})
	delete(h.clients, client.ID)
	h.detachWorld(client, false)
	client.closeSend() // writeLoop 送完佇列後關閉連線
}

func (h *Hub) handleKick(req kickRequest) {
	for _, client := range h.clients {
		if client.Token == req.token {
			h.drop(client, "auth_required", req.reason)
		}
	}
}

func (h *Hub) liveTokens() []string {
	var out []string
	for _, client := range h.clients {
		if client.Token != "" {
			out = append(out, client.Token)
		}
	}
	return out
}
