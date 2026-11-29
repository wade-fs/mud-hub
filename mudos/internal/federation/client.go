package federation

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ClientConfig 設定節點端。零值欄位使用預設值。
type ClientConfig struct {
	Identity *Identity
	// URL 是 Hub 端點，例如 wss://hub.example/federation
	URL string
	// Name 是顯示名稱（伺服器身分）。僅供顯示，不是經過認證的身分。
	Name string
	// Worlds 是向其他節點公告的本機世界
	Worlds []WorldPayload
	// Status 回傳各世界線上人數，非 nil 時定期公告。由背景 goroutine 呼叫，不得阻塞。
	Status         func() []WorldStatus
	StatusInterval time.Duration // 預設 60s
	// HubID 非空時，Hub 的公鑰指紋必須相符
	HubID string
	// Accept 非 nil 時決定是否接收某節點：不接收者的訊息不交給 Handler，也不出現在 Nodes()。
	// Hub 的控制訊息不受影響。
	// 清單可能隨時變更，因此在使用時判斷，不在節點上線時判斷。
	Accept func(nodeID string) bool
	// Handler 收到其他節點通過所有驗證的訊息時呼叫，依序在單一 goroutine 執行，不可長時間阻塞
	Handler func(msg Inbound)

	RatePerSecond int // 本地送出速率，預設 8（低於 Hub 的限制）
	Burst         int // 預設 20
	MinBackoff    time.Duration
	MaxBackoff    time.Duration

	Timing
}

// Inbound 是一則已驗證簽章、時效且非重播的遠端訊息
type Inbound struct {
	Envelope Envelope
	// NodeName 是寄件節點自行宣告並經清理的名稱
	NodeName string
}

type peer struct {
	key    ed25519.PublicKey
	name   string
	worlds map[string]string // world_id → 名稱
	online map[string]int    // world_id → 線上人數
}

// maxPeerWorlds 限制單一節點可公告的世界數
// maxPeers 限制記住的節點數。Hub 的節點上限較低，超出代表 Hub 行為異常。
const maxPeers = 256

const maxPeerWorlds = 32

// maxReportedOnline 是接受的線上人數上限（對方自行宣告）
const maxReportedOnline = 100_000

// PeerWorld 是其他節點公告的世界
type PeerWorld struct {
	WorldID string
	Name    string
	Online  int // 尚未收到狀態時為 0
}

// PeerInfo 是一個在線的其他節點。只有 NodeID 經過認證，其餘由對方自行宣告。
type PeerInfo struct {
	NodeID string
	Name   string
	Worlds []PeerWorld
}

var (
	ErrNotConnected = errors.New("federation: not connected")
	ErrBusy         = errors.New("federation: send queue full or rate limited")
)

// Client 維持與 Hub 的連線。所有方法皆可並行呼叫。
type Client struct {
	cfg      ClientConfig
	audience string
	replay   *ReplayCache
	cancel   context.CancelFunc
	finished chan struct{}

	mu    sync.Mutex
	conn  *wsConn // nil 表示未連線
	hubID string
	peers map[string]peer
	limit *RateLimiter

	announcing bool // 已排定公告本機世界
}

func NewClient(cfg ClientConfig) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return nil, errors.New("federation: hub URL must be ws:// or wss://")
	}
	if cfg.Identity == nil {
		return nil, errors.New("federation: identity is required")
	}
	if cfg.RatePerSecond <= 0 {
		cfg.RatePerSecond = 8
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 20
	}
	if cfg.StatusInterval <= 0 {
		cfg.StatusInterval = time.Minute
	}
	if cfg.MinBackoff <= 0 {
		cfg.MinBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = time.Minute
	}
	cfg.Timing.defaults()
	return &Client{
		cfg: cfg, audience: u.Host,
		replay: NewReplayCache(200_000, 4_000),
		peers:  map[string]peer{},
		limit:  NewRateLimiter(cfg.RatePerSecond, cfg.Burst),
	}, nil
}

// Start 在背景連線，中斷時以遞增間隔重連，直到 Stop
func (c *Client) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.finished = cancel, make(chan struct{})
	go c.run(ctx)
}

// Stop 中斷連線並等待背景工作結束。可重複呼叫。
func (c *Client) Stop() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	<-c.finished
}

