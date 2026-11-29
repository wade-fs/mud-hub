package federation

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	// ProtocolVersion 是本實作支援的 Envelope 版本
	ProtocolVersion = 1
	// MaxFrameBytes 單一傳輸訊框上限
	MaxFrameBytes = 64 * 1024
	// DefaultTTL 訊息預設有效時間
	DefaultTTL = 2 * time.Minute
	// MaxTTL 允許的最長有效時間，也限制重播快取需保留的時間
	MaxTTL = 5 * time.Minute
	// MaxClockSkew 允許寄件者時鐘超前的幅度。落後的容忍度等於訊息的有效時間。
	MaxClockSkew = 5 * time.Minute
	// Broadcast 表示所有節點或所有世界
	Broadcast = "*"
)

// 訊息類型
const (
	TypeNodeOnline  = "node.online"  // 僅 Hub 可發出
	TypeNodeOffline = "node.offline" // 僅 Hub 可發出
	TypeNodeStatus  = "node.status"
	TypeWorldInfo   = "world.info"
	TypeWorldChat   = "world.chat"
	TypeError       = "error" // 僅 Hub 可發出
)

var nodeTypes = map[string]bool{TypeNodeStatus: true, TypeWorldInfo: true, TypeWorldChat: true}
var hubTypes = map[string]bool{TypeNodeOnline: true, TypeNodeOffline: true, TypeError: true}

// SentByNode / SentByHub 回報該類型是否允許由節點 / Hub 發出
func SentByNode(msgType string) bool { return nodeTypes[msgType] }
func SentByHub(msgType string) bool  { return hubTypes[msgType] }

// Address 指定伺服器與世界。Federation 連接伺服器，世界由訊息指定。
type Address struct {
	NodeID  string `json:"node_id"`
	WorldID string `json:"world_id,omitempty"`
}

// Envelope 是被簽章的內容
type Envelope struct {
	Version   int             `json:"version"`
	MessageID string          `json:"message_id"`
	Timestamp time.Time       `json:"timestamp"`
	ExpiresAt time.Time       `json:"expires_at"`
	From      Address         `json:"from"`
	To        Address         `json:"to"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// Frame 是線上格式。簽章對象是 Envelope 的原始位元組，因此不需要 JSON 正規化。
type Frame struct {
	Envelope  []byte `json:"envelope"`
	Signature []byte `json:"signature"`
}

// 各類型的 payload
type ChatPayload struct {
	Sender string `json:"sender"`
	Text   string `json:"text"`
}

// WorldPayload 是 world.info 的內容（世界 manifest 的公開欄位）
type WorldPayload struct {
	WorldID string `json:"world_id"`
	Name    string `json:"name,omitempty"`
}

// StatusPayload 是 node.status 的內容：各世界目前的線上人數
type StatusPayload struct {
	Worlds []WorldStatus `json:"worlds"`
}

type WorldStatus struct {
	WorldID string `json:"world_id"`
	Online  int    `json:"online"`
}

type NodePayload struct {
	NodeID    string `json:"node_id"`
	PublicKey []byte `json:"public_key,omitempty"`
	Name      string `json:"name,omitempty"`
}

type ErrorPayload struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	MessageID string `json:"message_id,omitempty"`
}

var (
	ErrTooLarge     = errors.New("federation: frame too large")
	ErrMalformed    = errors.New("federation: malformed message")
	ErrVersion      = errors.New("federation: unsupported protocol version")
	ErrUnknownNode  = errors.New("federation: unknown sender")
	ErrBadSignature = errors.New("federation: bad signature")
	ErrExpired      = errors.New("federation: message expired")
	ErrClockSkew    = errors.New("federation: timestamp too far in the future")
	ErrReplay       = errors.New("federation: duplicate message")
	ErrReplayFull   = errors.New("federation: replay cache full")
)

var (
	nodeIDPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	worldIDPattern   = regexp.MustCompile(`^(\*|[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)
	messageIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{16,64}$`)
)

// NewEnvelope 建立一則由 from 發出的訊息
func NewEnvelope(from, to Address, msgType string, payload any, now time.Time) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Envelope{}, err
	}
	now = now.UTC()
	return Envelope{
		Version: ProtocolVersion, MessageID: hex.EncodeToString(id[:]),
		Timestamp: now, ExpiresAt: now.Add(DefaultTTL),
		From: from, To: to, Type: msgType, Payload: raw,
	}, nil
}

// Seal 簽章並編碼成線上格式。From.NodeID 一律設為簽章者。
func Seal(id *Identity, env Envelope) ([]byte, error) {
	env.From.NodeID = id.NodeID()
	body, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	frame, err := json.Marshal(Frame{Envelope: body, Signature: id.sign("envelope", body)})
	if err != nil {
		return nil, err
	}
	if len(frame) > MaxFrameBytes {
		return nil, ErrTooLarge
	}
	return frame, nil
}

// KeyLookup 回傳某節點的公鑰
type KeyLookup func(nodeID string) (ed25519.PublicKey, bool)

// Open 驗證線上格式：大小、版本、欄位、簽章與時效。
// 重播檢查由呼叫端以 ReplayCache 進行。收件節點與 Hub 都必須呼叫。
func Open(raw []byte, lookup KeyLookup, now time.Time) (Envelope, error) {
	var env Envelope
	if len(raw) > MaxFrameBytes {
		return env, ErrTooLarge
	}
	var frame Frame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return env, ErrMalformed
	}
	if err := json.Unmarshal(frame.Envelope, &env); err != nil {
		return Envelope{}, ErrMalformed
	}
	// 簽章驗證前只用 From.NodeID 查公鑰
	pub, ok := lookup(env.From.NodeID)
	if !ok || NodeID(pub) != env.From.NodeID {
		return Envelope{}, ErrUnknownNode
	}
	if !verify(pub, "envelope", frame.Envelope, frame.Signature) {
		return Envelope{}, ErrBadSignature
	}
	if err := env.validate(now); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

func (e Envelope) validate(now time.Time) error {
	switch {
	case e.Version != ProtocolVersion:
		return ErrVersion
	case !messageIDPattern.MatchString(e.MessageID),
		!nodeIDPattern.MatchString(e.From.NodeID),
		e.To.NodeID != Broadcast && !nodeIDPattern.MatchString(e.To.NodeID),
		!worldIDPattern.MatchString(e.From.WorldID),
		!worldIDPattern.MatchString(e.To.WorldID):
		return ErrMalformed
	case !SentByNode(e.Type) && !SentByHub(e.Type):
		return fmt.Errorf("%w: unknown type", ErrMalformed)
	case !e.ExpiresAt.After(e.Timestamp), e.ExpiresAt.Sub(e.Timestamp) > MaxTTL:
		return fmt.Errorf("%w: invalid lifetime", ErrMalformed)
	case e.Timestamp.Sub(now) > MaxClockSkew:
		return ErrClockSkew
	case !now.Before(e.ExpiresAt):
		return ErrExpired
	}
	return nil
}
