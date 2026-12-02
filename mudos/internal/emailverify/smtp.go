package emailverify

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"os"
	"strings"
	"time"
)

// Config 是寄信設定，變數名稱與 store 專案相同
type Config struct {
	Host      string // SMTP_HOST
	Port      string // SMTP_PORT，預設 587
	User      string // SMTP_USER
	Pass      string // SMTP_PASS
	Secure    bool   // SMTP_SECURE=true 表示一開始就用 TLS（通常是 465）；否則用 STARTTLS
	FromName  string // MAIL_FROM_NAME
	FromEmail string // MAIL_FROM，預設同 SMTP_USER
	Admin     string // SUPER_ADMIN_EMAIL
}

// ConfigFromEnv 從環境變數讀取設定
func ConfigFromEnv() Config {
	get := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	c := Config{
		Host: get("SMTP_HOST"), Port: get("SMTP_PORT"), User: get("SMTP_USER"),
		Pass: os.Getenv("SMTP_PASS"), FromName: get("MAIL_FROM_NAME"), FromEmail: get("MAIL_FROM"),
		Admin: get("SUPER_ADMIN_EMAIL"),
	}
	c.Secure = strings.EqualFold(get("SMTP_SECURE"), "true")
	if c.Port == "" {
		c.Port = "587"
	}
	if c.FromEmail == "" {
		c.FromEmail = c.User
	}
	if c.FromName == "" {
		c.FromName = "MudHub"
	}
	return c
}

// Ready 表示寄信所需的設定齊全
func (c Config) Ready() bool { return c.Host != "" && c.User != "" && c.Pass != "" }

// NewFromConfig 依設定建立服務。設定不齊全時，dev 為 true 就改印在記錄，否則無法寄信。
func NewFromConfig(c Config, dev bool) *Service {
	switch {
	case c.Ready():
		return New(&SMTPTransport{Config: c}, c.Admin)
	case dev:
		return New(ConsoleTransport{}, c.Admin)
	default:
		return New(nil, c.Admin)
	}
}

// SMTPTransport 經由 SMTP 寄信
type SMTPTransport struct {
	Config
	// Timeout 是整個寄送的時間上限；0 使用預設值
	Timeout time.Duration
}

// Send 實作 Transport
func (t *SMTPTransport) Send(to, subject, body string) error {
	for _, v := range []string{to, t.FromEmail, t.FromName} {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("header injection")
		}
	}
	timeout := t.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	addr := net.JoinHostPort(t.Host, t.Port)
	dialer := &net.Dialer{Timeout: timeout}
	tlsCfg := &tls.Config{ServerName: t.Host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	var err error
	if t.Secure {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	c, err := smtp.NewClient(conn, t.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if !t.Secure {
		// 沒有 STARTTLS 就不送出密碼
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("server does not offer STARTTLS")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return err
		}
	}
	if err := c.Auth(smtp.PlainAuth("", t.User, t.Pass, t.Host)); err != nil {
		return err
	}
	if err := c.Mail(t.FromEmail); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(t.message(to, subject, body)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func (t *SMTPTransport) message(to, subject, body string) []byte {
	var b strings.Builder
	from := t.FromEmail
	if t.FromName != "" {
		from = mime.QEncoding.Encode("utf-8", t.FromName) + " <" + t.FromEmail + ">"
	}
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n", from, to,
		mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z))
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return []byte(b.String())
}

// LoadEnvFile 讀取 KEY=VALUE 格式的檔案，只設定尚未存在的環境變數。檔案不存在時不是錯誤。
// 只認第一個等號；值可用單雙引號包住；# 開頭的行與空行略過。
func LoadEnvFile(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}