func (c *Client) run(ctx context.Context) {
	defer close(c.finished)
	backoff := c.cfg.MinBackoff
	for ctx.Err() == nil {
		started := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		// 穩定連線過一段時間後，重新從最短間隔開始
		if time.Since(started) > c.cfg.MaxBackoff {
			backoff = c.cfg.MinBackoff
		}
		log.Printf("📡 federation: 與 Hub 中斷 (%v)，%s 後重連", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

// session 執行一次連線：握手後讀取訊息直到中斷
func (c *Client) session(ctx context.Context) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, c.cfg.HandshakeTimeout)
	defer cancelDial()
	ws, _, err := websocket.DefaultDialer.DialContext(dialCtx, c.cfg.URL, nil)
	if err != nil {
		return err
	}
	// Stop 時立即關閉，使阻塞中的讀取返回
	stopClose := context.AfterFunc(ctx, func() { ws.Close() })
	defer stopClose()
	defer ws.Close()

	ws.SetReadLimit(MaxFrameBytes)
	deadline := time.Now().Add(c.cfg.HandshakeTimeout)
	_ = ws.SetReadDeadline(deadline)
	_ = ws.SetWriteDeadline(deadline)

	var challenge Challenge
	if err := ws.ReadJSON(&challenge); err != nil {
		return err
	}
	hello, err := Answer(c.cfg.Identity, challenge, c.audience, c.cfg.Name, c.cfg.HubID)
	if err != nil {
		return err
	}
	if err := ws.WriteJSON(hello); err != nil {
		return err
	}
	var welcome Welcome
	if err := ws.ReadJSON(&welcome); err != nil {
		return err
	}
	if welcome.NodeID != c.cfg.Identity.NodeID() {
		return ErrHandshake
	}

	hubKey := ed25519.PublicKey(challenge.HubKey)
	conn := newWSConn(ws, c.cfg.Timing, sendQueueSize, nil)
	c.mu.Lock()
	c.conn, c.hubID, c.peers = conn, NodeID(hubKey), map[string]peer{}
	c.mu.Unlock()
	log.Printf("📡 federation: 已連上 Hub %s，本機節點 ID %s", NodeID(hubKey), welcome.NodeID)
	if c.cfg.Status != nil {
		go func() {
			ticker := time.NewTicker(c.cfg.StatusInterval)
			defer ticker.Stop()
			for {
				select {
				case <-conn.done:
					return
				case <-ticker.C:
					c.sendStatus()
				}
			}
		}()
	}
	defer func() {
		conn.close()
		c.mu.Lock()
		c.conn, c.peers = nil, map[string]peer{}
		c.mu.Unlock()
	}()

	for {
		raw, err := conn.read()
		if err != nil {
			return err
		}
		c.receive(raw, hubKey, time.Now())
	}
}

// receive 重新驗證每則訊息：不必信任 Hub 沒有竄改或重播
func (c *Client) receive(raw []byte, hubKey ed25519.PublicKey, now time.Time) {
	hubID := NodeID(hubKey)
	// Hub 的公鑰也可能同時是一個節點（Hub 伺服器自己連入），依訊息類型區分
	env, err := Open(raw, func(id string) (ed25519.PublicKey, bool) {
		if id == hubID {
			return hubKey, true
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		p, ok := c.peers[id]
		return p.key, ok
	}, now)
	if err == nil {
		err = c.replay.Accept(env, now)
	}
	if err != nil {
		log.Printf("⚠️ federation: 丟棄訊息: %v", err)
		return
	}
	self := c.cfg.Identity.NodeID()
	switch {
	case env.To.NodeID != self && env.To.NodeID != Broadcast:
		return
	case env.From.NodeID == hubID && SentByHub(env.Type):
		c.control(env)
	case env.Type == TypeWorldInfo:
		c.recordWorld(env)
	case env.Type == TypeNodeStatus:
		c.recordStatus(env)
	case !c.accepts(env.From.NodeID):
		// 世界資訊與狀態在上面照常記錄、由 Nodes() 隱藏：它們只在節點上線時與定期公告，
		// 若在此丟棄，解除封鎖後要等對方重新公告才看得到
		return
	case SentByNode(env.Type):
		c.mu.Lock()
		p, ok := c.peers[env.From.NodeID]
		c.mu.Unlock()
		if ok && c.cfg.Handler != nil {
			c.cfg.Handler(Inbound{Envelope: env, NodeName: p.name})
		}
	default:
		log.Printf("⚠️ federation: 節點不可發出 %s，丟棄", env.Type)
	}
}

func (c *Client) accepts(nodeID string) bool {
	return c.cfg.Accept == nil || c.cfg.Accept(nodeID)
}

func (c *Client) control(env Envelope) {
	if env.Type == TypeError {
		var p ErrorPayload
		if json.Unmarshal(env.Payload, &p) == nil {
			log.Printf("⚠️ federation: Hub 拒絕訊息 %s: %s", CleanText(p.MessageID, 64), CleanText(p.Code, 32))
		}
		return
	}
	var p NodePayload
	if json.Unmarshal(env.Payload, &p) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch env.Type {
	case TypeNodeOnline:
		// 公鑰必須與宣稱的 ID 相符
		_, known := c.peers[p.NodeID]
		if !known && len(c.peers) >= maxPeers {
			log.Printf("⚠️ federation: 節點清單已達上限 %d，忽略新節點", maxPeers)
			return
		}
		if len(p.PublicKey) == ed25519.PublicKeySize && NodeID(p.PublicKey) == p.NodeID {
			c.peers[p.NodeID] = peer{key: p.PublicKey, name: CleanText(p.Name, MaxNameRunes), worlds: map[string]string{}, online: map[string]int{}}
			c.scheduleAnnounce()
		}
	case TypeNodeOffline:
		delete(c.peers, p.NodeID)
	}
}

// scheduleAnnounce 讓新上線的節點知道本機世界。短暫延遲以合併連續的上線通知。
// 呼叫端須持有 c.mu。
func (c *Client) scheduleAnnounce() {
	if c.announcing || len(c.cfg.Worlds) == 0 {
		return
	}
	c.announcing = true
	time.AfterFunc(500*time.Millisecond, func() {
		c.mu.Lock()
		c.announcing = false
		c.mu.Unlock()
		for i, w := range c.cfg.Worlds {
			if i >= maxPeerWorlds {
				break
			}
			w.Name = CleanText(w.Name, MaxNameRunes)
			// 盡力傳送：未連線或超速時略過
			_ = c.Send(Address{NodeID: Broadcast}, w.WorldID, TypeWorldInfo, w)
		}
		c.sendStatus()
	})
}

func (c *Client) recordWorld(env Envelope) {
	var w WorldPayload
	if json.Unmarshal(env.Payload, &w) != nil || w.WorldID == "" || w.WorldID == Broadcast || !worldIDPattern.MatchString(w.WorldID) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.peers[env.From.NodeID]
	if !ok {
		return
	}
	if _, known := p.worlds[w.WorldID]; known || len(p.worlds) < maxPeerWorlds {
		p.worlds[w.WorldID] = CleanText(w.Name, MaxNameRunes)
	}
}

func (c *Client) sendStatus() {
	if c.cfg.Status == nil {
		return
	}
	worlds := c.cfg.Status()
	if len(worlds) > maxPeerWorlds {
		worlds = worlds[:maxPeerWorlds]
	}
	// 盡力傳送：下一次定期公告會補上
	_ = c.Send(Address{NodeID: Broadcast}, "", TypeNodeStatus, StatusPayload{Worlds: worlds})
}

// recordStatus 以最新一則狀態整個取代先前的內容
func (c *Client) recordStatus(env Envelope) {
	var status StatusPayload
	if json.Unmarshal(env.Payload, &status) != nil {
		return
	}
	online := map[string]int{}
	for _, w := range status.Worlds {
		if len(online) >= maxPeerWorlds {
			break
		}
		if w.WorldID != "" && w.WorldID != Broadcast && worldIDPattern.MatchString(w.WorldID) {
			online[w.WorldID] = min(max(w.Online, 0), maxReportedOnline)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.peers[env.From.NodeID]; ok {
		p.online = online
		c.peers[env.From.NodeID] = p
	}
}

// Nodes 回傳在線的其他節點及其公告的世界，依 ID 排序
func (c *Client) Nodes() []PeerInfo {
	all := c.allNodes()
	// 清單檢查可能讀檔，不在持有鎖時進行
	return slices.DeleteFunc(all, func(n PeerInfo) bool { return !c.accepts(n.NodeID) })
}

func (c *Client) allNodes() []PeerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]PeerInfo, 0, len(c.peers))
	for id, p := range c.peers {
		info := PeerInfo{NodeID: id, Name: p.name}
		for worldID, name := range p.worlds {
			info.Worlds = append(info.Worlds, PeerWorld{WorldID: worldID, Name: name, Online: p.online[worldID]})
		}
		slices.SortFunc(info.Worlds, func(a, b PeerWorld) int { return strings.Compare(a.WorldID, b.WorldID) })
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b PeerInfo) int { return strings.Compare(a.NodeID, b.NodeID) })
	return out
}

// Send 簽章並排入送出佇列。永不阻塞：未連線、超速或佇列已滿時回傳錯誤並丟棄訊息。
func (c *Client) Send(to Address, fromWorld, msgType string, payload any) error {
	if !SentByNode(msgType) {
		return ErrMalformed
	}
	now := time.Now()
	env, err := NewEnvelope(Address{WorldID: fromWorld}, to, msgType, payload, now)
	if err != nil {
		return err
	}
	frame, err := Seal(c.cfg.Identity, env)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return ErrNotConnected
	}
	if !c.limit.Allow(now) || !c.conn.send(frame) {
		return ErrBusy
	}
	return nil
}

// Peers 回傳目前在線的其他節點（ID → 顯示名稱）
func (c *Client) Peers() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.peers))
	for id, p := range c.peers {
		out[id] = p.name
	}
	return out
}

// Connected 回報是否已完成握手
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}
