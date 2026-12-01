package gateway

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mudos/internal/manifest"
	"mudos/internal/worldstore"
)

// ReservedWorldIDs 是資料目錄中另有用途的名稱
var ReservedWorldIDs = []string{"platform", "worlds"}

// DefaultUploadedStartTimeout 是單一上傳世界的啟動時間上限
const DefaultUploadedStartTimeout = 15 * time.Second

// ErrStartTimeout 表示世界啟動超過時間上限
var ErrStartTimeout = errors.New("啟動逾時")

// loadUploaded 在內建世界之後載入上傳世界。
//
// 上傳世界的程式在啟動時就會執行，而且清單位於持久化磁碟，每次重啟都會再載入。
// 因此任何失敗都不得讓伺服器起不來：啟動逾時或啟動中程序中斷的世界會被停用。
// 逾時世界的 goroutine 無法強制終止，仍會佔用 CPU 直到程序重啟（單一程序的限制）。
func loadUploaded(reg *Registry, cfg Config) {
	store := worldstore.New(cfg.UploadedDir)
	quarantined, err := recoverInterruptedStart(reg, cfg, store)
	if err != nil {
		log.Printf("❌ 無法讀取啟動紀錄，本次不載入上傳世界: %v", err)
		return
	}

	entries, err := store.Entries()
	if err != nil {
		log.Printf("❌ 無法讀取上傳世界清單，本次不載入上傳世界: %v", err)
		return
	}
	slices.SortFunc(entries, func(a, b worldstore.Entry) int { return strings.Compare(a.WorldID, b.WorldID) })
	for _, e := range entries {
		switch {
		case e.TakenDown:
			log.Printf("⛔ 上傳世界 %s 已被管理者下架：%s", e.WorldID, e.TakedownReason)
			continue
		case e.Disabled:
			log.Printf("⏸️ 上傳世界 %s 已停用：%s", e.WorldID, e.DisabledReason)
			continue
		case e.WorldID == quarantined || slices.Contains(cfg.DisabledWorlds, e.WorldID):
			log.Printf("⏸️ 略過上傳世界 %s", e.WorldID)
			continue
		}
		if err := loadUploadedWorld(reg, cfg, store, e); err != nil {
			log.Printf("❌ 略過上傳世界 %s: %v", e.WorldID, err)
		}
	}
}

// recoverInterruptedStart 處理上次啟動中斷留下的紀錄，回傳本次不可載入的 world_id。
//
// 只有紀錄的版本就是登記的版本時才停用世界。啟動新版本時中斷，登記仍指向先前可用的版本，
// 照常載入即可。
func recoverInterruptedStart(reg *Registry, cfg Config, store *worldstore.Store) (string, error) {
	id, commit, found, err := store.Starting()
	if err != nil || !found {
		return "", err
	}
	e, registered, err := store.Find(id)
	if err != nil {
		return "", err
	}
	clearMarker := func() {
		if err := store.ClearStarting(); err != nil {
			log.Printf("❌ 無法清除啟動紀錄: %v", err)
		}
	}
	switch {
	case registered && e.Commit == commit:
		log.Printf("🚫 上次啟動世界 %q 時伺服器中斷，停用該世界", id)
		if err := store.MarkFailed(id, commit); err != nil {
			log.Printf("❌ 無法記錄世界 %q 的失敗版本: %v", id, err)
		}
		if err := store.Disable(id, "上次啟動這個世界時伺服器中斷"); err != nil {
			// 保留紀錄，下次開機再試著停用
			log.Printf("❌ 無法停用世界 %q: %v", id, err)
		} else {
			clearMarker()
		}
		return id, nil
	case !registered:
		// 首次發佈時中斷：移開它建立的資料目錄，讓同一個 ID 可以重新發佈
		if _, builtin := reg.Get(id); !builtin {
			if err := SetAsideFailedData(cfg, id); err != nil {
				log.Printf("❌ 無法移開首次發佈失敗的資料: %v", err)
			}
		}
	default:
		log.Printf("⚠️ 上次啟動世界 %q 的新版本時伺服器中斷，沿用登記的版本", id)
		if err := store.MarkFailed(id, commit); err != nil {
			log.Printf("❌ 無法記錄世界 %q 的失敗版本: %v", id, err)
		}
	}
	clearMarker()
	return "", nil
}

