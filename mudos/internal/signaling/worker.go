package signaling

import (
	"log"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"mudos/driver"
	"mudos/internal/gateway"
)

// maxPendingJobs 每個世界可排隊的玩家指令與廣播上限
const maxPendingJobs = 512

// worldWorker 依 FIFO 順序執行單一世界的工作。
// 每個世界一個，使某世界的慢指令不會阻塞 Hub 或其他世界。
type worldWorker struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []func()
	closing bool
	done    chan struct{} // run() 結束後關閉
}

func newWorldWorker(worldID string) *worldWorker {
	w := &worldWorker{done: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	go w.run(worldID)
	return w
}

func (w *worldWorker) run(worldID string) {
	defer close(w.done)
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closing {
			w.cond.Wait()
		}
		if len(w.queue) == 0 {
			w.mu.Unlock()
			return
		}
		job := w.queue[0]
		w.queue[0] = nil
		w.queue = w.queue[1:]
		w.mu.Unlock()

		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("🛡️ [Hub:%s] recovered panic in world job: %v\n%s", worldID, rec, debug.Stack())
				}
			}()
			job()
		}()
	}
}

// quit 讓 worker 處理完已排入的工作後結束；回傳的 channel 於結束時關閉。永不阻塞。
// 呼叫後不得再排入工作。
func (w *worldWorker) quit() <-chan struct{} {
	w.mu.Lock()
	w.closing = true
	w.mu.Unlock()
	w.cond.Signal()
	return w.done
}

// post 排入一定要執行的工作（進出世界等生命週期操作）。永不阻塞。
func (w *worldWorker) post(job func()) {
	w.mu.Lock()
	w.queue = append(w.queue, job)
	w.mu.Unlock()
	w.cond.Signal()
}

// tryPost 排入可丟棄的工作；佇列已滿時回傳 false。永不阻塞。
func (w *worldWorker) tryPost(job func()) bool {
	w.mu.Lock()
	if len(w.queue) >= maxPendingJobs {
		w.mu.Unlock()
		return false
	}
	w.queue = append(w.queue, job)
	w.mu.Unlock()
	w.cond.Signal()
	return true
}

// worldSession 代表某客戶端在某世界的一次停留
type worldSession struct {
	rt      gateway.WorldRuntime
	worldID string
	closed  atomic.Bool
	sendMu  sync.Mutex // 保證 close() 返回後不再有該 session 的訊息送出

	pConn *driver.PlayerConnection // 僅限該世界的 worker 存取

	posted      bool          // 是否已排入世界的 worker；僅限 Hub.Run() 的 goroutine 存取
	released    chan struct{} // 此工作階段的存檔工作完成後關閉
	releaseOnce sync.Once
}

func (s *worldSession) release() { s.releaseOnce.Do(func() { close(s.released) }) }

// releaseAfter 讓尚未進入世界的工作階段在先前的存檔完成後才視為結束
func (s *worldSession) releaseAfter(prev <-chan struct{}) {
	go func() {
		<-prev
		s.release()
	}()
}

func (s *worldSession) close() {
	s.sendMu.Lock()
	s.closed.Store(true)
	s.sendMu.Unlock()
}

// ifOpen 僅在 session 仍有效時執行 fn（fn 不可阻塞）
func (s *worldSession) ifOpen(fn func()) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if !s.closed.Load() {
		fn()
	}
}

// sessionEnded 由 worker 回報給 Hub：進入世界失敗，或世界端主動中斷
type sessionEnded struct {
	sid     string
	session *worldSession
	err     error
}
