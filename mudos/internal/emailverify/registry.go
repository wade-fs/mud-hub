package emailverify

import (
	"encoding/json"
	"errors"
	"os"
	"sync"

	"mudos/internal/confine"
)

// IndexFile 是各世界資料目錄下的對應表檔名
const IndexFile = "email_index.json"

// Registry 記錄某個世界裡「哪個 email 已經有角色」。一個 email 在一個世界只能有一個角色。
type Registry struct {
	dir string
	mu  sync.Mutex
}

// NewRegistry 建立對應表，檔案放在 dir（世界的資料目錄）。dir 為空時不保存，只存在記憶體。
func NewRegistry(dir string) *Registry { return &Registry{dir: dir} }

var memoryOnly = struct {
	sync.Mutex
	m map[*Registry]map[string]string
}{m: map[*Registry]map[string]string{}}

func (r *Registry) load() (map[string]string, error) {
	if r.dir == "" {
		memoryOnly.Lock()
		defer memoryOnly.Unlock()
		if m := memoryOnly.m[r]; m != nil {
			out := make(map[string]string, len(m))
			for k, v := range m {
				out[k] = v
			}
			return out, nil
		}
		return map[string]string{}, nil
	}
	p, err := confine.New(r.dir, IndexFile)
	if err != nil {
		return nil, err
	}
	data, err := p.ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, ErrBadIndex
	}
	return m, nil
}

func (r *Registry) save(m map[string]string) error {
	if r.dir == "" {
		memoryOnly.Lock()
		memoryOnly.m[r] = m
		memoryOnly.Unlock()
		return nil
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	p, err := confine.New(r.dir, IndexFile)
	if err != nil {
		return err
	}
	tmp, err := confine.New(r.dir, IndexFile+".tmp")
	if err != nil {
		return err
	}
	if err := tmp.WriteFile(data, 0o600); err != nil {
		return err
	}
	return tmp.Rename(p)
}

// Owner 回傳已使用這個 email 的角色 ID；沒有時為 ""。地址無法判讀時視為已被使用，
// 讀不到對應表時也一樣：寧可擋下，不要放行重複建角。
func (r *Registry) Owner(email string) string {
	key, ok := Canonical(email)
	if !ok {
		return "?"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return "?"
	}
	return m[hashKey(key)]
}

// Bind 把 email 對應到角色。email 已屬於其他角色時回傳 false。
func (r *Registry) Bind(email, character string) bool {
	key, ok := Canonical(email)
	if !ok || character == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return false
	}
	h := hashKey(key)
	if owner := m[h]; owner != "" && owner != character {
		return false
	}
	m[h] = character
	return r.save(m) == nil
}

// Release 取消對應（角色被刪除時用）。回傳是否原本有對應。
func (r *Registry) Release(character string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return false
	}
	found := false
	for h, c := range m {
		if c == character {
			delete(m, h)
			found = true
		}
	}
	return found && r.save(m) == nil
}
