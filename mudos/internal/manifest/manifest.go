// Package manifest 解析與驗證世界目錄中的 manifest.json。
//
// cmd/mud 與 cmd/fsmud 共用本套件。未列於 Manifest 的欄位屬於 MudLib
// （LPC 直接讀取 JSON），解析時忽略而不拒絕。
package manifest

import (
	"mudos/internal/confine"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"

	"mudos/driver"
)

const (
	// FileName 世界目錄中的 manifest 檔名
	FileName = "manifest.json"
	// CurrentVersion 本程式支援的最高 manifest 格式版本
	CurrentVersion = 1
)

var (
	worldIDPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	mudlibIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// legacyWorldIDPattern 舊版 manifest 沿用的寬鬆規則（world_id 會用於組合實體路徑與 URL）
	legacyWorldIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	versionPattern       = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
)

// Requires 世界對執行環境的需求
type Requires struct {
	DriverAPI int `json:"driver_api,omitempty"`
}

// Source 衍生世界的來源。目前僅解析與保存，供未來 Repository 功能使用；
// 不經由公開 API 輸出，因 Repository URL 可能含私人位址。
type Source struct {
	WorldID    string `json:"world_id,omitempty"`
	Repository string `json:"repository,omitempty"`
	Commit     string `json:"commit,omitempty"`
}

// Manifest 世界描述
type Manifest struct {
	ManifestVersion int                          `json:"manifest_version,omitempty"`
	WorldID         string                       `json:"world_id"`
	MudlibID        string                       `json:"mudlib_id,omitempty"`
	Version         string                       `json:"version,omitempty"`
	Name            string                       `json:"name"`
	NameEN          string                       `json:"name_en,omitempty"`
	Description     string                       `json:"description,omitempty"`
	StartRoom       string                       `json:"start_room,omitempty"`
	Rating          string                       `json:"rating,omitempty"`
	Features        map[string]any               `json:"features,omitempty"`
	I18nOverrides   map[string]map[string]string `json:"i18n_overrides,omitempty"`
	Requires        Requires                     `json:"requires,omitzero"`
	Source          Source                       `json:"source,omitzero"`
	// Publisher 是上傳世界用來證明儲存庫控制權的「帳號@主機」；內建世界不需要
	Publisher string `json:"publisher,omitempty"`

	// Warnings 不阻止載入、但應讓管理者知道的事項
	Warnings []string `json:"-"`
}

// Load 讀取 worldDir/manifest.json。dirName 是舊版 manifest 缺少 world_id 時的預設值。
// 沒有 manifest 時回傳的錯誤符合 errors.Is(err, fs.ErrNotExist)。
func Load(worldDir, dirName string) (Manifest, error) {
	path := filepath.Join(worldDir, FileName)
	var raw []byte
	file, err := confine.New(worldDir, FileName)
	if err == nil {
		raw, err = file.ReadFile()
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Manifest{}, err
		}
		return Manifest{}, fmt.Errorf("read %s: %w", path, err)
	}
	m, err := Parse(raw, dirName)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// ValidWorldID 回報 id 是否符合新版 manifest 的 world_id 規則
func ValidWorldID(id string) bool { return worldIDPattern.MatchString(id) }

// Parse 解析並驗證 manifest 內容
func Parse(raw []byte, dirName string) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}

	switch {
	case m.ManifestVersion < 0 || m.ManifestVersion > CurrentVersion:
		return Manifest{}, fmt.Errorf("unsupported manifest_version %d (supported: up to %d)", m.ManifestVersion, CurrentVersion)

	case m.ManifestVersion == 0:
		m.Warnings = append(m.Warnings, "缺少 manifest_version，以舊版格式載入")
		if m.WorldID == "" {
			m.WorldID = dirName
		}
		if !legacyWorldIDPattern.MatchString(m.WorldID) {
			return Manifest{}, fmt.Errorf("invalid world_id: %q", m.WorldID)
		}
		if m.MudlibID == "" {
			m.MudlibID = m.WorldID
		}

	default:
		if !worldIDPattern.MatchString(m.WorldID) {
			return Manifest{}, fmt.Errorf("invalid world_id: %q (must match %s)", m.WorldID, worldIDPattern)
		}
		if m.MudlibID == "" {
			m.MudlibID = m.WorldID
		}
		if !mudlibIDPattern.MatchString(m.MudlibID) {
			return Manifest{}, fmt.Errorf("invalid mudlib_id: %q (must match %s)", m.MudlibID, mudlibIDPattern)
		}
		if !versionPattern.MatchString(m.Version) {
			return Manifest{}, fmt.Errorf("invalid version: %q (must be MAJOR.MINOR.PATCH)", m.Version)
		}
	}

	if need := m.Requires.DriverAPI; need < 0 || need > driver.APIVersion {
		return Manifest{}, fmt.Errorf("world requires driver_api %d, this driver provides %d", need, driver.APIVersion)
	}
	return m, nil
}
