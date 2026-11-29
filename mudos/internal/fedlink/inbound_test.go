package fedlink

import (
	"fmt"
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

// 一個節點洗版時，其他節點的訊息不得被一起丟棄
func TestFloodingNodeDoesNotStarveOthers(t *testing.T) {
	l := newInboundLimiter()
	lines := 0
	l.logf = func(string, ...any) { lines++ }
	flood, quietSent, quietDelivered := 0, 0, 0
	// 60 秒：洗版節點每秒 100 則，安靜節點每秒 1 則（排在每秒的最後）
	for tick := 0; tick < 6000; tick++ {
		now := epoch.Add(time.Duration(tick) * 10 * time.Millisecond)
		if l.allow("noisy", now) {
			flood++
		}
		if tick%100 == 99 {
			quietSent++
			if l.allow("quiet", now) {
				quietDelivered++
			}
		}
	}
	if quietDelivered != quietSent {
		t.Errorf("quiet node: %d of %d delivered", quietDelivered, quietSent)
	}
	if limit := perNodeBurst + 60*perNodePerSecond; flood > limit || flood < limit-perNodePerSecond {
		t.Errorf("noisy node delivered %d, limit %d", flood, limit)
	}
	// 彙總記錄：約每 10 秒每節點一行，而非每則一行
	if lines == 0 || lines > 8 {
		t.Errorf("log lines = %d", lines)
	}
}

func TestInboundGlobalLimitAndBoundedState(t *testing.T) {
	l := newInboundLimiter()
	l.logf = func(string, ...any) {}
	delivered := 0
	for i := 0; i < 1000; i++ {
		if l.allow(fmt.Sprintf("node-%d", i), epoch) {
			delivered++
		}
	}
	if delivered != inboundBurst {
		t.Errorf("global limit: %d", delivered)
	}
	if len(l.nodes) > maxLimitedNodes || len(l.dropped) > maxLimitedNodes {
		t.Errorf("state grew: nodes=%d dropped=%d", len(l.nodes), len(l.dropped))
	}
	// 閒置的狀態會被回收，之後的新節點不受影響
	if !l.allow("late", epoch.Add(limiterIdle)) {
		t.Error("new node refused after idle entries should have been pruned")
	}
}
