package gateway

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"mudos/internal/manifest"
	"mudos/internal/worldstore"
)

// DefaultUploadedStartTimeout 是單一上傳世界的啟動時間上限
const DefaultUploadedStartTimeout = 15 * time.Second

var errStartTimeout = errors.New("啟動逾時")

// loadUploaded 在內建世界之後載入上傳世界。
//
// 上傳世界的程式在啟動時就會執行，而且清單位於持久化磁碟，每次重啟都會再載入。
// 因此任何失敗都不得讓伺服器起不來：啟動逾時或啟動中程序中斷的世界會被停用。
// 逾時世界的 goroutine 無法強制終止，仍會佔用 CPU 直到程序重啟（單一程序的限制）。
func loadUploaded(reg *Registry, cfg Config, masterFile string, cleanUp time.Duration) {
	store := worldstore.New(cfg.UploadedDir)
	quarantined := ""
	if id, found, err := store.Starting(); err != nil {
		log.Printf("❌ 無法讀取啟動紀錄，本次不載入上傳世界: %v", err)
		return
	} else if found {
		quarantined = id
		log.Printf("🚫 上次啟動世界 %q 時伺服器中斷，停用該世界", id)
		if err := store.Disable(id, "上次啟動這個世界時伺服器中斷"); err != nil {
			// 保留紀錄，下次開機再試著停用
			log.Printf("❌ 無法停用世界 %q: %v", id, err)
		} else if err := store.ClearStarting(); err != nil {
			log.Printf("❌ 無法清除啟動紀錄: %v", err)
		}
	}

	entries, err := store.Entries()
	if err != nil {
		log.Printf("❌ 無法讀取上傳世界清單，本次不載入上傳世界: %v", err)
		return
	}
	slices.SortFunc(entries, func(a, b worldstore.Entry) int { return strings.Compare(a.WorldID, b.WorldID) })
	for _, e := range entries {
		switch {
		case e.Disabled:
			log.Printf("⏸️ 上傳世界 %s 已停用：%s", e.WorldID, e.DisabledReason)
			continue
		case e.WorldID == quarantined || slices.Contains(cfg.DisabledWorlds, e.WorldID):
			log.Printf("⏸️ 略過上傳世界 %s", e.WorldID)
			continue
		}
		if err := loadUploadedWorld(reg, cfg, store, e, masterFile, cleanUp); err != nil {
			log.Printf("❌ 略過上傳世界 %s: %v", e.WorldID, err)
		}
	}
}

func loadUploadedWorld(reg *Registry, cfg Config, store *worldstore.Store, e worldstore.Entry, masterFile string, cleanUp time.Duration) error {
	dir, err := store.Dir(e)
	if err != nil {
		return err
	}
	mf, err := manifest.Load(dir, e.WorldID)
	if err != nil {
		return err
	}
	if mf.ManifestVersion < 1 || mf.WorldID != e.WorldID {
		return fmt.Errorf("manifest 的 world_id %q 與登記的 %q 不符", mf.WorldID, e.WorldID)
	}
	// 內建世界先載入。同 ID 的上傳世界不可啟動，否則兩者共用存檔
	if _, exists := reg.Get(e.WorldID); exists {
		return fmt.Errorf("world_id 與已載入的世界重複")
	}
	// 沒有資料目錄時，Driver 會在唯讀的程式目錄內建立資料目錄
	if cfg.DataDir == "" {
		return errors.New("載入上傳世界需要資料目錄")
	}
	if err := store.SetStarting(e.WorldID); err != nil {
		return fmt.Errorf("無法寫入啟動紀錄，不啟動: %w", err)
	}
	timeout := cfg.UploadedStartTimeout
	if timeout <= 0 {
		timeout = DefaultUploadedStartTimeout
	}
	// 版本目錄名稱每次更新都不同，身分紀錄使用固定的 world_id
	err = loadWorld(reg, cfg, worldSpec{
		manifest: mf, dir: dir, dirName: e.WorldID, readOnly: true, timeout: timeout,
	}, masterFile, cleanUp)
	if errors.Is(err, errStartTimeout) {
		if disableErr := store.Disable(e.WorldID, fmt.Sprintf("啟動超過 %s", timeout)); disableErr != nil {
			return errors.Join(err, disableErr) // 保留啟動紀錄，下次開機停用
		}
	}
	if clearErr := store.ClearStarting(); clearErr != nil {
		log.Printf("❌ 無法清除啟動紀錄: %v", clearErr)
	}
	return err
}
