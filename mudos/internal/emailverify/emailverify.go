// Package emailverify 寄送 email 認證碼，並記錄「email → 角色」的對應。
//
// 腳本只能提供收件地址：主旨與內文固定在這裡，世界無法利用它寄任意內容。
// 認證碼只存在記憶體，短時間內有效、可嘗試次數有限、重寄有冷卻。
// 對應表存在各世界的資料目錄，只保存正規化後的雜湊，不保存地址本身。
package emailverify

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/mail"
	"strings"
	"sync"
	"time"
)

// Send 的回傳值
const (
	OK          = "ok"
	Invalid     = "invalid"     // 地址格式不正確
	Cooldown    = "cooldown"    // 太快重寄
	Limit       = "limit"       // 此地址或整台伺服器的寄送次數已達上限
	Unavailable = "unavailable" // 沒有設定寄信方式
)

const (
	codeTTL        = 15 * time.Minute
	resendCooldown = 60 * time.Second
	maxAttempts    = 5
	perEmailHourly = 5
	globalHourly   = 200
)

// Transport 把一封信送出去
type Transport interface {
	Send(to, subject, body string) error
}

// Service 產生並驗證認證碼。可由多個世界同時使用。
type Service struct {
	// AdminEmail 是唯一能取得管理者身分的地址（正規化後比對）；空字串表示沒有
	AdminEmail string

	transport Transport
	now       func() time.Time
	// async 在背景執行寄信，讓緩慢的 SMTP 不會卡住世界執行鎖；測試可改成同步
	async func(func())
	// fixedCode 只由 FixedCodeService 設定（測試）
	fixedCode string

	mu      sync.Mutex
	pending map[string]*pendingCode
	sent    map[string][]time.Time
	all     []time.Time
}

type pendingCode struct {
	code     string
	expires  time.Time
	attempts int
}

// New 建立服務。transport 為 nil 時所有寄送都回報 Unavailable。
func New(transport Transport, adminEmail string) *Service {
	return &Service{
		AdminEmail: adminEmail,
		transport:  transport,
		now:        time.Now,
		async:      func(f func()) { go f() },
		pending:    map[string]*pendingCode{},
		sent:       map[string][]time.Time{},
	}
}

// Available 表示可以寄信
func (s *Service) Available() bool { return s != nil && s.transport != nil }

// Canonical 回傳用來比對「是否同一個信箱」的鍵：小寫、去掉 +標籤；
// gmail 另外忽略位址中的點。格式不正確時 ok 為 false。
func Canonical(email string) (key string, ok bool) {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 254 || strings.ContainsAny(email, " \t\r\n\x00<>,;\"") {
		return "", false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return "", false
	}
	at := strings.LastIndexByte(email, '@')
	local, domain := strings.ToLower(email[:at]), strings.ToLower(email[at+1:])
	if !strings.Contains(domain, ".") || local == "" {
		return "", false
	}
	if i := strings.IndexByte(local, '+'); i >= 0 {
		local = local[:i]
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		domain = "gmail.com"
		local = strings.ReplaceAll(local, ".", "")
	}
	if local == "" {
		return "", false
	}
	return local + "@" + domain, true
}

// Mask 把地址遮成 a***@domain，供記錄使用
func Mask(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 1 {
		return "***"
	}
	return email[:1] + "***" + email[at:]
}

// IsAdmin 回報地址是否就是設定的管理者信箱
func (s *Service) IsAdmin(email string) bool {
	if s == nil || s.AdminEmail == "" {
		return false
	}
	want, ok1 := Canonical(s.AdminEmail)
	got, ok2 := Canonical(email)
	return ok1 && ok2 && want == got
}

