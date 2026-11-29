package signaling

import "time"

// 等待先前工作階段存檔的上限。逾時時拒絕進入，不冒覆蓋存檔的風險。
const defaultReleaseTimeout = 10 * time.Second

type sessionReady struct {
	sid      string
	session  *worldSession
	timedOut bool
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (h *Hub) awaitRelease(sid string, session *worldSession, prev <-chan struct{}, timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-prev:
		h.ready <- sessionReady{sid: sid, session: session}
	case <-timer.C:
		h.ready <- sessionReady{sid: sid, session: session, timedOut: true}
	}
}

// handleReady 僅限 Run() 的 goroutine 呼叫
func (h *Hub) handleReady(ev sessionReady) {
	prev, stillWaiting := h.waiting[ev.session]
	client := h.clients[ev.sid]
	if !stillWaiting || client == nil || client.session != ev.session {
		return // 等待期間已離開
	}
	delete(h.waiting, ev.session)
	if !ev.timedOut {
		h.postAttach(client, ev.session)
		return
	}
	client.session = nil
	client.WorldID = ""
	ev.session.close()
	ev.session.releaseAfter(prev)
	h.sendToClient(client, Message{
		Type: "world_error", From: "system", To: client.ID, WorldID: ev.session.worldID,
		Payload: "上一個工作階段仍在存檔，請稍後再試",
	})
	if h.defaultWorld == nil {
		h.sendLobbyState(client)
	}
}
