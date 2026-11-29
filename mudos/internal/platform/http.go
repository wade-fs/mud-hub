package platform

import (
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"strings"
)

// HTTPOptions 設定認證 API
type HTTPOptions struct {
	CookieName string
	// CheckOrigin 拒絕跨站請求
	CheckOrigin func(*http.Request) bool
	// SessionsChanged 在工作階段被撤銷後呼叫，可為 nil
	SessionsChanged func()
}

const maxBody = 4096

type credentials struct {
	Name        string `json:"name"`
	Password    string `json:"password"`
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// RegisterHTTP 掛上 /api/auth/ 路由
func (s *Service) RegisterHTTP(mux *http.ServeMux, opt HTTPOptions) {
	reply := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	fail := func(w http.ResponseWriter, err error) {
		status, message := http.StatusInternalServerError, "伺服器錯誤"
		for target, code := range map[error]int{
			ErrInvalidName: http.StatusBadRequest, ErrInvalidPassword: http.StatusBadRequest,
			ErrNameTaken: http.StatusConflict, ErrBadCredentials: http.StatusUnauthorized,
			ErrNoSession: http.StatusUnauthorized, ErrThrottled: http.StatusTooManyRequests,
			ErrRegistrationClosed: http.StatusForbidden, ErrReservedName: http.StatusForbidden,
			ErrTooManyAccount: http.StatusServiceUnavailable,
		} {
			if errors.Is(err, target) {
				status, message = code, target.Error()
			}
		}
		if status == http.StatusInternalServerError {
			log.Printf("⚠️ platform: %v", err)
		}
		reply(w, status, map[string]any{"error": message})
	}
	setCookie := func(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
		secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
		http.SetCookie(w, &http.Cookie{
			Name: opt.CookieName, Value: value, Path: "/", MaxAge: maxAge,
			HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode,
		})
	}
	token := func(r *http.Request) string {
		if c, err := r.Cookie(opt.CookieName); err == nil {
			return c.Value
		}
		return ""
	}
	identity := func(id Identity) map[string]any {
		return map[string]any{"name": id.Name, "admin": id.Admin}
	}
	changed := func() {
		if opt.SessionsChanged != nil {
			opt.SessionsChanged()
		}
	}

	// post 套用寫入請求的共同檢查。要求 JSON 內容類型，使跨站表單無法送出。
	post := func(path string, handle func(w http.ResponseWriter, r *http.Request, in credentials)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				reply(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
				return
			}
			if !opt.CheckOrigin(r) {
				reply(w, http.StatusForbidden, map[string]any{"error": "origin not allowed"})
				return
			}
			if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
				reply(w, http.StatusUnsupportedMediaType, map[string]any{"error": "content type must be application/json"})
				return
			}
			var in credentials
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil {
				reply(w, http.StatusBadRequest, map[string]any{"error": "invalid request"})
				return
			}
			handle(w, r, in)
		})
	}

	signIn := func(open func(name, password string) (string, Identity, error)) func(http.ResponseWriter, *http.Request, credentials) {
		return func(w http.ResponseWriter, r *http.Request, in credentials) {
			t, id, err := open(in.Name, in.Password)
			if err != nil {
				fail(w, err)
				return
			}
			s.Logout(token(r)) // 取代此瀏覽器原有的工作階段
			setCookie(w, r, t, int(SessionTTL.Seconds()))
			changed()
			reply(w, http.StatusOK, identity(id))
		}
	}
	post("/api/auth/register", signIn(s.Register))
	post("/api/auth/login", signIn(s.Login))

	post("/api/auth/logout", func(w http.ResponseWriter, r *http.Request, _ credentials) {
		s.Logout(token(r))
		setCookie(w, r, "", -1)
		changed()
		reply(w, http.StatusOK, map[string]any{})
	})
	post("/api/auth/password", func(w http.ResponseWriter, r *http.Request, in credentials) {
		fresh, err := s.ChangePassword(token(r), in.OldPassword, in.NewPassword)
		if err != nil {
			fail(w, err)
			return
		}
		setCookie(w, r, fresh, int(SessionTTL.Seconds()))
		changed()
		reply(w, http.StatusOK, map[string]any{})
	})

	mux.HandleFunc("/api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		id, err := s.Session(token(r))
		if err != nil {
			reply(w, http.StatusUnauthorized, map[string]any{"error": ErrNoSession.Error(), "registration": s.cfg.OpenRegistration})
			return
		}
		reply(w, http.StatusOK, identity(id))
	})
}
