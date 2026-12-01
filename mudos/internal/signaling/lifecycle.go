package signaling

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"mudos/internal/gateway"
)

// 世界卸載與伺服器關機。
//
// 連線狀態由 Hub 持有，因此卸載流程由 Hub 統籌：
//   停止接受新玩家 → 線上玩家 DetachSession（觸發 net_dead 存檔）→ 結束該世界 worker → Driver.Stop
// Driver 停止後不重用。

// ShutdownTimeout 關機時等待所有世界存檔的上限
const ShutdownTimeout = 20 * time.Second

type unloadRequest struct {
	worldID string // 空字串代表全部（伺服器關機）
	notice  string // 單一世界卸載時給該世界玩家的訊息
	reply   chan []unloading
}

const defaultUnloadNotice = "世界暫時關閉（可能正在更新），請稍後再進入"

type unloading struct {
	rt      gateway.WorldRuntime
	drained <-chan struct{} // 該世界 worker 處理完所有工作後關閉
}

type addRequest struct {
	rt    gateway.WorldRuntime
	reply chan error
}

// AddWorld 在伺服器執行中加入一個已啟動且接好各項服務的世界。成功後玩家即可進入。
// 失敗時呼叫端仍須停止 rt。可由任何 goroutine 呼叫（需要 Run() 執行中）。
func (h *Hub) AddWorld(ctx context.Context, rt gateway.WorldRuntime) error {
	req := addRequest{rt: rt, reply: make(chan error, 1)}
	select {
	case h.adds <- req:
	case <-ctx.Done():
		return fmt.Errorf("hub did not accept add request: %w", ctx.Err())
	}
	// 請求已被接收，結果一定會回覆；中途放棄會讓呼叫端停止一個已註冊的世界
	return <-req.reply
}

// handleAdd 僅限 Run() 的 goroutine 呼叫
func (h *Hub) handleAdd(req addRequest) {
	reg, ok := h.registry.(*gateway.Registry)
	switch {
	case h.closing:
		req.reply <- errors.New("伺服器正在關閉")
		return
	case !ok || h.defaultWorld != nil:
		req.reply <- errors.New("單一世界模式不能加入世界")
		return
	}
	if _, exists := reg.Get(req.rt.WorldID()); exists {
		req.reply <- fmt.Errorf("世界 %s 已經載入", req.rt.WorldID())
		return
	}
	// 回呼必須在玩家能進入之前綁定
	h.bindRuntimeCallbacks(req.rt)
	if err := reg.Register(req.rt); err != nil {
		req.reply <- err
		return
	}
	h.refreshLobby()
	req.reply <- nil
}

// refreshLobby 把最新的世界清單送給停在大廳的客戶端
func (h *Hub) refreshLobby() {
	for _, client := range h.clients {
		if client.session == nil {
			h.sendLobbyState(client)
		}
	}
}

// UnloadWorld 卸載單一世界，其他世界不受影響。可由任何 goroutine 呼叫（需要 Run() 執行中）。
//
// ctx 到期時（例如該世界的 LPC 卡在迴圈中）仍會停止其背景排程並回傳錯誤；
// 此時尚未處理的玩家可能沒有存檔，卡住的 goroutine 要到程序結束才會消失。
func (h *Hub) UnloadWorld(ctx context.Context, worldID string) error {
	return h.UnloadWorldWithNotice(ctx, worldID, defaultUnloadNotice)
}

// UnloadWorldWithNotice 與 UnloadWorld 相同，但指定給該世界玩家的訊息
func (h *Hub) UnloadWorldWithNotice(ctx context.Context, worldID, notice string) error {
	if worldID == "" {
		return errors.New("world id is required")
	}
	return h.unload(ctx, worldID, notice)
}

// Shutdown 停止接受新玩家並卸載所有世界
func (h *Hub) Shutdown(ctx context.Context) error {
	return h.unload(ctx, "", "")
}

func (h *Hub) unload(ctx context.Context, worldID, notice string) error {
	req := unloadRequest{worldID: worldID, notice: notice, reply: make(chan []unloading, 1)}
	select {
	case h.unloads <- req:
	case <-ctx.Done():
		return fmt.Errorf("hub did not accept unload request: %w", ctx.Err())
	}

	var targets []unloading
	select {
	case targets = <-req.reply:
	case <-ctx.Done():
		return fmt.Errorf("hub did not answer unload request: %w", ctx.Err())
	}
	if worldID != "" && len(targets) == 0 {
		return fmt.Errorf("unknown world: %s", worldID)
	}

	var errs []error
	for _, target := range targets {
		select {
		case <-target.drained:
		case <-ctx.Done():
			// ctx 與 drained 同時就緒時，以實際完成為準
			select {
			case <-target.drained:
			default:
				errs = append(errs, fmt.Errorf("world %s did not finish in time: %w", target.rt.WorldID(), ctx.Err()))
			}
		}
		target.rt.Stop()
		log.Printf("🛑 世界 [%s] 已停止", target.rt.WorldID())
	}
	return errors.Join(errs...)
}

// handleUnload 僅限 Run() 的 goroutine 呼叫，不得阻塞
func (h *Hub) handleUnload(req unloadRequest) {
	all := req.worldID == ""
	if all {
		h.closing = true
	}

	var runtimes []gateway.WorldRuntime
	if reg, ok := h.registry.(*gateway.Registry); ok && reg != nil {
		for _, rt := range reg.Runtimes() {
			if all || rt.WorldID() == req.worldID {
				runtimes = append(runtimes, rt)
				// 先移出 Registry：之後的 select_world 與跨界訊息都找不到它
				reg.Remove(rt.WorldID())
			}
		}
	}
	if h.defaultWorld != nil && len(runtimes) > 0 {
		h.closing = true // 單一世界模式：唯一的世界卸載後不再接受玩家
	}

	targets := make([]unloading, 0, len(runtimes))
	for _, rt := range runtimes {
		id := rt.WorldID()
		for _, client := range h.clients {
			if client.session != nil && client.session.worldID == id {
				h.detachWorld(client, true)
				if h.defaultWorld == nil {
					h.sendLobbyState(client)
					if !all {
						h.sendToClient(client, Message{
							Type: "world_error", From: "system", To: client.ID, WorldID: id,
							Payload: req.notice,
						})
					}
				}
			}
		}
		worker := h.worker(id)
		delete(h.workers, id)
		targets = append(targets, unloading{rt: rt, drained: worker.quit()})
	}
	if !all && len(targets) > 0 && h.defaultWorld == nil {
		h.refreshLobby()
	}
	req.reply <- targets
}

// Serve 執行 HTTP 伺服器，直到 ctx 取消（收到關機訊號）或伺服器出錯，
// 然後讓所有線上玩家存檔並停止所有世界。listener 為 nil 時依 srv.Addr 監聽。
func Serve(ctx context.Context, srv *http.Server, listener net.Listener, hub *Hub, timeout time.Duration) error {
	serveErr := make(chan error, 1)
	go func() {
		if listener != nil {
			serveErr <- srv.Serve(listener)
		} else {
			serveErr <- srv.ListenAndServe()
		}
	}()

	var result error
	select {
	case err := <-serveErr:
		result = fmt.Errorf("HTTP server: %w", err)
	case <-ctx.Done():
		log.Println("🛑 收到關機訊號，正在讓線上玩家存檔...")
		// 停止接受新連線；已升級的 WebSocket 不受影響，由 Hub.Shutdown 處理
		_ = srv.Close()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return errors.Join(result, hub.Shutdown(shutdownCtx))
}
