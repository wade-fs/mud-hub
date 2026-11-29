package federation

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// RelayConfig 設定 Hub 轉送端。零值欄位使用預設值。
//
// 信任政策是開放加入：任何持有金鑰者都能連入。身分無法冒用，但金鑰可以隨意產生，
// 所以每節點的速率限制與黑名單擋不住刻意產生大量身分的人；MaxNodes 是總量上限。
type RelayConfig struct {
	Identity *Identity
	// Hosts 是本 Hub 接受的主機名稱（節點連線網址中的 host[:port]）
	Hosts []string
	// SelfHost 非空時，另外接受以此主機名稱簽章的連線，但僅限 Hub 自己的金鑰
	// （Hub 伺服器以迴路位址連回自己，讓本機世界加入）
	SelfHost string
	// BlocklistPath 每行一個 node_id，# 之後為註解。握手與心跳時重新讀取。
	BlocklistPath string
	// Allow 非 nil 時只讓列出的節點加入（Hub 自己的節點一律允許）。握手與心跳時檢查。
	Allow *NodeList

	MaxNodes      int // 預設 64
	MaxPending    int // 同時進行中的握手，預設 32
	RatePerSecond int // 預設 10
	Burst         int // 預設 30
	MaxViolations int // 超速或無效訊息累計達此數即斷線，預設 100

	Timing
}

// Timing 是連線的時間參數。零值使用預設值。
type Timing struct {
	HandshakeTimeout time.Duration // 預設 10s
	PingInterval     time.Duration // 預設 30s
	IdleTimeout      time.Duration // 預設 90s
	WriteTimeout     time.Duration // 預設 10s
}

func (t *Timing) defaults() {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&t.HandshakeTimeout, 10*time.Second)
	def(&t.PingInterval, 30*time.Second)
	def(&t.IdleTimeout, 90*time.Second)
	def(&t.WriteTimeout, 10*time.Second)
}

const sendQueueSize = 256

// Relay 驗證並轉送節點訊息。轉送時保留原始訊框，收件節點可自行驗證簽章。
type Relay struct {
	cfg      RelayConfig
	upgrader websocket.Upgrader
	pending  chan struct{}
	replay   *ReplayCache

	mu     sync.Mutex
	nodes  map[string]*relayNode
	closed bool
}

type relayNode struct {
	id     string
	key    ed25519.PublicKey
	name   string
	conn   *wsConn
	limit  *RateLimiter
	errors *RateLimiter // 限制回給該節點的錯誤訊息
}

func NewRelay(cfg RelayConfig) (*Relay, error) {
	if cfg.Identity == nil || len(cfg.Hosts) == 0 {
		return nil, errors.New("federation relay: identity and at least one host name are required")
	}
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&cfg.MaxNodes, 64)
	def(&cfg.MaxPending, 32)
	def(&cfg.RatePerSecond, 10)
	def(&cfg.Burst, 30)
	def(&cfg.MaxViolations, 100)
	cfg.Timing.defaults()
	return &Relay{
		cfg: cfg,
		// 節點不是瀏覽器：帶 Origin 的請求一律拒絕
		upgrader: websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }},
		pending:  make(chan struct{}, cfg.MaxPending),
		replay:   NewReplayCache(200_000, 4_000),
		nodes:    map[string]*relayNode{},
	}, nil
}

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	select {
	case r.pending <- struct{}{}:
	default:
		http.Error(w, "too many pending connections", http.StatusServiceUnavailable)
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			<-r.pending
		}
	}
	defer release()

	ws, err := r.upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	n, err := r.handshake(ws)
	if err != nil {
		log.Printf("🚫 federation: 拒絕 %s 的連線: %v", req.RemoteAddr, err)
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
		ws.Close()
		return
	}
	release()
	defer r.remove(n)
	r.readLoop(n)
}

func (r *Relay) handshake(ws *websocket.Conn) (*relayNode, error) {
	ws.SetReadLimit(MaxFrameBytes)
	deadline := time.Now().Add(r.cfg.HandshakeTimeout)
	_ = ws.SetReadDeadline(deadline)
	_ = ws.SetWriteDeadline(deadline)

	challenge, err := NewChallenge(r.cfg.Identity)
	if err != nil {
		return nil, err
	}
	if err := ws.WriteJSON(challenge); err != nil {
		return nil, err
	}
	var hello Hello
	if err := ws.ReadJSON(&hello); err != nil {
		return nil, ErrHandshake
	}
	var pub ed25519.PublicKey
	var name string
	for _, host := range r.cfg.Hosts {
		if pub, name, err = VerifyHello(hello, challenge, host); err == nil {
			break
		}
	}
	if err != nil && r.cfg.SelfHost != "" {
		var selfPub ed25519.PublicKey
		var selfName string
		if selfPub, selfName, err = VerifyHello(hello, challenge, r.cfg.SelfHost); err == nil {
			if NodeID(selfPub) != r.cfg.Identity.NodeID() {
				err = ErrHandshake
			} else {
				pub, name = selfPub, selfName
			}
		}
	}
	if err != nil {
		return nil, err
	}
	id := NodeID(pub)
	if !r.admits(id) {
		return nil, errors.New("federation: node is blocked")
	}

	n := &relayNode{
		id: id, key: pub, name: name,
		limit:  NewRateLimiter(r.cfg.RatePerSecond, r.cfg.Burst),
		errors: NewRateLimiter(1, 5),
	}

	welcome, err := json.Marshal(Welcome{NodeID: id})
	if err != nil {
		return nil, err
	}

	// 鎖內只做不阻塞的操作
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.nodes[id]
	if r.closed || (old == nil && len(r.nodes) >= r.cfg.MaxNodes) {
		return nil, errors.New("federation: hub is full or shutting down")
	}
	// 持有相同金鑰的新連線取代舊連線（通常是舊連線尚未偵測到中斷）
	if old != nil {
		old.conn.close()
	}
	n.conn = newWSConn(ws, r.cfg.Timing, sendQueueSize, func() bool { return r.admits(id) })
	n.conn.send(welcome) // 佇列的第一則
	// 在鎖內排入佇列：任何節點都會先收到 node.online，才收到該節點的訊息
	for otherID, other := range r.nodes {
		if otherID == id {
			continue
		}
		r.notify(n, TypeNodeOnline, NodePayload{NodeID: otherID, PublicKey: other.key, Name: other.name})
		r.notify(other, TypeNodeOnline, NodePayload{NodeID: id, PublicKey: pub, Name: name})
	}
	r.nodes[id] = n
	log.Printf("🛰️ federation: 節點上線 %s (%s)", id[:16], name)
	return n, nil
}

