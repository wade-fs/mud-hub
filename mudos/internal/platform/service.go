package platform

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	// SessionTTL 工作階段有效時間
	SessionTTL = 7 * 24 * time.Hour

	maxFailures    = 5
	failureWindow  = 5 * time.Minute
	maxSessions    = 20_000
	perAccountSess = 10
)

var (
	ErrThrottled          = errors.New("嘗試次數過多，請稍後再試")
	ErrRegistrationClosed = errors.New("本伺服器不開放註冊")
	ErrReservedName       = errors.New("此帳號名稱保留給管理者")
	ErrNoSession          = errors.New("尚未登入或登入已失效")
)

// Config 設定平台服務
type Config struct {
	Store *Store
	// Admins 是管理者帳號名稱。這些名稱不能自行註冊，須以管理工具建立。
	Admins           []string
	OpenRegistration bool
}

// Identity 是一個有效工作階段所代表的身分
type Identity struct {
	AccountID string
	Name      string
	Admin     bool
}

type session struct {
	accountID  string
	generation int
	expires    time.Time
}

// Service 管理工作階段與嘗試次數限制。工作階段只存於記憶體，重啟後需重新登入。
//
// 反向代理之後所有連線的來源位址相同，因此限制以帳號與全域為準，不以 IP。
// 代價是他人可以讓某帳號暫時無法登入。
type Service struct {
	cfg Config
	now func() time.Time
	// hashing 限制同時進行的密碼運算，避免耗盡 CPU
	hashing chan struct{}

	mu       sync.Mutex
	sessions map[[sha256.Size]byte]session
	failures map[string][]time.Time
	tokens   float64 // 全域 token bucket
	refilled time.Time
}

const (
	globalRate  = 5.0
	globalBurst = 20.0
)

func NewService(cfg Config) *Service {
	return &Service{
		cfg: cfg, now: time.Now, hashing: make(chan struct{}, 4),
		sessions: map[[sha256.Size]byte]session{}, failures: map[string][]time.Time{},
		tokens: globalBurst,
	}
}

func (s *Service) Store() *Store { return s.cfg.Store }

func (s *Service) isAdmin(name string) bool { return slices.Contains(s.cfg.Admins, name) }

// allow 消耗一個全域嘗試額度
func (s *Service) allow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.refilled.IsZero() {
		s.tokens = min(globalBurst, s.tokens+now.Sub(s.refilled).Seconds()*globalRate)
	}
	s.refilled = now
	if s.tokens < 1 {
		return false
	}
	s.tokens--
	return true
}

// reserveAttempt 先記為一次失敗，成功後清除；並行嘗試因此也受限制
func (s *Service) reserveAttempt(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	recent := slices.DeleteFunc(s.failures[name], func(t time.Time) bool { return now.Sub(t) >= failureWindow })
	if len(recent) >= maxFailures {
		s.failures[name] = recent
		return false
	}
	// 不存在的帳號名稱也記錄，但限制總量
	if len(s.failures) > 4*maxAccounts {
		s.failures = map[string][]time.Time{}
	}
	s.failures[name] = append(recent, now)
	return true
}

func (s *Service) clearFailures(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, name)
}

func (s *Service) withHashing(fn func()) {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	fn()
}

// Register 建立帳號並登入
func (s *Service) Register(name, password string) (string, Identity, error) {
	if !s.cfg.OpenRegistration {
		return "", Identity{}, ErrRegistrationClosed
	}
	if s.isAdmin(name) {
		return "", Identity{}, ErrReservedName
	}
	if !s.allow() {
		return "", Identity{}, ErrThrottled
	}
	var account Account
	var err error
	s.withHashing(func() { account, err = s.cfg.Store.Create(name, password) })
	if err != nil {
		return "", Identity{}, err
	}
	return s.open(account)
}

// Login 驗證密碼並建立工作階段
func (s *Service) Login(name, password string) (string, Identity, error) {
	if !usernamePattern.MatchString(name) || len(password) > MaxPasswordBytes {
		return "", Identity{}, ErrBadCredentials
	}
	if !s.allow() || !s.reserveAttempt(name) {
		return "", Identity{}, ErrThrottled
	}
	var account Account
	var err error
	s.withHashing(func() { account, err = s.cfg.Store.Verify(name, password) })
	if err != nil {
		return "", Identity{}, err
	}
	s.clearFailures(name)
	return s.open(account)
}

func (s *Service) open(a Account) (string, Identity, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", Identity{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var mine [][sha256.Size]byte
	for key, sess := range s.sessions {
		if !now.Before(sess.expires) {
			delete(s.sessions, key)
		} else if sess.accountID == a.ID {
			mine = append(mine, key)
		}
	}
	// 超過每帳號上限時淘汰最早到期者
	slices.SortFunc(mine, func(x, y [sha256.Size]byte) int { return s.sessions[x].expires.Compare(s.sessions[y].expires) })
	for len(mine) >= perAccountSess {
		delete(s.sessions, mine[0])
		mine = mine[1:]
	}
	if len(s.sessions) >= maxSessions {
		return "", Identity{}, ErrThrottled
	}
	// 只保存 token 的雜湊
	s.sessions[sha256.Sum256([]byte(token))] = session{accountID: a.ID, generation: a.Generation, expires: now.Add(SessionTTL)}
	return token, Identity{AccountID: a.ID, Name: a.Name, Admin: s.isAdmin(a.Name)}, nil
}

// Session 驗證 token。每次都核對帳號目前狀態，因此停用與改密碼立即生效。
func (s *Service) Session(token string) (Identity, error) {
	if token == "" {
		return Identity{}, ErrNoSession
	}
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	sess, ok := s.sessions[key]
	now := s.now()
	s.mu.Unlock()
	if !ok || !now.Before(sess.expires) {
		return Identity{}, ErrNoSession
	}
	a, err := s.cfg.Store.Get(sess.accountID)
	if err != nil || a.Disabled || a.Generation != sess.generation {
		return Identity{}, ErrNoSession
	}
	return Identity{AccountID: a.ID, Name: a.Name, Admin: s.isAdmin(a.Name)}, nil
}

// Logout 撤銷一個工作階段
func (s *Service) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sha256.Sum256([]byte(token)))
}

// ChangePassword 驗證舊密碼後變更，撤銷所有工作階段並回傳新的 token
func (s *Service) ChangePassword(token, oldPassword, newPassword string) (string, error) {
	id, err := s.Session(token)
	if err != nil {
		return "", err
	}
	if !s.allow() || !s.reserveAttempt(id.Name) {
		return "", ErrThrottled
	}
	s.withHashing(func() {
		if _, err = s.cfg.Store.Verify(id.Name, oldPassword); err == nil {
			s.clearFailures(id.Name)
			err = s.cfg.Store.SetPassword(id.Name, newPassword)
		}
	})
	if err != nil {
		return "", err
	}
	a, err := s.cfg.Store.Get(id.AccountID)
	if err != nil {
		return "", err
	}
	fresh, _, err := s.open(a)
	return fresh, err
}
