package publish

// 發佈與管理的 HTTP 介面。抓取最多要兩分鐘，因此發佈在背景執行，客戶端輪詢結果；
// 連線中斷不會讓切換版本停在一半。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"mudos/internal/repository"
)

// Mode 決定誰可以發佈世界
type Mode string

const (
	ModeOff    Mode = "off"
	ModeAdmins Mode = "admins"
	ModeAll    Mode = "all"
)

// ParseMode 解析 -world-uploads 的值
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case ModeOff, ModeAdmins, ModeAll:
		return m, nil
	}
	return "", fmt.Errorf("-world-uploads 必須是 off、admins 或 all，不是 %q", s)
}

// CheckSettings 確認開放上傳時的相關設定齊全
func CheckSettings(mode Mode, publicHost, uploadedDir string, platformAuth bool) error {
	if mode == ModeOff {
		return nil
	}
	switch {
	case !platformAuth:
		return errors.New("-world-uploads 需要啟用 -platform-auth")
	case uploadedDir == "":
		return errors.New("-world-uploads 需要 -uploaded-worlds")
	case publicHost == "" || strings.ContainsAny(publicHost, "/@ ?#"):
		return errors.New("-world-uploads 需要 -public-host（只填主機名稱，例如 mud.example.com）")
	}
	return nil
}

// Job 是某個帳號最近一次發佈
type Job struct {
	State   string `json:"state"` // running、done、failed
	WorldID string `json:"world_id,omitempty"`
	Message string `json:"message,omitempty"`
}

// API 提供發佈（/api/worlds/mine、publish）與管理（uploaded、takedown、restore）的路由
type API struct {
	Manager *Manager
	Mode    Mode
	// PublisherName 是某帳號的 manifest publisher 應有的值
	PublisherName func(account string) string
	// Authenticate 由工作階段取得發佈者
	Authenticate func(*http.Request) (Account, bool)
	CheckOrigin  func(*http.Request) bool
	// Cooldown 是同一帳號兩次發佈的最短間隔
	Cooldown time.Duration

	mu      sync.Mutex
	running bool
	jobs    map[string]*Job
	last    map[string]time.Time
	done    sync.WaitGroup
}

const (
	maxRequestBody = 4 << 10
	jobTimeout     = 5 * time.Minute
)

// Register 掛上路由。管理路由一律掛上：關閉上傳後，已上傳的世界仍會載入，管理者要能下架。
// 上傳關閉時不掛發佈路由，網頁據此隱藏功能。
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/worlds/uploaded", a.uploaded)
	mux.HandleFunc("/api/worlds/takedown", a.takedown)
	mux.HandleFunc("/api/worlds/restore", a.restore)
	if a.Mode == ModeOff {
		return
	}
	a.jobs, a.last = map[string]*Job{}, map[string]time.Time{}
	mux.HandleFunc("/api/worlds/mine", a.mine)
	mux.HandleFunc("/api/worlds/publish", a.publish)
}

// Wait 等待背景中的發佈結束
func (a *API) Wait() { a.done.Wait() }

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]any{"error": message})
}

func (a *API) allowed(account Account) bool { return a.Mode == ModeAll || account.Admin }

func (a *API) mine(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	account, ok := a.Authenticate(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "請先登入")
		return
	}
	worlds, err := a.Manager.Owned(account.ID)
	if err != nil {
		log.Printf("⚠️ publish: %v", err)
		fail(w, http.StatusInternalServerError, "伺服器錯誤")
		return
	}
	usage, err := a.Manager.Usage(account)
	if err != nil {
		log.Printf("⚠️ publish: %v", err)
		fail(w, http.StatusInternalServerError, "伺服器錯誤")
		return
	}
	// 擁有者 ID 是內部識別；是哪位管理者下架的只給管理者看
	for i := range worlds {
		worlds[i].OwnerID, worlds[i].TakedownBy = "", ""
	}
	a.mu.Lock()
	var job *Job
	if j := a.jobs[account.ID]; j != nil {
		snapshot := *j
		job = &snapshot
	}
	a.mu.Unlock()
	reply(w, http.StatusOK, map[string]any{
		"publisher":   a.PublisherName(account.Name),
		"can_publish": a.allowed(account),
		"job":         job,
		"worlds":      worlds,
		"limits":      usage,
	})
}

// writeRequest 是所有寫入請求共同的檢查，並解析 JSON 內容。不通過時已回覆。
func (a *API) writeRequest(w http.ResponseWriter, r *http.Request, body any, authorize func(Account) string) (Account, bool) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return Account{}, false
	}
	if !a.CheckOrigin(r) {
		fail(w, http.StatusForbidden, "origin not allowed")
		return Account{}, false
	}
	// 要求 JSON 內容類型，使跨站表單無法送出
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return Account{}, false
	}
	account, ok := a.Authenticate(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "請先登入")
		return Account{}, false
	}
	if refusal := authorize(account); refusal != "" {
		fail(w, http.StatusForbidden, refusal)
		return Account{}, false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(body); err != nil {
		fail(w, http.StatusBadRequest, "invalid request")
		return Account{}, false
	}
	return account, true
}