func (r *Relay) remove(n *relayNode) {
	n.conn.close()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nodes[n.id] != n {
		return // 已被新連線取代
	}
	delete(r.nodes, n.id)
	for _, other := range r.nodes {
		r.notify(other, TypeNodeOffline, NodePayload{NodeID: n.id})
	}
	log.Printf("🛰️ federation: 節點離線 %s", n.id[:16])
}

// notify 送出 Hub 簽章的控制訊息。送不進佇列就斷線，讓節點重連後重新同步名單。
func (r *Relay) notify(n *relayNode, msgType string, payload any) {
	env, err := NewEnvelope(Address{}, Address{NodeID: n.id}, msgType, payload, time.Now())
	if err != nil {
		return
	}
	frame, err := Seal(r.cfg.Identity, env)
	if err != nil || !n.conn.send(frame) {
		n.conn.close()
	}
}

func (r *Relay) readLoop(n *relayNode) {
	violations := 0
	reject := func(code, messageID string) bool {
		violations++
		if violations >= r.cfg.MaxViolations {
			log.Printf("🚫 federation: 節點 %s 違規過多，中斷連線", n.id[:16])
			return false
		}
		if n.errors.Allow(time.Now()) {
			r.notify(n, TypeError, ErrorPayload{Code: code, Message: code, MessageID: messageID})
		}
		return true
	}
	// 只認這條連線握手時證明過的金鑰，節點無法以他人身分發送
	lookup := func(id string) (ed25519.PublicKey, bool) { return n.key, id == n.id }

	for {
		raw, err := n.conn.read()
		if err != nil {
			return
		}
		now := time.Now()
		if !n.limit.Allow(now) {
			if !reject("rate_limited", "") {
				return
			}
			continue
		}
		env, err := Open(raw, lookup, now)
		if err == nil && !SentByNode(env.Type) {
			err = ErrMalformed
		}
		if err == nil {
			err = r.replay.Accept(env, now)
		}
		if err != nil {
			if !reject(errorCode(err), env.MessageID) {
				return
			}
			continue
		}
		if !r.route(n, env, raw) && !reject("unknown_target", env.MessageID) {
			return
		}
	}
}

// route 轉送訊框。收件者佇列已滿時丟棄（盡力傳送），不影響其他節點。
func (r *Relay) route(from *relayNode, env Envelope, raw []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if env.To.NodeID != Broadcast {
		target, ok := r.nodes[env.To.NodeID]
		if ok {
			target.conn.send(raw)
		}
		return ok
	}
	for id, other := range r.nodes {
		if id != from.id {
			other.conn.send(raw)
		}
	}
	return true
}

// Close 中斷所有節點並拒絕新連線
func (r *Relay) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for _, n := range r.nodes {
		n.conn.close()
	}
}

// NodeCount 回傳目前在線節點數
func (r *Relay) NodeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.nodes)
}

// admits 回報 nodeID 是否可以加入或留在本 Hub。節點 ID 要到簽章驗證後才確定，
// 因此未列出的連線仍會占用握手名額。
func (r *Relay) admits(nodeID string) bool {
	if r.blocked(nodeID) {
		return false
	}
	if r.cfg.Allow == nil || nodeID == r.cfg.Identity.NodeID() {
		return true
	}
	listed, ok := r.cfg.Allow.Lookup(nodeID)
	return ok && listed
}

// blocked 讀取黑名單。檔案不存在代表沒有封鎖；其他讀取錯誤時一律拒絕。
func (r *Relay) blocked(nodeID string) bool {
	if r.cfg.BlocklistPath == "" {
		return false
	}
	raw, err := os.ReadFile(r.cfg.BlocklistPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		log.Printf("⚠️ federation: 無法讀取黑名單: %v", err)
		return true
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		if strings.EqualFold(strings.TrimSpace(line), nodeID) {
			return true
		}
	}
	return sc.Err() != nil
}

func errorCode(err error) string {
	for code, target := range map[string]error{
		"too_large": ErrTooLarge, "version": ErrVersion, "unknown_sender": ErrUnknownNode,
		"bad_signature": ErrBadSignature, "expired": ErrExpired, "clock_skew": ErrClockSkew,
		"replay": ErrReplay, "busy": ErrReplayFull,
	} {
		if errors.Is(err, target) {
			return code
		}
	}
	return "malformed"
}
