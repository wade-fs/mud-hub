// Package publish 在伺服器執行中併入、更新與下架玩家上傳的世界。
//
// 世界的作者是 GitHub 儲存庫擁有者，能否併入由儲存庫決定；提交請求的平台帳號不代表任何身分。
// 同一時間只處理一個併入或更新。更新時先卸載舊版再啟動新版（兩個 Driver 不可共用資料目錄）；
// 新版啟動失敗就重新載入舊版。規則見 docs/world-publishing.md。
package publish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mudos/internal/gateway"
	"mudos/internal/repository"
	"mudos/internal/signaling"
	"mudos/internal/worldstore"
)

// Fetcher 取得並檢查一個版本；正式環境是 *repository.Uploader
type Fetcher interface {
	Fetch(ctx context.Context, req repository.UploadRequest) (*repository.Candidate, error)
}

// Config 是 Manager 的相依元件
type Config struct {
	// Gateway 是伺服器載入世界所用的設定；UploadedDir 與 DataDir 必填
	Gateway  gateway.Config
	Registry *gateway.Registry
	Hub      *signaling.Hub
	Fetcher  Fetcher
	// Limits 是世界數量上限；零值欄位使用預設值
	Limits Limits
	// AccountsPath 是平台帳號檔，用來確認 world_id 沒有角色綁定
	AccountsPath string
	// Wire 在玩家能進入世界之前接上各項服務
	Wire func(gateway.WorldRuntime)
}

// Limits 是上傳世界的數量上限。停用與下架的世界仍佔磁碟與 ID，因此一併計入。
// 這是世界的數量，不限制玩家人數。
type Limits struct {
	// Total 是全伺服器上限
	Total int
	// PerAuthor 是同一個 GitHub 儲存庫擁有者的上限；由管理者併入時不受此限
	PerAuthor int
}

// 預設值依 1 GiB 的資料磁碟估算：每個世界最多保留兩個 50 MB 的版本，另需存檔與保留空間
const (
	DefaultMaxWorlds          = 5
	DefaultMaxWorldsPerAuthor = 1
)

// Account 是提交請求的人；取自工作階段，不可取自請求內容。
// 它不是世界的作者，也不因併入而擁有世界。
type Account struct {
	ID    string
	Name  string
	Admin bool
}

// Request 是一次併入或更新。併入提供 URL；更新提供 WorldID（也可再次提供相同的 URL）。
type Request struct {
	WorldID string `json:"world_id"`
	URL     string `json:"url"`
}

// Result 是成功發佈的結果
type Result struct {
	WorldID string
	Commit  string
	// Unchanged 表示指定的版本就是目前執行中的版本
	Unchanged bool
}

// Manager 併入與更新上傳世界
type Manager struct {
	cfg   Config
	store *worldstore.Store

	// fetching 讓同一時間只有一個發佈；抓取可能要兩分鐘
	fetching sync.Mutex
	// mu 保護清單與已載入世界的變更：發佈的切換階段（含「確認 ID 與名額」到
	// 「寫入清單」）、下架與恢復。抓取不持有它，下架因此不必等別人下載完。
	// 清單項目是整筆覆寫的，持有 mu 之後必須重新讀取。
	mu sync.Mutex
}

// ErrRejected 表示請求不被接受；訊息可以顯示給請求者
var ErrRejected = errors.New("無法併入或更新")

// unloadTimeout 是更新時等待舊版讓玩家存檔的上限
const unloadTimeout = signaling.ShutdownTimeout

// New 建立 Manager
func New(cfg Config) (*Manager, error) {
	if cfg.Gateway.UploadedDir == "" || cfg.Gateway.DataDir == "" {
		return nil, errors.New("publishing requires an uploaded worlds directory and a data directory")
	}
	if cfg.Registry == nil || cfg.Hub == nil || cfg.Fetcher == nil {
		return nil, errors.New("publishing requires a registry, a hub and a fetcher")
	}
	if cfg.Limits.Total <= 0 {
		cfg.Limits.Total = DefaultMaxWorlds
	}
	if cfg.Limits.PerAuthor <= 0 {
		cfg.Limits.PerAuthor = DefaultMaxWorldsPerAuthor
	}
	return &Manager{cfg: cfg, store: worldstore.New(cfg.Gateway.UploadedDir)}, nil
}

// World 是一個上傳世界的目前狀態
type World struct {
	worldstore.Entry
	Running bool `json:"running"`
}

