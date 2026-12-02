// Package manifest 解析與驗證世界目錄中的 manifest.json。
//
// cmd/mud 與 cmd/fsmud 共用本套件。未列於 Manifest 的欄位屬於 MudLib
// （LPC 直接讀取 JSON），解析時忽略而不拒絕。
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mudos/internal/confine"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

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

// Engine 是舊版 mudlib 需要的直譯器選項（例如 fantasy-space）。只有隨映像出貨的內建世界採用；
// 上傳世界的這個欄位會被忽略，因為它能改變心跳頻率與共用層，不該由上傳者決定。
// 全部省略時行為與先前完全相同。
type Engine struct {
	// Master、SimulEfun 是世界目錄內的虛擬路徑，例如 "/adm/obj/master.c"
	Master    string `json:"master,omitempty"`
	SimulEfun string `json:"simul_efun,omitempty"`
	// GlobalInclude 是每個檔案自動引入的標頭檔，例如 "globals.h"
	GlobalInclude string `json:"global_include,omitempty"`
	// StripModifiers 移除 static、varargs、nomask 等修飾詞（相容舊版 LPC）
	StripModifiers bool `json:"strip_modifiers,omitempty"`
	// HeartBeatMS 是心跳間隔（毫秒）；0 沿用 Gateway 的設定
	HeartBeatMS int `json:"heartbeat_ms,omitempty"`
	// CleanupMinutes 是清理閒置物件的間隔（分鐘）；0 沿用 Gateway 的設定
	CleanupMinutes int `json:"cleanup_minutes,omitempty"`
	// NoCommon 讓這個世界不疊上 mudlib/common，只讀自己的目錄
	NoCommon bool `json:"no_common,omitempty"`
	// WritablePaths 是世界目錄內允許腳本寫入的虛擬路徑前綴（例如 "/adm/etc"）。
	// 正式環境的世界目錄是唯讀的，這些路徑的寫入會改存到資料目錄的 _world/ 之下，
	// 讀取時優先看到寫入後的內容，沒有才讀世界目錄原有的檔案。
	WritablePaths []string `json:"writable_paths,omitempty"`
	// MudOSCompat 開啟舊版 MudOS 的行為，給依它寫成的舊 mudlib 用：
	//   - sscanf 的回傳值把 %* 略過的轉換也算進去（舊程式拿 sscanf(file, "/data/%*s") 當路徑判斷）
	//   - explode 會略過字串開頭的分隔符號（explode("/adm/x", "/") 得到 ({"adm", "x"})）
	//   - file_name()/base_name() 回傳的物件名稱不帶 ".c"
	//   - 啟用 uid/euid 權限模型：物件建立時由 master 的 creator_file() 決定 uid，
	//     seteuid() 要經過 master 的 valid_seteuid()，export_uid() 把自己的 euid 交給別的物件
	// 沒有開啟時維持現行行為（getuid/geteuid 是簡化版，seteuid 什麼都不做）。
	MudOSCompat bool `json:"mudos_compat,omitempty"`
}

const maxWritablePaths = 32

// IsZero 回報是否完全沒設定任何選項（含切片欄位，所以不能直接用 == 比較）
func (e Engine) IsZero() bool { return reflect.ValueOf(e).IsZero() }

func (e Engine) validate() error {
	for name, path := range map[string]string{"master": e.Master, "simul_efun": e.SimulEfun} {
		if path == "" {
			continue
		}
		if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
			return fmt.Errorf("engine.%s must be an absolute world path without \"..\": %q", name, path)
		}
	}
	if strings.Contains(e.GlobalInclude, "..") {
		return fmt.Errorf("engine.global_include must not contain \"..\": %q", e.GlobalInclude)
	}
	if e.HeartBeatMS != 0 && (e.HeartBeatMS < 100 || e.HeartBeatMS > 60000) {
		return fmt.Errorf("engine.heartbeat_ms must be 0 or between 100 and 60000: %d", e.HeartBeatMS)
	}
	if e.CleanupMinutes < 0 || e.CleanupMinutes > 1440 {
		return fmt.Errorf("engine.cleanup_minutes must be between 0 and 1440: %d", e.CleanupMinutes)
	}
	if len(e.WritablePaths) > maxWritablePaths {
		return fmt.Errorf("engine.writable_paths has too many entries (max %d)", maxWritablePaths)
	}
	for _, p := range e.WritablePaths {
		if err := checkWritablePath(p); err != nil {
			return fmt.Errorf("engine.writable_paths: %w", err)
		}
	}
	return nil
}

// checkWritablePath 要求寫法已經是乾淨的絕對路徑，不能是根目錄，也不能與 /data、/log 重疊
// （那兩個本來就導向資料目錄）。
func checkWritablePath(p string) error {
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/" {
		return fmt.Errorf("must be a clean absolute path other than \"/\": %q", p)
	}
	for _, reserved := range []string{"/data", "/log"} {
		if p == reserved || strings.HasPrefix(p, reserved+"/") {
			return fmt.Errorf("%q is already handled by the data directory", p)
		}
	}
	return nil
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
	Engine          Engine                       `json:"engine,omitzero"`
	// Publish 是上傳世界同意併入的伺服器主機名稱；內建世界不需要
	Publish string `json:"publish,omitempty"`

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

	if err := m.Engine.validate(); err != nil {
		return Manifest{}, err
	}
	if need := m.Requires.DriverAPI; need < 0 || need > driver.APIVersion {
		return Manifest{}, fmt.Errorf("world requires driver_api %d, this driver provides %d", need, driver.APIVersion)
	}
	return m, nil
}
