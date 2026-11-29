package federation

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
)

// 握手：Hub 送 Challenge，節點回 Hello，Hub 回 Welcome。
//
// Hello 的簽章包含節點實際連線的主機名稱 (Audience)。Hub 只接受自己的公開名稱，
// 因此惡意 Hub 無法把別的 Hub 的挑戰轉給節點簽章後冒充它。

type Challenge struct {
	Version   int    `json:"version"`
	Nonce     []byte `json:"nonce"`
	HubKey    []byte `json:"hub_key"`
	Signature []byte `json:"signature"` // Hub 對 nonce 的簽章，證明持有 HubKey
}

type Hello struct {
	Claims    []byte `json:"claims"`
	Signature []byte `json:"signature"`
}

type HelloClaims struct {
	Version   int    `json:"version"`
	PublicKey []byte `json:"public_key"`
	Nonce     []byte `json:"nonce"`
	Audience  string `json:"audience"`
	Name      string `json:"name,omitempty"`
}

type Welcome struct {
	NodeID string `json:"node_id"`
}

var ErrHandshake = errors.New("federation: handshake failed")

func NewChallenge(hub *Identity) (Challenge, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return Challenge{}, err
	}
	return Challenge{Version: ProtocolVersion, Nonce: nonce, HubKey: hub.Public(), Signature: hub.sign("challenge", nonce)}, nil
}

// Answer 由節點呼叫。pinnedHubID 非空時 Hub 的 NodeID 必須相符。
func Answer(node *Identity, c Challenge, audience, name, pinnedHubID string) (Hello, error) {
	if c.Version != ProtocolVersion {
		return Hello{}, ErrVersion
	}
	if len(c.Nonce) != 32 || !verify(c.HubKey, "challenge", c.Nonce, c.Signature) {
		return Hello{}, ErrHandshake
	}
	if pinnedHubID != "" && NodeID(c.HubKey) != pinnedHubID {
		return Hello{}, errors.New("federation: hub key does not match the pinned hub id")
	}
	claims, err := json.Marshal(HelloClaims{
		Version: ProtocolVersion, PublicKey: node.Public(), Nonce: c.Nonce,
		Audience: strings.ToLower(audience), Name: name,
	})
	if err != nil {
		return Hello{}, err
	}
	return Hello{Claims: claims, Signature: node.sign("hello", claims)}, nil
}

// VerifyHello 由 Hub 呼叫；成功時回傳節點的公鑰與清理過的名稱
func VerifyHello(h Hello, c Challenge, audience string) (ed25519.PublicKey, string, error) {
	var claims HelloClaims
	if err := json.Unmarshal(h.Claims, &claims); err != nil {
		return nil, "", ErrHandshake
	}
	if claims.Version != ProtocolVersion {
		return nil, "", ErrVersion
	}
	if !verify(claims.PublicKey, "hello", h.Claims, h.Signature) ||
		string(claims.Nonce) != string(c.Nonce) ||
		claims.Audience != strings.ToLower(audience) {
		return nil, "", ErrHandshake
	}
	return claims.PublicKey, CleanText(claims.Name, MaxNameRunes), nil
}