func rejected(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRejected}, args...)...)
}

// Publish 併入或更新一個世界。ctx 只限制抓取；開始切換版本後一定會做完。
func (m *Manager) Publish(ctx context.Context, account Account, req Request) (Result, error) {
	if !m.fetching.TryLock() {
		return Result{}, repository.ErrBusy
	}
	defer m.fetching.Unlock()

	upload := repository.UploadRequest{URL: req.URL}
	if req.WorldID != "" {
		e, found, err := m.store.Find(req.WorldID)
		if err != nil {
			return Result{}, err
		}
		if !found {
			return Result{}, rejected("找不到上傳世界 %q", req.WorldID)
		}
		if e.TakenDown {
			return Result{}, takenDown(e)
		}
		if req.URL != "" {
			return Result{}, rejected("更新使用登記的儲存庫位址，不能更換")
		}
		upload.Existing = &repository.Registration{WorldID: e.WorldID, Author: e.Author, URL: e.URL}
	}

	candidate, err := m.cfg.Fetcher.Fetch(ctx, upload)
	var noConsent *repository.ConsentError
	if errors.As(err, &noConsent) {
		return Result{}, m.withdraw(noConsent)
	}
	if err != nil {
		return Result{}, err
	}
	defer candidate.Close()
	id := candidate.Manifest.WorldID

	m.mu.Lock()
	defer m.mu.Unlock()

	// 抓取期間管理者可能下架了這個世界，以現在的清單為準
	entries, err := m.store.Entries()
	if err != nil {
		return Result{}, err
	}
	url := candidate.Registration.URL
	var previous, sameRepo *worldstore.Entry
	for i := range entries {
		if entries[i].WorldID == id {
			previous = &entries[i]
		}
		if entries[i].URL == url {
			sameRepo = &entries[i]
		}
	}
	switch {
	case sameRepo != nil && sameRepo.TakenDown: // 改 world_id 也清不掉下架
		return Result{}, takenDown(*sameRepo)
	case req.WorldID != "" && (previous == nil || id != req.WorldID || previous.URL != url):
		return Result{}, rejected("找不到上傳世界 %q", req.WorldID)
	case sameRepo != nil && sameRepo.WorldID != id:
		return Result{}, rejected("這個儲存庫併入的世界是 %q，world_id 不能改成 %q", sameRepo.WorldID, id)
	case previous != nil && previous.URL != url: // 同一個儲存庫才是同一個世界
		return Result{}, rejected("world_id %q 已被使用", id)
	}
	if previous != nil && candidate.Commit == previous.FailedCommit && !account.Admin {
		return Result{}, rejected("版本 %.8s 先前無法啟動。在預設分支推送新的提交後再更新", candidate.Commit)
	}
	if slices.Contains(m.cfg.Gateway.DisabledWorlds, id) {
		return Result{}, rejected("世界 %q 已被伺服器停用", id)
	}
	running, isRunning := m.cfg.Registry.Get(id)
	if previous == nil {
		if err := m.checkNewID(id); err != nil {
			return Result{}, err
		}
		if err := m.checkQuota(account, candidate.Registration.Author, entries); err != nil {
			return Result{}, err
		}
	} else if isRunning && !m.isUploadedRuntime(running) {
		return Result{}, rejected("world_id %q 與內建世界相同", id)
	}

	if previous != nil && previous.Commit == candidate.Commit && !previous.Disabled && isRunning {
		return Result{WorldID: id, Commit: candidate.Commit, Unchanged: true}, nil
	}

	next := worldstore.Entry{
		WorldID: id, Author: candidate.Registration.Author, URL: candidate.Registration.URL,
		Ref: candidate.Ref, Commit: candidate.Commit,
		ImportedBy: account.Name, UpdatedBy: account.Name,
	}
	if previous != nil {
		next.Author, next.URL, next.ImportedBy = previous.Author, previous.URL, previous.ImportedBy
		next.Previous = previous.Commit
		if previous.Commit == next.Commit {
			next.Previous = previous.Previous
		}
	}
	installed, err := m.install(next, candidate.Dir)
	if err != nil {
		return Result{}, err
	}
	if err := m.switchTo(previous, next, isRunning); err != nil {
		if installed {
			_ = os.RemoveAll(filepath.Join(m.store.Root(), id, next.Commit))
		}
		if previous == nil {
			_ = os.Remove(filepath.Join(m.store.Root(), id)) // 只有空目錄會被移除
		}
		return Result{}, err
	}
	m.prune(next)
	log.Printf("📦 帳號 %s 併入世界 %s（作者 %s，%s @ %.8s）", account.Name, id, next.Author, next.Ref, next.Commit)
	return Result{WorldID: id, Commit: next.Commit}, nil
}