// SetAsideFailedData 將從未成功啟動過的世界所建立的資料目錄移到 <上傳目錄>/.failed/。
// 有身分紀錄（曾成功啟動）的資料目錄不動。
func SetAsideFailedData(cfg Config, worldID string) error {
	if cfg.DataDir == "" || cfg.UploadedDir == "" || !manifest.ValidWorldID(worldID) || slices.Contains(ReservedWorldIDs, worldID) {
		return nil
	}
	data := filepath.Join(cfg.DataDir, worldID)
	if _, err := os.Lstat(data); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(data, manifest.RecordFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	failed := filepath.Join(cfg.UploadedDir, ".failed")
	if err := os.MkdirAll(failed, 0o755); err != nil {
		return err
	}
	// 所有世界合計只保留最近一次：換 ID 反覆發佈失敗也不會累積佔滿磁碟
	older, err := os.ReadDir(failed)
	if err != nil {
		return err
	}
	for _, o := range older {
		if err := os.RemoveAll(filepath.Join(failed, o.Name())); err != nil {
			return err
		}
	}
	return os.Rename(data, filepath.Join(failed, worldID))
}

// StartUploaded 啟動 e 指定的版本，但不註冊。呼叫端必須確保同一 world_id 沒有其他 Driver
// 在執行（兩者會共用資料目錄），之後註冊回傳的 runtime 或停止它。
//
// 啟動期間留有啟動紀錄；回傳 ErrStartTimeout 時紀錄已清除，是否停用由呼叫端決定。
func StartUploaded(cfg Config, store *worldstore.Store, e worldstore.Entry) (WorldRuntime, error) {
	dir, err := store.Dir(e)
	if err != nil {
		return nil, err
	}
	mf, err := manifest.Load(dir, e.WorldID)
	if err != nil {
		return nil, err
	}
	if mf.ManifestVersion < 1 || mf.WorldID != e.WorldID {
		return nil, fmt.Errorf("manifest 的 world_id %q 與登記的 %q 不符", mf.WorldID, e.WorldID)
	}
	// 沒有資料目錄時，Driver 會在唯讀的程式目錄內建立資料目錄
	if cfg.DataDir == "" {
		return nil, errors.New("載入上傳世界需要資料目錄")
	}
	if err := store.SetStarting(e.WorldID, e.Commit); err != nil {
		return nil, fmt.Errorf("無法寫入啟動紀錄，不啟動: %w", err)
	}
	defer func() {
		if err := store.ClearStarting(); err != nil {
			log.Printf("❌ 無法清除啟動紀錄: %v", err)
		}
	}()
	timeout := cfg.UploadedStartTimeout
	if timeout <= 0 {
		timeout = DefaultUploadedStartTimeout
	}
	masterFile := cfg.MasterFile
	if masterFile == "" {
		masterFile = "master.c"
	}
	cleanUp := cfg.CleanUpInterval
	if cleanUp == 0 {
		cleanUp = 5 * time.Minute
	}
	// 版本目錄名稱每次更新都不同，身分紀錄使用固定的 world_id
	spec := worldSpec{manifest: mf, dir: dir, dirName: e.WorldID, readOnly: true, timeout: timeout, uploaded: true, author: e.Author}
	return startWorld(cfg, spec, masterFile, cleanUp)
}

func loadUploadedWorld(reg *Registry, cfg Config, store *worldstore.Store, e worldstore.Entry) error {
	// 內建世界先載入。同 ID 的上傳世界不可啟動，否則兩者共用存檔
	if _, exists := reg.Get(e.WorldID); exists {
		return fmt.Errorf("world_id 與已載入的世界重複")
	}
	rt, err := StartUploaded(cfg, store, e)
	if errors.Is(err, ErrStartTimeout) {
		if disableErr := errors.Join(store.MarkFailed(e.WorldID, e.Commit), store.Disable(e.WorldID, "啟動超過時間上限")); disableErr != nil {
			return errors.Join(err, disableErr)
		}
	}
	if err != nil {
		return err
	}
	if err := reg.Register(rt); err != nil {
		rt.Stop()
		return err
	}
	return nil
}
