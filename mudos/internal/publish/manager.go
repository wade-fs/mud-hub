// Package publish 在伺服器執行中發佈與更新玩家上傳的世界。
//
// 同一時間只處理一個發佈。更新時先卸載舊版再啟動新版（兩個 Driver 不可共用資料目錄）；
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
	// AccountsPath 是平台帳號檔，用來確認 world_id 沒有角色綁定
	AccountsPath string
	// Wire 在玩家能進入世界之前接上各項服務
	Wire func(gateway.WorldRuntime)
}

// Account 是發佈者；取自工作階段，不可取自請求內容
type Account struct {
	ID    string
	Name  string
	Admin bool
}

// Request 是一次發佈。第一次提供 URL；更新提供 WorldID（也可再次提供相同的 URL）。
type Request struct {
	WorldID string `json:"world_id"`
	URL     string `json:"url"`
	Ref     string `json:"ref"`
}

// Result 是成功發佈的結果
type Result struct {
	WorldID string
	Commit  string
	// Unchanged 表示指定的版本就是目前執行中的版本
	Unchanged bool
}

// Manager 發佈與更新上傳世界
type Manager struct {
	cfg   Config
	store *worldstore.Store

	// busy 涵蓋整個發佈流程，包含「確認 ID 可用」到「寫入清單」
	busy sync.Mutex
}

// ErrRejected 表示請求不被接受；訊息可以顯示給發佈者
var ErrRejected = errors.New("無法發佈")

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
	return &Manager{cfg: cfg, store: worldstore.New(cfg.Gateway.UploadedDir)}, nil
}

// World 是上傳者看到的一個世界
type World struct {
	worldstore.Entry
	Running bool `json:"running"`
}

// Owned 回傳 accountID 擁有的世界
func (m *Manager) Owned(accountID string) ([]World, error) {
	entries, err := m.store.Entries()
	if err != nil {
		return nil, err
	}
	out := []World{}
	for _, e := range entries {
		if e.OwnerID == accountID {
			_, running := m.cfg.Registry.Get(e.WorldID)
			out = append(out, World{Entry: e, Running: running})
		}
	}
	return out, nil
}

func rejected(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRejected}, args...)...)
}

// Publish 發佈或更新一個世界。ctx 只限制抓取；開始切換版本後一定會做完。
func (m *Manager) Publish(ctx context.Context, account Account, req Request) (Result, error) {
	if !m.busy.TryLock() {
		return Result{}, repository.ErrBusy
	}
	defer m.busy.Unlock()

	var previous *worldstore.Entry
	upload := repository.UploadRequest{AccountID: account.ID, AccountName: account.Name, URL: req.URL, Ref: req.Ref}
	if req.WorldID != "" {
		e, found, err := m.store.Find(req.WorldID)
		if err != nil {
			return Result{}, err
		}
		if !found || e.OwnerID != account.ID {
			return Result{}, rejected("找不到你擁有的世界 %q", req.WorldID)
		}
		if req.URL != "" {
			return Result{}, rejected("更新使用登記的儲存庫位址，不能更換")
		}
		previous = &e
		upload.Existing = &repository.Registration{WorldID: e.WorldID, OwnerID: e.OwnerID, URL: e.URL}
	}

	candidate, err := m.cfg.Fetcher.Fetch(ctx, upload)
	if err != nil {
		return Result{}, err
	}
	defer candidate.Close()
	id := candidate.Manifest.WorldID

	if previous == nil {
		e, found, err := m.store.Find(id)
		if err != nil {
			return Result{}, err
		}
		switch {
		case !found:
		case e.OwnerID == account.ID && e.URL == candidate.Registration.URL:
			previous = &e // 同一儲存庫再次發佈就是更新同一個世界
		default:
			return Result{}, rejected("world_id %q 已被使用", id)
		}
	}
	if slices.Contains(m.cfg.Gateway.DisabledWorlds, id) {
		return Result{}, rejected("世界 %q 已被伺服器停用", id)
	}
	running, isRunning := m.cfg.Registry.Get(id)
	if previous == nil {
		if err := m.checkNewID(id); err != nil {
			return Result{}, err
		}
	} else if isRunning && !m.isUploadedRuntime(running) {
		return Result{}, rejected("world_id %q 與內建世界相同", id)
	}

	if previous != nil && previous.Commit == candidate.Commit && !previous.Disabled && isRunning {
		return Result{WorldID: id, Commit: candidate.Commit, Unchanged: true}, nil
	}

	next := worldstore.Entry{
		WorldID: id, OwnerID: account.ID, URL: candidate.Registration.URL,
		Ref: candidate.Ref, Commit: candidate.Commit,
	}
	if previous != nil {
		next.URL = previous.URL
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
	log.Printf("📦 帳號 %s 發佈世界 %s（%s @ %.8s）", account.Name, id, next.Ref, next.Commit)
	return Result{WorldID: id, Commit: next.Commit}, nil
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
	}

	if previous == nil {
		if asideErr := gateway.SetAsideFailedData(m.cfg.Gateway, next.WorldID); asideErr != nil {
			log.Printf("⚠️ 無法移開首次發佈失敗的資料: %v", asideErr)
		}
		return err
	}
	if !wasRunning {
		return err
	}
	if restoreErr := m.run(*previous); restoreErr != nil {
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
