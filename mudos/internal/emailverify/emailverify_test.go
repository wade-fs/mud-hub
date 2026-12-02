package emailverify

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCanonical(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"Wade.FS@Gmail.com", "wadefs@gmail.com", true},
		{"w.a.d.e.fs+game@googlemail.com", "wadefs@gmail.com", true},
		{"a.b+x@example.com", "a.b@example.com", true},
		{"", "", false},
		{"no-at-sign", "", false},
		{"a@b", "", false},
		{"Name <a@b.com>", "", false},
		{"a@b.com\r\nBcc: x@y.com", "", false},
		{"+only@example.com", "", false},
		{"a b@example.com", "", false},
	}
	for _, c := range cases {
		got, ok := Canonical(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("Canonical(%q) = %q,%v; want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func newTestService(t *testing.T) (*Service, *MemoryTransport, *time.Time) {
	t.Helper()
	mem := &MemoryTransport{}
	s := New(mem, "wade.fs@gmail.com")
	s.async = func(f func()) { f() }
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }
	return s, mem, &now
}

func TestSendAndVerify(t *testing.T) {
	s, mem, _ := newTestService(t)
	if got := s.Send("player@example.com"); got != OK {
		t.Fatalf("Send = %q", got)
	}
	code := mem.LastCode("player@example.com")
	if len(code) != 6 {
		t.Fatalf("code = %q", code)
	}
	if s.Verify("player@example.com", "000000") && code != "000000" {
		t.Fatal("wrong code accepted")
	}
	// 同一個信箱的不同寫法視為同一個
	if !s.Verify("Player+x@Example.com", " "+code+" ") {
		t.Fatal("right code rejected")
	}
	if s.Verify("player@example.com", code) {
		t.Fatal("a code must work only once")
	}
}

func TestSendRejects(t *testing.T) {
	s, _, now := newTestService(t)
	if got := s.Send("not an email"); got != Invalid {
		t.Errorf("invalid: %q", got)
	}
	if got := New(nil, "").Send("a@example.com"); got != Unavailable {
		t.Errorf("no transport: %q", got)
	}
	if s.Send("a@example.com") != OK {
		t.Fatal("first send")
	}
	if got := s.Send("a@example.com"); got != Cooldown {
		t.Errorf("cooldown: %q", got)
	}
	for i := 0; i < perEmailHourly-1; i++ {
		*now = now.Add(resendCooldown + time.Second)
		if got := s.Send("a@example.com"); got != OK {
			t.Fatalf("send %d: %q", i, got)
		}
	}
	*now = now.Add(resendCooldown + time.Second)
	if got := s.Send("a@example.com"); got != Limit {
		t.Errorf("hourly limit: %q", got)
	}
	*now = now.Add(time.Hour)
	if got := s.Send("a@example.com"); got != OK {
		t.Errorf("after an hour: %q", got)
	}
}

func TestVerifyExpiryAndAttempts(t *testing.T) {
	s, mem, now := newTestService(t)
	s.Send("a@example.com")
	code := mem.LastCode("a@example.com")
	*now = now.Add(codeTTL + time.Second)
	if s.Verify("a@example.com", code) {
		t.Fatal("expired code accepted")
	}

	*now = now.Add(time.Hour)
	s.Send("a@example.com")
	code = mem.LastCode("a@example.com")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxAttempts; i++ {
		if s.Verify("a@example.com", wrong) {
			t.Fatal("wrong code accepted")
		}
	}
	if s.Verify("a@example.com", code) {
		t.Fatal("the code must be burned after too many wrong attempts")
	}
}

func TestSendFailureClearsCooldown(t *testing.T) {
	s, mem, _ := newTestService(t)
	mem.Err = os.ErrDeadlineExceeded
	if s.Send("a@example.com") != OK {
		t.Fatal("send")
	}
	mem.Err = nil
	if got := s.Send("a@example.com"); got != OK {
		t.Fatalf("retry after a failed delivery should not hit the cooldown, got %q", got)
	}
}

func TestIsAdmin(t *testing.T) {
	s, _, _ := newTestService(t)
	for _, e := range []string{"wade.fs@gmail.com", "Wade.FS+x@gmail.com", "wadefs@googlemail.com"} {
		if !s.IsAdmin(e) {
			t.Errorf("%q should be admin", e)
		}
	}
	for _, e := range []string{"", "other@gmail.com", "wade.fs@example.com", "bad"} {
		if s.IsAdmin(e) {
			t.Errorf("%q must not be admin", e)
		}
	}
	if New(nil, "").IsAdmin("wade.fs@gmail.com") {
		t.Error("no admin configured")
	}
}

func TestRegistry(t *testing.T) {
	dir := t.TempDir()
	r := NewRegistry(dir)
	if r.Owner("a@example.com") != "" {
		t.Fatal("empty registry")
	}
	if !r.Bind("A@example.com", "alice") {
		t.Fatal("bind")
	}
	if got := r.Owner("a+x@example.com"); got != "alice" {
		t.Errorf("Owner = %q", got)
	}
	if r.Bind("a@example.com", "bob") {
		t.Error("an email must not belong to two characters")
	}
	if !r.Bind("a@example.com", "alice") {
		t.Error("binding the same character again is fine")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, IndexFile))
	if strings.Contains(string(raw), "example.com") {
		t.Error("the index must not store addresses")
	}
	// 另一個實例讀同一個目錄
	if got := NewRegistry(dir).Owner("a@example.com"); got != "alice" {
		t.Errorf("persisted Owner = %q", got)
	}
	if !r.Release("alice") || r.Owner("a@example.com") != "" {
		t.Error("release")
	}
	if r.Owner("garbage") == "" {
		t.Error("an unreadable address must count as taken")
	}
	if err := os.WriteFile(filepath.Join(dir, IndexFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r.Owner("a@example.com") == "" || r.Bind("a@example.com", "x") {
		t.Error("a corrupt index must fail closed")
	}
}

func TestLoadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	body := "# c\nEV_A=1\nEV_B=\"two words\"\nexport EV_C='x=y'\nEV_KEEP=file\n\nbad line\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EV_KEEP", "env")
	for _, k := range []string{"EV_A", "EV_B", "EV_C"} {
		os.Unsetenv(k)
		defer os.Unsetenv(k)
	}
	if err := LoadEnvFile(path); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("EV_A") != "1" || os.Getenv("EV_B") != "two words" || os.Getenv("EV_C") != "x=y" {
		t.Error("values not loaded")
	}
	if os.Getenv("EV_KEEP") != "env" {
		t.Error("an existing variable must win")
	}
	if err := LoadEnvFile(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("a missing file is not an error: %v", err)
	}
}

