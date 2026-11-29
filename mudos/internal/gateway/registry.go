package gateway

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"mudos/driver"
	"mudos/internal/manifest"
)

// Config 定義 Multi-World Gateway 的載入與路徑設定
type Config struct {
	WorldsDir       string
	CommonDir       string
	DataDir         string
	LogDir          string
	MasterFile      string
	HeartBeatTick   time.Duration
	CleanUpInterval time.Duration
}

// Registry 管理所有已啟動的世界實例
type Registry struct {
	mu     sync.RWMutex
	worlds map[string]WorldRuntime
	order  []string
}

// NewRegistry 建立空的 Registry（可用於單測或動態註冊）
func NewRegistry() *Registry {
	return &Registry{
		worlds: make(map[string]WorldRuntime),
	}
}

// Register 註冊一個世界實例
func (r *Registry) Register(rt WorldRuntime) error {
	if rt == nil || rt.WorldID() == "" {
		return fmt.Errorf("invalid world runtime")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.worlds[rt.WorldID()]; exists {
		return fmt.Errorf("duplicate world_id: %s", rt.WorldID())
	}
	r.worlds[rt.WorldID()] = rt
	r.order = append(r.order, rt.WorldID())
	sort.Strings(r.order)
	return nil
}

// Remove 將世界移出 Registry（不停止它）。停止流程由持有玩家連線的一方統籌。
func (r *Registry) Remove(worldID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.worlds[worldID]; !ok {
		return
	}
	delete(r.worlds, worldID)
	r.order = slices.DeleteFunc(r.order, func(id string) bool { return id == worldID })
}

// Get 依 world_id 取得世界實例
func (r *Registry) Get(worldID string) (WorldRuntime, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, ok := r.worlds[worldID]
	return rt, ok
}

// List 回傳所有世界資訊（依 world_id 排序）
func (r *Registry) List() []WorldInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]WorldInfo, 0, len(r.order))
	for _, id := range r.order {
		if rt, ok := r.worlds[id]; ok {
			out = append(out, rt.Info())
		}
	}
	return out
}

// Runtimes 回傳所有世界實例（依 world_id 排序）
func (r *Registry) Runtimes() []WorldRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]WorldRuntime, 0, len(r.order))
	for _, id := range r.order {
		if rt, ok := r.worlds[id]; ok {
			out = append(out, rt)
		}
	}
	return out
}

// StopAll 停止所有已啟動的世界 Driver
func (r *Registry) StopAll() {
	for _, rt := range r.Runtimes() {
		rt.Stop()
	}
}

// loadWorld 載入單一世界並註冊。目錄內沒有 manifest.json 時視為非世界目錄，直接略過。
func loadWorld(reg *Registry, cfg Config, worldDir, dirName, masterFile string, cleanUp time.Duration) (err error) {
	mf, err := manifest.Load(worldDir, dirName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	worldID := mf.WorldID
	for _, warning := range mf.Warnings {
		log.Printf("⚠️ 世界 [%s]: %s", worldID, warning)
	}
	// 必須在啟動前檢查，否則重複的世界會先寫入既有世界的 data 目錄
	if _, exists := reg.Get(worldID); exists {
		return fmt.Errorf("duplicate world_id: %s", worldID)
	}

	var dataPath, logPath string
	if cfg.DataDir != "" {
		dataPath = filepath.Join(cfg.DataDir, worldID)
	}
	if cfg.LogDir != "" {
		logPath = filepath.Join(cfg.LogDir, worldID)
	}

	// 必須在 driver.New 之前檢查：它會建立資料目錄
	if dataPath != "" {
		if err := manifest.CheckIdentity(mf, dirName, dataPath, cfg.DataDir); err != nil {
			return err
		}
	}

	var drv *driver.Driver
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic while loading world %s: %v", worldID, rec)
		}
		if err != nil && drv != nil {
			drv.Stop()
		}
	}()

	drv = driver.New(driver.DriverConfig{
		MudLibPath:      worldDir,
		CommonPath:      cfg.CommonDir,
		DataPath:        dataPath,
		LogPath:         logPath,
		MasterFile:      masterFile,
		HeartBeatTick:   cfg.HeartBeatTick,
		CleanUpInterval: cleanUp,
		// 單一世界不得結束整個 Gateway 程序
		OnShutdown: func(exitCode int) {
			log.Printf("🛡️ [Gateway:%s] 已拒絕 shutdown(%d)：Gateway 模式下世界不可關閉伺服器程序", worldID, exitCode)
		},
	})

	log.Printf("🌍 啟動世界 [%s] (%s) MudLib=%s Data=%s", worldID, mf.Name, worldDir, dataPath)
	if err := drv.Start(); err != nil {
		return fmt.Errorf("start world %s: %w", worldID, err)
	}

	if dataPath != "" {
		if err := manifest.SaveIdentity(mf, dirName, dataPath); err != nil {
			return fmt.Errorf("save world identity %s: %w", worldID, err)
		}
	}

	return reg.Register(NewDriverRuntime(mf, drv, worldDir))
}

// LoadWorlds 掃描 WorldsDir/*/manifest.json，為每個世界建立獨立 Driver 並啟動
func LoadWorlds(cfg Config) (*Registry, error) {
	entries, err := os.ReadDir(cfg.WorldsDir)
	if err != nil {
		return nil, fmt.Errorf("read worlds dir %s: %w", cfg.WorldsDir, err)
	}

	masterFile := cfg.MasterFile
	if masterFile == "" {
		masterFile = "master.c"
	}
	cleanUp := cfg.CleanUpInterval
	if cleanUp == 0 {
		cleanUp = 5 * time.Minute
	}

	reg := NewRegistry()
	var failures []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		if strings.HasPrefix(dirName, "_") || strings.HasPrefix(dirName, ".") {
			continue
		}

		worldDir := filepath.Join(cfg.WorldsDir, dirName)
		// 單一世界載入失敗只略過該世界，不影響其他世界
		if err := loadWorld(reg, cfg, worldDir, dirName, masterFile, cleanUp); err != nil {
			log.Printf("❌ 略過世界目錄 %s: %v", worldDir, err)
			failures = append(failures, fmt.Errorf("%s: %w", dirName, err))
		}
	}

	if len(reg.order) == 0 {
		if len(failures) > 0 {
			return nil, fmt.Errorf("no world could be loaded under %s: %w", cfg.WorldsDir, errors.Join(failures...))
		}
		return nil, fmt.Errorf("no valid worlds found under %s", cfg.WorldsDir)
	}
	return reg, nil
}
