// Package federation 實作 Federation Protocol v1：伺服器身分、簽章 Envelope 與保護機制。
//
// 簽章只保證來源與完整性，不提供加密：Hub 看得到所有內容。
package federation

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Identity 是一台伺服器的金鑰。NodeID 由公鑰推導，因此無法冒用他人的 ID。
type Identity struct {
	private ed25519.PrivateKey
}

// NodeID 是公鑰的 SHA-256（十六進位）
func NodeID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func (id *Identity) Public() ed25519.PublicKey { return id.private.Public().(ed25519.PublicKey) }
func (id *Identity) NodeID() string            { return NodeID(id.Public()) }

// 簽章加上用途前綴，使某一用途的簽章不能拿去當另一用途
func (id *Identity) sign(purpose string, data []byte) []byte {
	return ed25519.Sign(id.private, signingInput(purpose, data))
}

func verify(pub ed25519.PublicKey, purpose string, data, signature []byte) bool {
	return len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, signingInput(purpose, data), signature)
}

func signingInput(purpose string, data []byte) []byte {
	return append([]byte("mudscript-federation-v1\x00"+purpose+"\x00"), data...)
}

// NewIdentity 產生新金鑰（不寫入磁碟）
func NewIdentity() (*Identity, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Identity{private: priv}, nil
}

// LoadOrCreateIdentity 讀取 PEM 金鑰；不存在時產生並以 0600 寫入。
// 既有檔案無法解析時回傳錯誤，絕不覆寫（遺失金鑰等於換身分）。
func LoadOrCreateIdentity(path string) (*Identity, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		return parseIdentity(raw)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	id, err := NewIdentity()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(id.private)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// 先寫暫存檔再以 hard link 建立目標：其他程序只會看到完整的檔案，且不會覆寫既有金鑰
	tmp, err := os.CreateTemp(filepath.Dir(path), ".node-key-*") // 權限 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	err = pem.Encode(tmp, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		raw, err := os.ReadFile(path) // 另一個程序搶先建立
		if err != nil {
			return nil, err
		}
		return parseIdentity(raw)
	}
	return id, nil
}

func parseIdentity(raw []byte) (*Identity, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("federation key: not a PEM file")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("federation key: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("federation key: not an Ed25519 key")
	}
	return &Identity{private: priv}, nil
}

// CheckKeyLocation 拒絕把金鑰放在 LPC 可存取的目錄內。
// roots 是各世界的 MudLib、Common、Data、Log 目錄。
func CheckKeyLocation(keyPath string, roots []string) error {
	key := canonicalPath(keyPath)
	for _, root := range roots {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(canonicalPath(root), key)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("federation key %s is inside %s, where game scripts can reach it", keyPath, root)
		}
	}
	return nil
}

// canonicalPath 取絕對路徑並解開已存在部分的 symlink
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	rest := ""
	for cur := abs; ; cur = filepath.Dir(cur) {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest)
		}
		if filepath.Dir(cur) == cur {
			return abs
		}
		rest = filepath.Join(filepath.Base(cur), rest)
	}
}
