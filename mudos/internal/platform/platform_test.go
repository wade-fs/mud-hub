package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const pw = "correct-horse-1"

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "platform", "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.cost = bcrypt.MinCost
	return s
}

func newService(t *testing.T, mutate func(*Config)) (*Service, *time.Time) {
	t.Helper()
	cfg := Config{Store: newStore(t), OpenRegistration: true, Admins: []string{"boss"}}
	if mutate != nil {
		mutate(&cfg)
	}
	s := NewService(cfg)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func TestStorePersistsAndProtectsAccounts(t *testing.T) {
	s := newStore(t)
	a, err := s.Create("alice", pw)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.path)
	if strings.Contains(string(raw), pw) {
		t.Fatal("plaintext password stored")
	}
	if info, _ := os.Stat(s.path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	reopened, err := OpenStore(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Verify("alice", pw); err != nil || got.ID != a.ID {
		t.Fatalf("after reopen: %v", err)
	}
	for _, c := range []struct {
		name, password string
		want           error
	}{
		{"alice", pw, ErrNameTaken},
		{"Al", pw, ErrInvalidName},
		{"../etc", pw, ErrInvalidName},
		{"bob", "short", ErrInvalidPassword},
		{"bob", strings.Repeat("a", 73), ErrInvalidPassword},
	} {
		if _, err := s.Create(c.name, c.password); !errors.Is(err, c.want) {
			t.Errorf("Create(%q): %v want %v", c.name, err, c.want)
		}
	}
	for _, name := range []string{"alice", "nobody"} {
		if _, err := s.Verify(name, "wrong-password"); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 損毀的帳號檔不得被空資料覆寫
	if err := os.WriteFile(s.path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("carol", pw); err == nil {
		t.Fatal("created on a corrupt store")
	}
	if raw, _ := os.ReadFile(s.path); string(raw) != "{broken" {
		t.Fatal("corrupt store was overwritten")
	}
}

// 兩個 Store 模擬伺服器與管理工具同時寫入
func TestStoreConcurrentWritersLoseNothing(t *testing.T) {
	a := newStore(t)
	b, err := OpenStore(a.path)
	if err != nil {
		t.Fatal(err)
	}
	b.cost = bcrypt.MinCost
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := a
			if i%2 == 0 {
				s = b
			}
			if _, err := s.Create(fmt.Sprintf("user%02d", i), pw); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if list, _ := a.List(); len(list) != 30 {
		t.Fatalf("accounts = %d", len(list))
	}
}

func TestStaleLockIsRecovered(t *testing.T) {
	s := newStore(t)
	lock := s.path + ".lock"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("alice", pw); err != nil {
		t.Fatal(err)
	}
}

func TestBindCharacter(t *testing.T) {
	s := newStore(t)
	a, _ := s.Create("alice", pw)
	b, _ := s.Create("bob", pw)
	check := func(acct, world, char string, ok bool) {
		t.Helper()
		if err := s.BindCharacter(acct, world, char); (err == nil) != ok {
			t.Fatalf("bind(%s,%s): %v", world, char, err)
		}
	}
	check(a.ID, "w1", "Hero", true)
	check(a.ID, "w1", "Hero", true)   // 冪等
	check(a.ID, "w1", "Other", false) // 一個世界一個角色
	check(b.ID, "w1", "Hero", false)  // 角色只屬於一個帳號
	check(b.ID, "w1", "hERO", false)  // 不分大小寫
	check(b.ID, "w2", "Hero", true)   // 不同世界互不影響
	check(b.ID, "w3", "../x", false)
	check("no-such-account", "w4", "x", false)
	if c, _ := s.Character(a.ID, "w1"); c != "Hero" {
		t.Fatal(c)
	}
}

func TestSessions(t *testing.T) {
	s, now := newService(t, nil)
	token, id, err := s.Register("alice", pw)
	if err != nil || id.Admin {
		t.Fatalf("%+v %v", id, err)
	}
	if got, err := s.Session(token); err != nil || got != id {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.Session("forged"); err == nil {
		t.Fatal("forged token accepted")
	}
	second, _, err := s.Login("alice", pw)
	if err != nil {
		t.Fatal(err)
	}
	s.Logout(token)
	if _, err := s.Session(token); err == nil {
		t.Fatal("logged out token still valid")
	}
	// 改密碼撤銷所有工作階段
	fresh, err := s.ChangePassword(second, pw, "another-password-2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(second); err == nil {
		t.Fatal("old session survived password change")
	}
	if _, err := s.Session(fresh); err != nil {
		t.Fatal(err)
	}
	// 管理工具（另一個程序）停用帳號後立即失效
	tool, _ := OpenStore(s.cfg.Store.path)
	if err := tool.SetDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(fresh); err == nil {
		t.Fatal("disabled account still has a session")
	}
	if _, _, err := s.Login("alice", "another-password-2"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("disabled login: %v", err)
	}
	_ = tool.SetDisabled("alice", false)
	if _, err := s.Session(fresh); err == nil {
		t.Fatal("re-enabling must not revive old sessions")
	}
	again, _, _ := s.Login("alice", "another-password-2")
	*now = now.Add(SessionTTL)
	if _, err := s.Session(again); err == nil {
		t.Fatal("expired session accepted")
	}
}

func TestRegistrationRules(t *testing.T) {
	s, _ := newService(t, nil)
	if _, _, err := s.Register("boss", pw); !errors.Is(err, ErrReservedName) {
		t.Fatalf("admin name registered: %v", err)
	}
	if _, err := s.cfg.Store.Create("boss", pw); err != nil { // 管理工具
		t.Fatal(err)
	}
	if _, id, err := s.Login("boss", pw); err != nil || !id.Admin {
		t.Fatalf("%+v %v", id, err)
	}
	closed, _ := newService(t, func(c *Config) { c.OpenRegistration = false })
	if _, _, err := closed.Register("alice", pw); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("%v", err)
	}
}

func TestLoginThrottling(t *testing.T) {
	s, now := newService(t, nil)
	if _, _, err := s.Register("alice", pw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register("bob", pw); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFailures; i++ {
		if _, _, err := s.Login("alice", "wrong-password"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, _, err := s.Login("alice", pw); !errors.Is(err, ErrThrottled) {
		t.Fatalf("not locked: %v", err)
	}
	if _, _, err := s.Login("bob", pw); err != nil {
		t.Fatalf("other account affected: %v", err)
	}
	*now = now.Add(failureWindow)
	if _, _, err := s.Login("alice", pw); err != nil {
		t.Fatalf("after window: %v", err)
	}
	// 全域限制：換帳號名稱嘗試也會被擋
	var throttled bool
	for i := 0; i < 40; i++ {
		if _, _, err := s.Login(fmt.Sprintf("guess%02d", i), "wrong-password"); errors.Is(err, ErrThrottled) {
			throttled = true
			break
		}
	}
	if !throttled {
		t.Fatal("no global limit")
	}
}