// 假的 SMTP 伺服器：驗證 STARTTLS 之前不會送出密碼
func TestSMTPRefusesWithoutSTARTTLS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	sawAuth := make(chan bool, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		c.Write([]byte("220 test ESMTP\r\n"))
		auth := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				c.Write([]byte("250-test\r\n250 AUTH PLAIN\r\n"))
			case strings.HasPrefix(line, "AUTH"):
				auth = true
				c.Write([]byte("235 ok\r\n"))
			case strings.HasPrefix(line, "QUIT"):
				c.Write([]byte("221 bye\r\n"))
			default:
				c.Write([]byte("250 ok\r\n"))
			}
		}
		sawAuth <- auth
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	tr := &SMTPTransport{Config: Config{Host: host, Port: port, User: "u@example.com", Pass: "secret", FromEmail: "u@example.com"}, Timeout: 5 * time.Second}
	if err := tr.Send("to@example.com", "s", "b"); err == nil {
		t.Fatal("must refuse to authenticate over plaintext")
	}
	select {
	case a := <-sawAuth:
		if a {
			t.Fatal("password was sent in clear text")
		}
	case <-time.After(3 * time.Second):
	}
}

func TestMessageEncoding(t *testing.T) {
	tr := &SMTPTransport{Config: Config{FromEmail: "u@example.com", FromName: "小站"}}
	msg := string(tr.message("to@example.com", "認證碼", "您的認證碼是：123456"))
	for _, want := range []string{"Content-Type: text/plain; charset=UTF-8", "Content-Transfer-Encoding: base64", "To: to@example.com", "Subject: =?utf-8?q?"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "123456") {
		t.Error("body should be base64 encoded")
	}
}

func TestExtractCode(t *testing.T) {
	s, mem, _ := newTestService(t)
	s.Send("x@example.com")
	if code := mem.LastCode("x@example.com"); len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Errorf("code %q", code)
	}
	if mem.LastCode("nobody@example.com") != "" {
		t.Error("unknown recipient")
	}
}