func takenDown(e worldstore.Entry) error {
	return rejected("世界 %q 已被管理者下架（%s）", e.WorldID, e.TakedownReason)
}

// checkQuota 檢查併入新世界的名額
func (m *Manager) checkQuota(account Account, author string, entries []worldstore.Entry) error {
	ofAuthor := 0
	for _, e := range entries {
		if e.Author == author {
			ofAuthor++
		}
	}
	if len(entries) >= m.cfg.Limits.Total {
		return rejected("伺服器的上傳世界名額已滿（上限 %d 個）", m.cfg.Limits.Total)
	}
	if !account.Admin && ofAuthor >= m.cfg.Limits.PerAuthor {
		return rejected("作者 %s 最多併入 %d 個世界", author, m.cfg.Limits.PerAuthor)
	}
	return nil
}

const (
	withdrawnReason  = "作者已移除上架標記"
	withdrawnNotice  = "這個世界的作者已撤回上架"
	mismatchedNotice = "這個世界已暫停上架"
)

// consentProblem 區分「沒有標記」與「標記的值不符」（例如打錯字），回傳停用原因、
// 給請求者的開頭與給玩家的訊息
func consentProblem(found string) (reason, summary, notice string) {
	if found == "" {
		return withdrawnReason, "儲存庫已移除上架標記", withdrawnNotice
	}
	mismatch := fmt.Sprintf("上架標記不符（目前是 %q）", found)
	return mismatch, "儲存庫的" + mismatch, mismatchedNotice
}

// withdraw 處理缺少同意標記的版本。已併入的世界表示儲存庫撤回了同意：停用它。
// 程式與存檔保留，儲存庫加回標記後再更新即可恢復。回傳要告訴請求者的錯誤。
func (m *Manager) withdraw(noConsent *repository.ConsentError) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.store.Entries()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.URL != noConsent.URL || e.TakenDown {
			continue
		}
		reason, summary, notice := consentProblem(noConsent.Found)
		e.Disabled, e.DisabledReason = true, reason
		running := m.describe(e).Running
		if err := m.store.Put(e); err != nil {
			return fmt.Errorf("無法寫入世界清單: %w", err)
		}
		log.Printf("↩️ 世界 %s：%s，停用", e.WorldID, summary)
		if running {
			if err := m.unloadWithNotice(e.WorldID, notice); err != nil {
				log.Printf("⚠️ 停用世界 %s: %v", e.WorldID, err)
			}
		}
		return rejected("%s，世界 %q 已停用。要恢復時讓 manifest.json 有 \"publish\": %q 再更新", summary, e.WorldID, noConsent.Want)
	}
	return noConsent
}

// checkNewID 確認第一次發佈的 ID 完全沒有使用過
func (m *Manager) checkNewID(id string) error {
	if _, loaded := m.cfg.Registry.Get(id); loaded {
		return rejected("world_id %q 已被使用", id)
	}
	// 內建世界即使這次沒有載入（被停用或啟動失敗）也保留它的 ID
	entries, err := os.ReadDir(m.cfg.Gateway.WorldsDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), id) {
			return rejected("world_id %q 已被使用", id)
		}
	}
	if err := repository.CheckIDUnused(id, m.cfg.Gateway.DataDir, m.cfg.AccountsPath); err != nil {
		return err
	}
	return nil
}

// isUploadedRuntime 回報執行中的世界是否來自上傳目錄
func (m *Manager) isUploadedRuntime(rt gateway.WorldRuntime) bool {
	drv := rt.Driver()
	if drv == nil {
		return false
	}
	rel, err := filepath.Rel(m.store.Root(), drv.Config.MudLibPath)
	return err == nil && filepath.IsLocal(rel)
}

// install 將抓取的檔案移到版本目錄。目錄名稱是 commit，已存在時內容相同。
func (m *Manager) install(e worldstore.Entry, from string) (installed bool, err error) {
	parent := filepath.Join(m.store.Root(), e.WorldID)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return false, err
	}
	target := filepath.Join(parent, e.Commit)
	if _, err := os.Lstat(target); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.Rename(from, target); err != nil {
		return false, err
	}
	return true, nil
}