// Send 產生認證碼並寄到 email
func (s *Service) Send(email string) string {
	if !s.Available() {
		return Unavailable
	}
	key, ok := Canonical(email)
	if !ok {
		return Invalid
	}
	now := s.now()

	s.mu.Lock()
	hourAgo := now.Add(-time.Hour)
	s.sent[key] = recent(s.sent[key], hourAgo)
	s.all = recent(s.all, hourAgo)
	if n := len(s.sent[key]); n > 0 && now.Sub(s.sent[key][n-1]) < resendCooldown {
		s.mu.Unlock()
		return Cooldown
	}
	if len(s.sent[key]) >= perEmailHourly || len(s.all) >= globalHourly {
		s.mu.Unlock()
		return Limit
	}
	code, err := newCode()
	if s.fixedCode != "" {
		code, err = s.fixedCode, nil
	}
	if err != nil {
		s.mu.Unlock()
		log.Printf("⚠️ 產生認證碼失敗: %v", err)
		return Unavailable
	}
	s.pending[key] = &pendingCode{code: code, expires: now.Add(codeTTL)}
	s.sent[key] = append(s.sent[key], now)
	s.all = append(s.all, now)
	s.mu.Unlock()

	subject := "MudHub 認證碼 / verification code"
	body := fmt.Sprintf("您的 MudHub 認證碼是：%s\n\n請回到遊戲貼上這組數字。%d 分鐘內有效。若這不是您本人的操作，請忽略這封信。\n\n"+
		"Your MudHub verification code is: %s\nIt is valid for %d minutes. If you did not ask for it, ignore this message.\n",
		code, int(codeTTL.Minutes()), code, int(codeTTL.Minutes()))
	s.async(func() {
		if err := s.transport.Send(email, subject, body); err != nil {
			log.Printf("⚠️ 寄送認證信給 %s 失敗: %v", Mask(email), err)
			// 讓使用者不必等冷卻就能重試
			s.mu.Lock()
			delete(s.pending, key)
			if n := len(s.sent[key]); n > 0 {
				s.sent[key] = s.sent[key][:n-1]
			}
			s.mu.Unlock()
		}
	})
	return OK
}

// Verify 檢查認證碼。成功後該碼立即失效。
func (s *Service) Verify(email, code string) bool {
	if s == nil {
		return false
	}
	key, ok := Canonical(email)
	if !ok {
		return false
	}
	code = strings.TrimSpace(code)

	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[key]
	if p == nil {
		return false
	}
	if s.now().After(p.expires) {
		delete(s.pending, key)
		return false
	}
	p.attempts++
	if subtle.ConstantTimeCompare([]byte(p.code), []byte(code)) == 1 {
		delete(s.pending, key)
		return true
	}
	if p.attempts >= maxAttempts {
		delete(s.pending, key)
	}
	return false
}

func recent(ts []time.Time, since time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(since) {
		i++
	}
	return ts[i:]
}

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// MemoryTransport 把信存在記憶體，供測試取出認證碼
type MemoryTransport struct {
	mu   sync.Mutex
	Sent []Message
	Err  error
}

// Message 是一封寄出的信
type Message struct{ To, Subject, Body string }

// Send 實作 Transport
func (m *MemoryTransport) Send(to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Sent = append(m.Sent, Message{to, subject, body})
	return nil
}

// LastCode 回傳寄給 to 的最後一封信裡的六位數認證碼
func (m *MemoryTransport) LastCode(to string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.Sent) - 1; i >= 0; i-- {
		if m.Sent[i].To == to {
			return extractCode(m.Sent[i].Body)
		}
	}
	return ""
}

func extractCode(body string) string {
	const marker = "認證碼是："
	i := strings.Index(body, marker)
	if i < 0 {
		return ""
	}
	rest := body[i+len(marker):]
	if len(rest) < 6 {
		return ""
	}
	return rest[:6]
}

// ConsoleTransport 把認證碼印在伺服器記錄，只供本機開發（-email-dev）
type ConsoleTransport struct{}

// Send 實作 Transport
func (ConsoleTransport) Send(to, _, body string) error {
	log.Printf("📧 [email-dev] 寄給 %s：%s", to, extractCode(body))
	return nil
}

// FixedCodeService 建立永遠使用固定認證碼的服務。只給測試用：
// 正式程式不得呼叫，伺服器的旗標與環境變數都沒有路徑能到這裡。
func FixedCodeService(code, adminEmail string) (*Service, *MemoryTransport) {
	mem := &MemoryTransport{}
	s := New(mem, adminEmail)
	s.async = func(f func()) { f() }
	s.fixedCode = code
	return s, mem
}

// ErrBadIndex 表示對應表檔案內容損壞
var ErrBadIndex = errors.New("email index is corrupt")

// hashKey 是對應表使用的鍵
func hashKey(canonical string) string {
	sum := sha256.Sum256([]byte("mudhub-email-v1:" + canonical))
	return hex.EncodeToString(sum[:])
}

// TestCode 回傳寄給 to 的最後一個認證碼。只有以 MemoryTransport 建立的服務才有值，
// 讓 LPC 測試能走完整個流程；正式的 SMTP 服務一律回傳空字串。
func (s *Service) TestCode(to string) string {
	if s == nil {
		return ""
	}
	if m, ok := s.transport.(*MemoryTransport); ok {
		return m.LastCode(to)
	}
	return ""
}

// NewTest 建立使用記憶體信箱、隨機認證碼的服務（MUD_TEST_MODE 與測試用）
func NewTest(adminEmail string) *Service {
	s := New(&MemoryTransport{}, adminEmail)
	s.async = func(f func()) { f() }
	return s
}
