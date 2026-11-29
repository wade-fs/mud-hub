// Package platform 管理平台帳號與工作階段。
//
// 平台只決定「是誰」；角色資料與權限由各 World 決定。帳號檔不得位於任何世界可存取的目錄內。
package platform

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	MinPasswordBytes = 10
	// MaxPasswordBytes 是 bcrypt 實際使用的長度上限
	MaxPasswordBytes = 72
	maxAccounts      = 10_000
)

var (
	usernamePattern  = regexp.MustCompile(`^[a-z0-9_]{3,32}$`)
	characterPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

var (
	ErrInvalidName     = errors.New("帳號名稱須為 3 到 32 個小寫英文字母、數字或底線")
	ErrInvalidPassword = fmt.Errorf("密碼長度須為 %d 到 %d 位元組", MinPasswordBytes, MaxPasswordBytes)
	ErrNameTaken       = errors.New("帳號名稱已被使用")
	ErrNotFound        = errors.New("帳號不存在")
	// ErrBadCredentials 不區分帳號不存在、密碼錯誤與已停用，避免洩漏帳號是否存在
	ErrBadCredentials = errors.New("帳號或密碼錯誤")
	ErrCharacterTaken = errors.New("角色已屬於其他帳號，或此帳號在本世界已有角色")
	ErrTooManyAccount = errors.New("帳號數量已達上限")
)

// Account 是一個平台帳號
type Account struct {
	ID       string `json:"id"` // 建立後不變
	Name     string `json:"name"`
	Hash     string `json:"password_hash"`
	Disabled bool   `json:"disabled,omitempty"`
	// Generation 在密碼變更或停用時遞增，使先前的工作階段失效（包含其他程序所做的變更）
	Generation int       `json:"generation"`
	CreatedAt  time.Time `json:"created_at"`
	// Characters: world_id → 角色 ID
	Characters map[string]string `json:"characters,omitempty"`
}

type storeFile struct {
	Accounts []*Account `json:"accounts"`
}

// Store 以單一 JSON 檔保存帳號。每次操作都重新讀檔，寫入時以鎖定檔排除其他程序
// （伺服器與管理工具可能同時執行）。適合小型伺服器。
type Store struct {
	path string
	mu   sync.Mutex
	cost int
}

const (
	lockWait  = 5 * time.Second
	lockStale = 30 * time.Second
)

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: path, cost: bcrypt.DefaultCost}
	if _, err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() (*storeFile, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return &storeFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f storeFile
	if err := json.Unmarshal(raw, &f); err != nil {
		// 損毀時拒絕繼續，絕不以空資料覆寫
		return nil, fmt.Errorf("帳號檔 %s 損毀: %w", s.path, err)
	}
	return &f, nil
}

// update 在跨程序鎖內讀取、修改並原子寫回
func (s *Store) update(fn func(*storeFile) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()

	f, err := s.load()
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".accounts-*") // 權限 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if syncErr := tmp.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

func (s *Store) lockFile() (func(), error) {
	path := s.path + ".lock"
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		// 持有者異常結束時留下的鎖
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > lockStale {
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("帳號檔被鎖定: %s", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *storeFile) byName(name string) *Account {
	for _, a := range f.Accounts {
		if a.Name == name {
			return a
		}
	}
	return nil
}

func (f *storeFile) byID(id string) *Account {
	for _, a := range f.Accounts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func checkPassword(password string) error {
	if len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return ErrInvalidPassword
	}
	return nil
}

// Create 建立帳號
func (s *Store) Create(name, password string) (Account, error) {
	if !usernamePattern.MatchString(name) {
		return Account{}, ErrInvalidName
	}
	if err := checkPassword(password); err != nil {
		return Account{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return Account{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Account{}, err
	}
	created := Account{ID: hex.EncodeToString(id[:]), Name: name, Hash: string(hash), CreatedAt: time.Now().UTC()}
	err = s.update(func(f *storeFile) error {
		if f.byName(name) != nil {
			return ErrNameTaken
		}
		if len(f.Accounts) >= maxAccounts {
			return ErrTooManyAccount
		}
		a := created
		f.Accounts = append(f.Accounts, &a)
		return nil
	})
	if err != nil {
		return Account{}, err
	}
	return created, nil
}

// dummyHash 讓不存在的帳號也花相同的比對時間
var dummyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("no-such-account-password"), bcrypt.DefaultCost)
	return h
})

// Verify 檢查帳號密碼
func (s *Store) Verify(name, password string) (Account, error) {
	f, err := s.load()
	if err != nil {
		return Account{}, err
	}
	a := f.byName(name)
	hash := dummyHash()
	if a != nil {
		hash = []byte(a.Hash)
	}
	match := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	if a == nil || !match || a.Disabled {
		return Account{}, ErrBadCredentials
	}
	return *a, nil
}

// Get 依 ID 取得帳號
func (s *Store) Get(id string) (Account, error) {
	f, err := s.load()
	if err != nil {
		return Account{}, err
	}
	if a := f.byID(id); a != nil {
		return *a, nil
	}
	return Account{}, ErrNotFound
}

// List 回傳所有帳號，依名稱排序
func (s *Store) List() ([]Account, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(f.Accounts))
	for _, a := range f.Accounts {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b Account) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// SetPassword 變更密碼並撤銷既有工作階段
func (s *Store) SetPassword(name, password string) error {
	if err := checkPassword(password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return err
	}
	return s.modify(name, func(a *Account) { a.Hash = string(hash); a.Generation++ })
}

// SetDisabled 停用或啟用帳號；停用會撤銷既有工作階段
func (s *Store) SetDisabled(name string, disabled bool) error {
	return s.modify(name, func(a *Account) {
		a.Disabled = disabled
		a.Generation++
	})
}

func (s *Store) modify(name string, fn func(*Account)) error {
	return s.update(func(f *storeFile) error {
		a := f.byName(name)
		if a == nil {
			return ErrNotFound
		}
		fn(a)
		return nil
	})
}

// Character 回傳帳號在某世界綁定的角色 ID；沒有時為空字串
func (s *Store) Character(accountID, worldID string) (string, error) {
	a, err := s.Get(accountID)
	if err != nil {
		return "", err
	}
	return a.Characters[worldID], nil
}

// BindCharacter 綁定角色。每個帳號在每個世界一個角色，且角色只屬於一個帳號。
// 重複綁定相同的角色視為成功。角色 ID 不分大小寫比較（存檔系統可能不分大小寫）。
func (s *Store) BindCharacter(accountID, worldID, characterID string) error {
	if worldID == "" || !characterPattern.MatchString(characterID) {
		return ErrCharacterTaken
	}
	return s.update(func(f *storeFile) error {
		a := f.byID(accountID)
		if a == nil || a.Disabled {
			return ErrNotFound
		}
		if current, ok := a.Characters[worldID]; ok {
			if current == characterID {
				return nil
			}
			return ErrCharacterTaken
		}
		for _, other := range f.Accounts {
			if bound, ok := other.Characters[worldID]; ok && strings.EqualFold(bound, characterID) {
				return ErrCharacterTaken
			}
		}
		if a.Characters == nil {
			a.Characters = map[string]string{}
		}
		a.Characters[worldID] = characterID
		return nil
	})
}