// switchTo 讓 next 成為執行中的版本並寫入清單。失敗時恢復 previous。
func (m *Manager) switchTo(previous *worldstore.Entry, next worldstore.Entry, wasRunning bool) error {
	if wasRunning {
		if err := m.unload(next.WorldID); err != nil {
			// 舊版卡住時仍要能換掉它；它的 Driver 已停止
			log.Printf("⚠️ 世界 %s 舊版未正常結束: %v", next.WorldID, err)
		}
	}
	err := m.run(next)
	if err == nil {
		if err = m.store.Put(next); err == nil {
			return nil
		}
		if unloadErr := m.unload(next.WorldID); unloadErr != nil {
			log.Printf("⚠️ 世界 %s: %v", next.WorldID, unloadErr)
		}
		err = fmt.Errorf("無法寫入世界清單: %w", err)
	} else {
		err = m.startFailure(next, err)
		if previous != nil {
			if markErr := m.store.MarkFailed(next.WorldID, next.Commit); markErr != nil {
				log.Printf("❌ 無法記錄世界 %s 的失敗版本: %v", next.WorldID, markErr)
			}
		}
	}

	if previous == nil {
		if asideErr := gateway.SetAsideFailedData(m.cfg.Gateway, next.WorldID); asideErr != nil {
			log.Printf("⚠️ 無法移開首次併入失敗的資料: %v", asideErr)
		}
		return err
	}
	if !wasRunning {
		return err
	}
	restore := *previous
	if restore.Disabled {
		return err
	}
	if restoreErr := m.run(restore); restoreErr != nil {
		log.Printf("❌ 世界 %s 舊版也無法重新啟動: %v", next.WorldID, restoreErr)
		if disableErr := m.store.Disable(next.WorldID, "更新失敗且舊版無法重新啟動"); disableErr != nil {
			log.Printf("❌ 無法停用世界 %s: %v", next.WorldID, disableErr)
		}
		return fmt.Errorf("%w（舊版也無法重新啟動，世界已停用）", err)
	}
	return fmt.Errorf("%w（已退回上一版）", err)
}

// startFailure 把啟動錯誤轉為可給作者看的訊息：保留 LPC 錯誤，去掉伺服器的路徑
func (m *Manager) startFailure(e worldstore.Entry, err error) error {
	log.Printf("❌ 世界 %s 版本 %.8s 啟動失敗: %v", e.WorldID, e.Commit, err)
	message := err.Error()
	for _, p := range []string{filepath.Join(m.store.Root(), e.WorldID, e.Commit), m.store.Root(), m.cfg.Gateway.DataDir, m.cfg.Gateway.CommonDir} {
		if p != "" {
			message = strings.ReplaceAll(message, p, "")
		}
	}
	return rejected("新版本無法啟動: %s", message)
}

// run 啟動一個版本、接上服務並讓玩家能進入
func (m *Manager) run(e worldstore.Entry) error {
	rt, err := gateway.StartUploaded(m.cfg.Gateway, m.store, e)
	if err != nil {
		return err
	}
	if m.cfg.Wire != nil {
		m.cfg.Wire(rt)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.cfg.Hub.AddWorld(ctx, rt); err != nil {
		rt.Stop()
		return err
	}
	return nil
}

func (m *Manager) unload(worldID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), unloadTimeout)
	defer cancel()
	return m.cfg.Hub.UnloadWorld(ctx, worldID)
}

func (m *Manager) unloadWithNotice(worldID, notice string) error {
	ctx, cancel := context.WithTimeout(context.Background(), unloadTimeout)
	defer cancel()
	return m.cfg.Hub.UnloadWorldWithNotice(ctx, worldID, notice)
}

// prune 只保留目前與上一個版本
func (m *Manager) prune(e worldstore.Entry) {
	parent := filepath.Join(m.store.Root(), e.WorldID)
	entries, err := os.ReadDir(parent)
	if err != nil {
		log.Printf("⚠️ 無法清理舊版本: %v", err)
		return
	}
	for _, v := range entries {
		if v.Name() != e.Commit && v.Name() != e.Previous {
			if err := os.RemoveAll(filepath.Join(parent, v.Name())); err != nil {
				log.Printf("⚠️ 無法清理舊版本 %s: %v", v.Name(), err)
			}
		}
	}
}
