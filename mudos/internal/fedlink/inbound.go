package fedlink

import (
	"log"
	"sync"
	"time"

	"mudos/internal/federation"
)

// 遠端聊天送進世界的速率上限。先檢查各節點額度，通過者才消耗總額度，
// 因此超速的節點不會用掉其他節點的份。開放加入下，大量身分仍可用掉總額度；
// 需要時以接收端允許清單限制。
const (
	perNodePerSecond = 5
	perNodeBurst     = 15
	inboundPerSecond = 20
	inboundBurst     = 60

	maxLimitedNodes = 256
	// 閒置超過此時間的節點額度早已回滿，移除後重建沒有差別
	limiterIdle     = time.Minute
	dropLogInterval = 10 * time.Second
)

type nodeLimit struct {
	rate *federation.RateLimiter
	used time.Time
}

type inboundLimiter struct {
	mu      sync.Mutex
	global  *federation.RateLimiter
	nodes   map[string]*nodeLimit
	dropped map[string]int // 自上次記錄以來各節點被丟棄的數量
	logged  time.Time
	logf    func(string, ...any)
}

func newInboundLimiter() *inboundLimiter {
	return &inboundLimiter{
		global: federation.NewRateLimiter(inboundPerSecond, inboundBurst),
		nodes:  map[string]*nodeLimit{}, dropped: map[string]int{}, logf: log.Printf,
	}
}

func (l *inboundLimiter) node(nodeID string, now time.Time) *nodeLimit {
	if n, ok := l.nodes[nodeID]; ok {
		return n
	}
	if len(l.nodes) >= maxLimitedNodes {
		for id, n := range l.nodes {
			if now.Sub(n.used) >= limiterIdle {
				delete(l.nodes, id)
			}
		}
		if len(l.nodes) >= maxLimitedNodes {
			return nil
		}
	}
	n := &nodeLimit{rate: federation.NewRateLimiter(perNodePerSecond, perNodeBurst)}
	l.nodes[nodeID] = n
	return n
}

// allow 回報是否可以將 nodeID 的訊息送進世界。nodeID 必須是簽章驗證過的寄件節點。
func (l *inboundLimiter) allow(nodeID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	allowed := false
	if n := l.node(nodeID, now); n != nil {
		n.used = now
		allowed = n.rate.Allow(now) && l.global.Allow(now)
	}
	if !allowed && len(l.dropped) < maxLimitedNodes {
		l.dropped[nodeID]++
	}
	l.report(now)
	return allowed
}

// report 彙總記錄丟棄數量，避免洪水訊息灌爆記錄檔
func (l *inboundLimiter) report(now time.Time) {
	if len(l.dropped) == 0 || now.Sub(l.logged) < dropLogInterval {
		return
	}
	l.logged = now
	for id, count := range l.dropped {
		l.logf("⚠️ federation: 超過接收速率，丟棄節點 %.8s 的 %d 則訊息", id, count)
	}
	clear(l.dropped)
}
