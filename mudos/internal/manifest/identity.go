package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// RecordFile 是 data 目錄中記錄「這份資料屬於哪個世界」的檔案。
//
// 這是防止設定錯誤（例如改掉 world_id 後靜默換到空的資料目錄）的檢查，
// 不是安全保證：它位於世界的 /data 內，具權限的 LPC 可以改寫。
const RecordFile = ".world.json"

// Record data 目錄的身分紀錄
type Record struct {
	WorldID   string `json:"world_id"`
	MudlibID  string `json:"mudlib_id"`
	WorldDir  string `json:"world_dir"` // 建立紀錄時的世界目錄名稱
	CreatedAt string `json:"created_at"`
}

func readRecord(dataPath string) (Record, error) {
	var r Record
	raw, err := os.ReadFile(filepath.Join(dataPath, RecordFile))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("%s 已損毀: %w", filepath.Join(dataPath, RecordFile), err)
	}
	return r, nil
}

// CheckIdentity 在啟動世界前確認 world_id 沒有被更動。
//
// dataPath 是該世界的資料目錄。dataRoot 非空時（多世界模式，各世界資料位於其下），
// 另外檢查同一世界目錄是否曾以其他 world_id 建立過資料。
// 單一世界模式沒有可掃描的 data 根目錄，dataRoot 應傳空字串。
func CheckIdentity(m Manifest, worldDirName, dataPath, dataRoot string) error {
	record, err := readRecord(dataPath)
	switch {
	case err == nil:
		if record.WorldID != m.WorldID {
			return fmt.Errorf("資料目錄 %s 屬於 world_id %q，但 manifest 為 %q；world_id 不可變更",
				dataPath, record.WorldID, m.WorldID)
		}
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	if dataRoot == "" {
		return nil
	}
	entries, err := os.ReadDir(dataRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		other := filepath.Join(dataRoot, e.Name())
		// 其他目錄的紀錄損毀不應阻擋本世界
		if r, err := readRecord(other); err == nil && r.WorldDir == worldDirName && r.WorldID != m.WorldID {
			return fmt.Errorf("世界目錄 %q 原以 world_id %q 運行（資料在 %s），現在 manifest 為 %q；"+
				"world_id 不可變更。若確定要改名，請停機後將資料目錄改名為新 ID，並把其中 %s 的 world_id 改成新值",
				worldDirName, r.WorldID, other, m.WorldID, RecordFile)
		}
	}
	return nil
}

// SaveIdentity 在世界成功啟動後建立紀錄；已有紀錄時不覆寫。
// 啟動失敗的世界不會留下紀錄，作者仍可自由修正 world_id。
func SaveIdentity(m Manifest, worldDirName, dataPath string) error {
	if _, err := os.Stat(filepath.Join(dataPath, RecordFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	raw, err := json.MarshalIndent(Record{
		WorldID:   m.WorldID,
		MudlibID:  m.MudlibID,
		WorldDir:  worldDirName,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataPath, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataPath, RecordFile), append(raw, '\n'), 0644)
}