func adminOnly(account Account) string {
	if account.Admin {
		return ""
	}
	return "需要管理者權限"
}

func (a *API) uploaded(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	account, ok := a.Authenticate(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "請先登入")
		return
	}
	if refusal := adminOnly(account); refusal != "" {
		fail(w, http.StatusForbidden, refusal)
		return
	}
	worlds, err := a.Manager.All()
	var usage Usage
	if err == nil {
		usage, err = a.Manager.Usage(account)
	}
	if err != nil {
		log.Printf("⚠️ publish: %v", err)
		fail(w, http.StatusInternalServerError, "伺服器錯誤")
		return
	}
	for i := range worlds {
		worlds[i].OwnerID = ""
	}
	reply(w, http.StatusOK, map[string]any{"worlds": worlds, "limits": usage})
}

type manageRequest struct {
	WorldID string `json:"world_id"`
	Reason  string `json:"reason"`
}

func (a *API) takedown(w http.ResponseWriter, r *http.Request) {
	a.manage(w, r, func(account Account, req manageRequest) (string, error) {
		return a.Manager.TakeDown(account, req.WorldID, req.Reason)
	})
}

func (a *API) restore(w http.ResponseWriter, r *http.Request) {
	a.manage(w, r, func(account Account, req manageRequest) (string, error) {
		return a.Manager.Restore(account, req.WorldID)
	})
}

// manage 同步執行管理操作：要卸載或啟動世界，最久約數十秒。連線中斷不影響操作完成。
func (a *API) manage(w http.ResponseWriter, r *http.Request, action func(Account, manageRequest) (string, error)) {
	var req manageRequest
	account, ok := a.writeRequest(w, r, &req, adminOnly)
	if !ok {
		return
	}
	if req.WorldID == "" {
		fail(w, http.StatusBadRequest, "需要 world_id")
		return
	}
	message, err := action(account, req)
	switch {
	case errors.Is(err, ErrRejected):
		fail(w, http.StatusBadRequest, err.Error())
	case err != nil:
		log.Printf("⚠️ publish: 管理者 %s: %v", account.Name, err)
		fail(w, http.StatusInternalServerError, "操作失敗，詳細原因記錄在伺服器")
	default:
		reply(w, http.StatusOK, map[string]any{"message": message})
	}
}

func (a *API) publish(w http.ResponseWriter, r *http.Request) {
	var req Request
	account, ok := a.writeRequest(w, r, &req, func(account Account) string {
		if a.allowed(account) {
			return ""
		}
		return "目前只開放管理者發佈世界"
	})
	if !ok {
		return
	}
	if req.Ref == "" || (req.URL == "" && req.WorldID == "") {
		fail(w, http.StatusBadRequest, "需要分支或標籤，以及儲存庫位址或要更新的世界")
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		fail(w, http.StatusConflict, repository.ErrBusy.Error())
		return
	}
	if wait := a.Cooldown - time.Since(a.last[account.ID]); wait > 0 {
		fail(w, http.StatusTooManyRequests, fmt.Sprintf("請 %d 秒後再試", int(wait.Seconds())+1))
		return
	}
	job := &Job{State: "running", WorldID: req.WorldID}
	a.running, a.jobs[account.ID] = true, job
	a.done.Add(1)
	go a.run(account, req, job)
	reply(w, http.StatusAccepted, map[string]any{"job": *job})
}

func (a *API) run(account Account, req Request, job *Job) {
	defer a.done.Done()
	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	defer cancel()
	var result Result
	var err error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("panic: %v", rec)
			}
		}()
		result, err = a.Manager.Publish(ctx, account, req)
	}()

	a.mu.Lock()
	defer a.mu.Unlock()
	a.running, a.last[account.ID] = false, time.Now()
	switch {
	case err != nil:
		job.State, job.Message = "failed", userMessage(account, err)
	case result.Unchanged:
		job.State, job.WorldID, job.Message = "done", result.WorldID, "已經是這個版本"
	default:
		job.State, job.WorldID, job.Message = "done", result.WorldID, fmt.Sprintf("已發佈版本 %.8s", result.Commit)
	}
}

// userMessage 只把寫給發佈者看的錯誤原樣回傳；其他內容可能含伺服器細節
func userMessage(account Account, err error) string {
	if errors.Is(err, ErrRejected) || errors.Is(err, repository.ErrRules) || errors.Is(err, repository.ErrBusy) {
		return err.Error()
	}
	log.Printf("⚠️ publish: 帳號 %s: %v", account.Name, err)
	return "發佈失敗。請確認儲存庫是公開的、位址與分支或標籤正確；詳細原因記錄在伺服器"
}
