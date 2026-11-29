package federation

import (
	"sync"
	"time"
)

// ReplayCache 記住尚未過期的 message_id。過期的訊息由時效檢查拒絕，所以不需保留更久。
// 容量已滿時拒絕新訊息（寧可漏收也不接受重播）。
type ReplayCache struct {
	mu        sync.Mutex
	seen      map[string]replayEntry
	perSender map[string]int
	maxTotal  int
	maxSender int
	nextPrune time.Time
}

type replayEntry struct {
	sender  string
	expires time.Time
}

func NewReplayCache(maxTotal, maxPerSender int) *ReplayCache {
	return &ReplayCache{seen: map[string]replayEntry{}, perSender: map[string]int{}, maxTotal: maxTotal, maxSender: maxPerSender}
}

// Accept 記錄一則已通過 Open 的訊息；重複時回傳 ErrReplay
func (c *ReplayCache) Accept(env Envelope, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := env.From.NodeID + "/" + env.MessageID
	if _, dup := c.seen[key]; dup {
		return ErrReplay
	}
	full := func() bool { return len(c.seen) >= c.maxTotal || c.perSender[env.From.NodeID] >= c.maxSender }
	// 清理需走訪整個快取，限制頻率以免被洪水訊息拖垮
	if full() && !now.Before(c.nextPrune) {
		c.prune(now)
		c.nextPrune = now.Add(time.Second)
	}
	if full() {
		return ErrReplayFull
	}
	c.seen[key] = replayEntry{sender: env.From.NodeID, expires: env.ExpiresAt}
	c.perSender[env.From.NodeID]++
	return nil
}

func (c *ReplayCache) prune(now time.Time) {
	for key, e := range c.seen {
		if !now.Before(e.expires) {
			delete(c.seen, key)
			if c.perSender[e.sender]--; c.perSender[e.sender] <= 0 {
				delete(c.perSender, e.sender)
			}
		}
	}
}

// RateLimiter 是 token bucket。非並行安全，每條連線各自持有。
type RateLimiter struct {
	rate, burst, tokens float64
	last                time.Time
}

func NewRateLimiter(perSecond, burst int) *RateLimiter {
	return &RateLimiter{rate: float64(perSecond), burst: float64(burst), tokens: float64(burst)}
}

// Allow 回報此刻是否可以再處理一則訊息
func (r *RateLimiter) Allow(now time.Time) bool {
	if !r.last.IsZero() && now.After(r.last) {
		r.tokens = min(r.burst, r.tokens+now.Sub(r.last).Seconds()*r.rate)
	}
	r.last = now
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
}
