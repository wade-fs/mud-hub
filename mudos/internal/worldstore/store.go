// Package worldstore 管理伺服器資料區中的上傳世界。
//
//	<root>/registry.json            登記清單，是唯一依據
//	<root>/<world_id>/<commit>/     該版本的程式（伺服器以唯讀方式載入）
//	<root>/.starting                正在啟動的世界，用來偵測啟動時的當機
//
// 清單上沒有的目錄一律忽略。root 必須位於任何世界可寫入的目錄之外。
package worldstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mudos/internal/manifest"
)

const (
	registryName = "registry.json"
	markerName   = ".starting"
	version      = 2
)

// Entry 是一個上傳世界的登記資料
type Entry struct {
	WorldID string `json:"world_id"`
	// Author 是 GitHub 儲存庫擁有者（取自網址），不是提交請求的平台帳號
	Author string `json:"author"`
	URL    string `json:"url"`
	// Ref 是併入時儲存庫的預設分支
	Ref string `json:"ref"`
	// ImportedBy、UpdatedBy 是提交請求的平台帳號名稱，只供管理者追查，不代表任何權限
	ImportedBy string `json:"imported_by,omitempty"`
	UpdatedBy  string `json:"updated_by,omitempty"`
	// Commit 是目前使用的版本，同時是版本目錄的名稱
	Commit string `json:"commit"`
	// Previous 是上一個版本，保留其目錄供退回
	Previous string `json:"previous,omitempty"`
	// FailedCommit 是最近一個無法啟動的版本。任何登入者都能要求更新，
	// 因此同一個壞版本不可一再重試
	FailedCommit string `json:"failed_commit,omitempty"`
	// Disabled 由伺服器在世界無法啟動時設定；成功發佈後清除
	Disabled       bool   `json:"disabled,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`
	// TakenDown 只由管理者設定與解除。與 Disabled 分開：擁有者重新發佈不能清除它
	TakenDown      bool   `json:"taken_down,omitempty"`
	TakedownReason string `json:"takedown_reason,omitempty"`
	// TakedownBy 是下架的管理者帳號名稱
	TakedownBy string `json:"takedown_by,omitempty"`
}

type registry struct {
	Version int     `json:"version"`
	Worlds  []Entry `json:"worlds"`
}

// Store 是一個上傳世界目錄
type Store struct{ root string }

// Root 是上傳世界目錄
func (s *Store) Root() string { return s.root }

// Find 回傳 worldID 的登記資料
func (s *Store) Find(worldID string) (Entry, bool, error) {
	entries, err := s.Entries()
	if err != nil {
		return Entry{}, false, err
	}
	for _, e := range entries {
		if e.WorldID == worldID {
			return e, true, nil
		}
	}
	return Entry{}, false, nil
}

// Put 新增或取代同一 world_id 的登記資料
func (s *Store) Put(e Entry) error {
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	for i := range entries {
		if entries[i].WorldID == e.WorldID {
			entries[i] = e
			return s.Save(entries)
		}
	}
	return s.Save(append(entries, e))
}

// New 回傳 root 的 Store；root 可以還不存在
func New(root string) *Store { return &Store{root: root} }

var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Entries 回傳登記的世界；沒有清單檔表示沒有任何世界
func (s *Store) Entries() ([]Entry, error) {
	raw, err := os.ReadFile(filepath.Join(s.root, registryName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r registry
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", registryName, err)
	}
	if r.Version != version {
		return nil, fmt.Errorf("%s 的版本 %d 不支援", registryName, r.Version)
	}
	return r.Worlds, nil
}

// Save 以原子替換寫入清單
func (s *Store) Save(entries []Entry) error {
	raw, err := json.MarshalIndent(registry{Version: version, Worlds: entries}, "", "  ")
	if err != nil {
		return err
	}
	return s.replace(registryName, append(raw, '\n'))
}

// replace 先寫入同目錄的暫存檔並落盤，再改名覆蓋
func (s *Store) replace(name string, data []byte) (err error) {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.root, "."+name+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.root, name))
}

// Disable 停用一個世界。停用的世界不會載入。
func (s *Store) Disable(worldID, reason string) error {
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	found := false
	for i := range entries {
		if entries[i].WorldID == worldID {
			entries[i].Disabled, entries[i].DisabledReason, found = true, reason, true
		}
	}
	if !found {
		return nil
	}
	return s.Save(entries)
}

// MarkFailed 記錄一個無法啟動的版本
func (s *Store) MarkFailed(worldID, commit string) error {
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	for i := range entries {
		if entries[i].WorldID == worldID {
			entries[i].FailedCommit = commit
			return s.Save(entries)
		}
	}
	return nil
}

// Dir 回傳 e 目前版本的目錄。清單內容在組成路徑前先驗證，
// 路徑上的各層也必須是真正的目錄而非連結。
func (s *Store) Dir(e Entry) (string, error) {
	if !manifest.ValidWorldID(e.WorldID) {
		return "", fmt.Errorf("world_id %q 無效", e.WorldID)
	}
	if !commitPattern.MatchString(e.Commit) {
		return "", fmt.Errorf("世界 %s 的 commit %q 無效", e.WorldID, e.Commit)
	}
	dir := s.root
	for _, part := range []string{e.WorldID, e.Commit} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			return "", fmt.Errorf("世界 %s 的程式目錄: %w", e.WorldID, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("世界 %s 的程式目錄 %s 不是目錄", e.WorldID, dir)
		}
	}
	return dir, nil
}

// SetStarting 記錄即將啟動的世界版本。啟動期間程序若中斷（例如記憶體耗盡），
// 紀錄會留到下次開機。
func (s *Store) SetStarting(worldID, commit string) error {
	return s.replace(markerName, []byte(worldID+" "+commit+"\n"))
}

// Starting 回傳遺留的啟動紀錄
func (s *Store) Starting() (worldID, commit string, found bool, err error) {
	raw, err := os.ReadFile(filepath.Join(s.root, markerName))
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	worldID, commit, _ = strings.Cut(strings.TrimSpace(string(raw)), " ")
	return worldID, commit, true, nil
}

// ClearStarting 移除啟動紀錄
func (s *Store) ClearStarting() error {
	err := os.Remove(filepath.Join(s.root, markerName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
