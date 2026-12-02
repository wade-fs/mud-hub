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
	"mudos/internal/emailverify"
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
	// UploadedDir 是上傳世界目錄（見 internal/worldstore）；空字串表示不載入任何上傳世界
	UploadedDir string
	// DisabledWorlds 是不載入的 world_id
	DisabledWorlds []string
	// UploadedStartTimeout 是單一上傳世界的啟動時間上限；0 使用預設值
	UploadedStartTimeout time.Duration
	// Email 提供認證碼寄送給各世界的 email_* efun；nil 表示不能寄信
	Email *emailverify.Service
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

// worldSpec 描述一個要啟動的世界
type worldSpec struct {
	manifest manifest.Manifest
	dir      string
	// dirName 是身分紀錄使用的世界目錄名稱
	dirName string
	// readOnly 禁止世界寫入自己的程式目錄
	readOnly bool
	// timeout 大於 0 時限制啟動時間
	timeout time.Duration
	// uploaded 與 author 由伺服器決定，供大廳標示；不得取自 manifest
	uploaded bool
	author   string
}

// loadBuiltin 載入映像中的一個世界。目錄內沒有 manifest.json 時視為非世界目錄，直接略過。
func loadBuiltin(reg *Registry, cfg Config, worldDir, dirName, masterFile string, cleanUp time.Duration) error {
	if slices.Contains(cfg.DisabledWorlds, dirName) {
		log.Printf("⏸️ 略過世界 %s", dirName)
		return nil
	}
	mf, err := manifest.Load(worldDir, dirName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return loadWorld(reg, cfg, worldSpec{manifest: mf, dir: worldDir, dirName: dirName}, masterFile, cleanUp)
}

// loadWorld 啟動單一世界並註冊
func loadWorld(reg *Registry, cfg Config, spec worldSpec, masterFile string, cleanUp time.Duration) error {
	// 必須在啟動前檢查，否則重複的世界會先寫入既有世界的 data 目錄
	if _, exists := reg.Get(spec.manifest.WorldID); exists {
		return fmt.Errorf("duplicate world_id: %s", spec.manifest.WorldID)
	}
	rt, err := startWorld(cfg, spec, masterFile, cleanUp)
	if err != nil {
		return err
	}
	if err := reg.Register(rt); err != nil {
		rt.Stop()
		return err
	}
	return nil
}

// startWorld 啟動單一世界，不註冊
func startWorld(cfg Config, spec worldSpec, masterFile string, cleanUp time.Duration) (WorldRuntime, error) {
	mf := spec.manifest
	worldID := mf.WorldID
	for _, warning := range mf.Warnings {
		log.Printf("⚠️ 世界 [%s]: %s", worldID, warning)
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
		if err := manifest.CheckIdentity(mf, spec.dirName, dataPath, cfg.DataDir); err != nil {
			return nil, err
		}
	}

	log.Printf("🌍 啟動世界 [%s] (%s) MudLib=%s Data=%s", worldID, mf.Name, spec.dir, dataPath)
	dcfg := driver.DriverConfig{
		MudLibPath:      spec.dir,
		CommonPath:      cfg.CommonDir,
		DataPath:        dataPath,
		LogPath:         logPath,
		MasterFile:      masterFile,
		HeartBeatTick:   cfg.HeartBeatTick,
		CleanUpInterval: cleanUp,
		ReadOnlyCode:    spec.readOnly,
		Email:           cfg.Email,
		NoRawHTML:       spec.uploaded,
		// 單一世界不得結束整個 Gateway 程序
		OnShutdown: func(exitCode int) {
			log.Printf("🛡️ [Gateway:%s] 已拒絕 shutdown(%d)：Gateway 模式下世界不可關閉伺服器程序", worldID, exitCode)
		},
	}
	if spec.uploaded {
		if !mf.Engine.IsZero() {
			log.Printf("⚠️ 世界 [%s]: 上傳世界不採用 manifest 的 engine 選項", worldID)
		}
	} else {
		applyEngine(&dcfg, mf.Engine)
	}
	drv, err := startDriver(dcfg, worldID, spec.timeout)
	if err != nil {
		return nil, err
	}

	if dataPath != "" {
		if err := manifest.SaveIdentity(mf, spec.dirName, dataPath); err != nil {
			drv.Stop()
			return nil, fmt.Errorf("save world identity %s: %w", worldID, err)
		}
	}

	rt := NewDriverRuntime(mf, drv, spec.dir)
	rt.uploaded, rt.author = spec.uploaded, spec.author
	return rt, nil
}

// applyEngine 把內建世界 manifest 的 engine 選項套到 Driver 設定；全部省略時不改任何東西。
func applyEngine(c *driver.DriverConfig, e manifest.Engine) {
	if e.Master != "" {
		c.MasterFile = e.Master
	}
	c.SimulEfunFile = e.SimulEfun
	c.GlobalInclude = e.GlobalInclude
	c.StripModifiers = e.StripModifiers
	c.WritablePaths = e.WritablePaths
	c.MudOSCompat = e.MudOSCompat
	if e.HeartBeatMS > 0 {
		c.HeartBeatTick = time.Duration(e.HeartBeatMS) * time.Millisecond
	}
	if e.CleanupMinutes > 0 {
		c.CleanUpInterval = time.Duration(e.CleanupMinutes) * time.Minute
	}
	if e.NoCommon {
		c.CommonPath = ""
	}
}

// startDriver 建立並啟動 Driver。timeout 大於 0 時逾時即放棄，之後若啟動完成則立刻停止。
func startDriver(config driver.DriverConfig, worldID string, timeout time.Duration) (*driver.Driver, error) {
	type result struct {
		drv *driver.Driver
		err error
	}
	start := func() (res result) {
		defer func() {
			if rec := recover(); rec != nil {
				res.err = fmt.Errorf("panic while loading world %s: %v", worldID, rec)
			}
			if res.err != nil && res.drv != nil {
				res.drv.Stop()
				res.drv = nil
			}
		}()
		res.drv = driver.New(config)
		if err := res.drv.Start(); err != nil {
			res.err = fmt.Errorf("start world %s: %w", worldID, err)
		}
		return res
	}
	if timeout <= 0 {
		res := start()
		return res.drv, res.err
	}
	done := make(chan result, 1)
	go func() { done <- start() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-done:
		return res.drv, res.err
	case <-timer.C:
		go func() {
			if res := <-done; res.drv != nil {
				res.drv.Stop()
			}
		}()
		return nil, fmt.Errorf("%w: 世界 %s 超過 %s", ErrStartTimeout, worldID, timeout)
	}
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
		if err := loadBuiltin(reg, cfg, worldDir, dirName, masterFile, cleanUp); err != nil {
			log.Printf("❌ 略過世界目錄 %s: %v", worldDir, err)
			failures = append(failures, fmt.Errorf("%s: %w", dirName, err))
		}
	}

	if cfg.UploadedDir != "" {
		loadUploaded(reg, cfg)
	}

	if len(reg.order) == 0 {
		if len(failures) > 0 {
			return nil, fmt.Errorf("no world could be loaded under %s: %w", cfg.WorldsDir, errors.Join(failures...))
		}
		return nil, fmt.Errorf("no valid worlds found under %s", cfg.WorldsDir)
	}
	return reg, nil
}
