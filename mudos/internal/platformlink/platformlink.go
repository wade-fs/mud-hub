// Package platformlink 將平台帳號接到伺服器。cmd/mud 與 cmd/fsmud 共用。
package platformlink

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"mudos/driver"
	"mudos/internal/federation"
	"mudos/internal/gateway"
	"mudos/internal/platform"
	"mudos/internal/signaling"
)

// Options 是命令列選項
type Options struct {
	Enabled        bool
	Accounts       string
	Registration   bool
	Admins         string
	AllowedOrigins string
}

func RegisterFlags(fs *flag.FlagSet) *Options {
	o := &Options{}
	fs.BoolVar(&o.Enabled, "platform-auth", true, "require a platform account to play; -platform-auth=false keeps each world's own login only")
	fs.StringVar(&o.Accounts, "platform-accounts", "", "platform account file (default: platform/accounts.json beside the world data)")
	fs.BoolVar(&o.Registration, "platform-registration", true, "allow anyone to register a platform account")
	fs.StringVar(&o.Admins, "admins", "", "comma separated admin account names; create them with platformctl")
	fs.StringVar(&o.AllowedOrigins, "allowed-origins", "", "extra browser origins allowed besides the request host, comma separated")
	return o
}

type Config struct {
	Options
	DefaultAccountsPath string
	Hub                 *signaling.Hub
	Worlds              []gateway.WorldRuntime
}

type Service struct {
	accountsPath string
	platform     *platform.Service
	origin       func(*http.Request) bool
	trigger      chan struct{}
	cancel       context.CancelFunc
}

// 工作階段失效（過期、管理工具停用）的檢查間隔；登出等操作會立即觸發
const sweepInterval = 10 * time.Second

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// WireWorld 讓世界能使用平台角色綁定。須在玩家能進入該世界之前呼叫；未啟用平台認證時不做事。
func (s *Service) WireWorld(rt gateway.WorldRuntime) {
	if s.platform == nil {
		return
	}
	manifest := rt.Manifest()
	if enabled, _ := manifest.Features["platform_auth"].(bool); !enabled {
		log.Printf("ℹ️ 世界 %s 未宣告 features.platform_auth：平台登入後仍使用該世界自己的登入", manifest.WorldID)
		return
	}
	store := s.platform.Store()
	drv, worldID := rt.Driver(), manifest.WorldID
	bound := drv.ExecSoon(startupLockWait, func() {
		drv.Platform = &driver.PlatformCharacters{
			Character: func(account string) (string, error) { return store.Character(account, worldID) },
			Bind:      func(account, character string) error { return store.BindCharacter(account, worldID, character) },
		}
	})
	if !bound {
		log.Printf("⚠️ 世界 %s 忙碌中，平台角色功能待它空出後啟用；伺服器照常啟動", worldID)
	}
}

// Authenticate 由請求的工作階段取得平台帳號；未啟用平台認證時一律失敗
func (s *Service) Authenticate(r *http.Request) (platform.Identity, bool) {
	if s.platform == nil {
		return platform.Identity{}, false
	}
	cookie, err := r.Cookie(signaling.SessionCookie)
	if err != nil {
		return platform.Identity{}, false
	}
	id, err := s.platform.Session(cookie.Value)
	return id, err == nil
}

// CheckOrigin 是寫入類請求的來源檢查
func (s *Service) CheckOrigin(r *http.Request) bool { return s.origin(r) }

// AccountsPath 是帳號檔位置；未啟用平台認證時為空字串
func (s *Service) AccountsPath() string { return s.accountsPath }

// startupLockWait 是啟動時等待單一世界執行鎖的上限
const startupLockWait = 5 * time.Second

// Start 套用來源檢查；啟用平台認證時另外開啟帳號服務。須在接受連線之前呼叫。
func Start(cfg Config) (*Service, error) {
	s := &Service{origin: signaling.OriginPolicy(splitList(cfg.AllowedOrigins)), trigger: make(chan struct{}, 1)}
	cfg.Hub.SetOriginPolicy(s.origin)
	if !cfg.Enabled {
		if cfg.Admins != "" {
			return nil, errors.New("-admins requires -platform-auth")
		}
		return s, nil
	}

	path := cfg.Accounts
	if path == "" {
		path = cfg.DefaultAccountsPath
	}
	if path == "" {
		return nil, errors.New("-platform-accounts is required: there is no data directory to derive it from")
	}
	// 某個世界的管理者不得掌控平台帳號
	var roots []string
	for _, rt := range cfg.Worlds {
		c := rt.Driver().Config
		roots = append(roots, c.MudLibPath, c.CommonPath, c.DataPath, c.LogPath)
	}
	if err := federation.CheckKeyLocation(path, roots); err != nil {
		return nil, fmt.Errorf("platform account file: %w", err)
	}
	s.accountsPath = path
	store, err := platform.OpenStore(path)
	if err != nil {
		return nil, err
	}
	admins := splitList(cfg.Admins)
	s.platform = platform.NewService(platform.Config{Store: store, Admins: admins, OpenRegistration: cfg.Registration})

	existing, err := store.List()
	if err != nil {
		return nil, err
	}
	for _, name := range admins {
		found := false
		for _, a := range existing {
			found = found || a.Name == name
		}
		if !found {
			log.Printf("⚠️ 管理者帳號 %q 尚未建立: platformctl -accounts %s create %s", name, path, name)
		}
	}

	for _, rt := range cfg.Worlds {
		s.WireWorld(rt)
	}

	cfg.Hub.RequireAuth(func(token string) (signaling.Account, bool) {
		id, err := s.platform.Session(token)
		return signaling.Account{ID: id.AccountID, Name: id.Name, Admin: id.Admin}, err == nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go cfg.Hub.SweepSessions(ctx, sweepInterval, s.trigger)
	log.Printf("🔐 平台認證已啟用（帳號檔 %s，開放註冊=%v）。若網頁沒有平台登入畫面（舊版 mudlib 自帶的網頁），請加 -platform-auth=false", path, cfg.Registration)
	return s, nil
}

// Register 掛上認證 API；未啟用時不掛，網頁據此判斷是否需要登入
func (s *Service) Register(mux *http.ServeMux) {
	if s.platform == nil {
		return
	}
	s.platform.RegisterHTTP(mux, platform.HTTPOptions{
		CookieName:  signaling.SessionCookie,
		CheckOrigin: s.origin,
		SessionsChanged: func() {
			select {
			case s.trigger <- struct{}{}:
			default:
			}
		},
	})
}

func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
}
