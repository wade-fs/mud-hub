// Package repository 從 Git 儲存庫部署世界。
//
// 匯入的世界是受信任程式碼：它在伺服器程序內執行，沒有沙盒。這裡的規則只防止
// 儲存庫夾帶超出「一套世界原始碼」的東西，不代表內容經過安全檢查。
package repository

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"mudos/internal/manifest"
)

// Limits 是匯入上限
type Limits struct {
	Files      int
	FileBytes  int64
	TotalBytes int64
}

// DefaultLimits 需容納附帶圖片的世界（forgotten-space 約 111 MB）
var DefaultLimits = Limits{Files: 20_000, FileBytes: 20 << 20, TotalBytes: 500 << 20}

type entry struct {
	path string // 以 / 分隔的相對路徑
	mode fs.FileMode
	size int64
}

// ErrRules 表示內容不符合匯入規則
var ErrRules = errors.New("不符合匯入規則")

const maxReported = 10

func checkPath(p string) string {
	if !utf8.ValidString(p) || strings.ContainsRune(p, '\\') || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return "檔名含不允許的字元"
	}
	if path.Clean(p) != p || !filepath.IsLocal(filepath.FromSlash(p)) {
		return "路徑超出世界目錄"
	}
	for _, part := range strings.Split(p, "/") {
		if strings.EqualFold(part, ".git") {
			return "不得包含 .git"
		}
	}
	return ""
}

// runtimeData 回傳 p 是否為運行資料。資料目錄找不到檔案時會讀取世界目錄中的 data/，
// 因此世界附帶的存檔會被當成玩家資料。
func runtimeData(p string) bool {
	lower := strings.ToLower(p)
	if path.Base(lower) == ".gitkeep" {
		return false
	}
	if strings.HasPrefix(lower, "log/") || strings.HasPrefix(lower, "data/user/") || strings.HasPrefix(lower, "data/backup/") {
		return true
	}
	return strings.HasPrefix(lower, "data/") && strings.HasSuffix(lower, ".o")
}

func checkEntries(entries []entry, limits Limits) error {
	var problems []string
	report := func(p, why string) { problems = append(problems, fmt.Sprintf("%q: %s", p, why)) }
	var total int64
	for _, e := range entries {
		total += e.size
		switch {
		case e.mode&fs.ModeSymlink != 0:
			report(e.path, "不允許符號連結")
		case e.mode&fs.ModeIrregular != 0:
			report(e.path, "不允許子模組")
		case !e.mode.IsRegular():
			report(e.path, "不是一般檔案")
		case checkPath(e.path) != "":
			report(e.path, checkPath(e.path))
		case runtimeData(e.path):
			report(e.path, "運行資料不得放在世界原始碼中")
		case e.size > limits.FileBytes:
			report(e.path, fmt.Sprintf("超過單檔上限 %d 位元組", limits.FileBytes))
		}
	}
	if len(entries) > limits.Files {
		problems = append(problems, fmt.Sprintf("檔案數 %d 超過上限 %d", len(entries), limits.Files))
	}
	if total > limits.TotalBytes {
		problems = append(problems, fmt.Sprintf("總大小 %d 超過上限 %d 位元組", total, limits.TotalBytes))
	}
	if len(problems) == 0 {
		return nil
	}
	if extra := len(problems) - maxReported; extra > 0 {
		problems = append(problems[:maxReported], fmt.Sprintf("…另有 %d 項", extra))
	}
	return fmt.Errorf("%w:\n  %s", ErrRules, strings.Join(problems, "\n  "))
}

// checkManifest 要求新版 manifest，並驗證 Driver API 相容性
func checkManifest(dir string) (manifest.Manifest, error) {
	m, err := manifest.Load(dir, filepath.Base(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return m, fmt.Errorf("%w: 缺少 %s", ErrRules, manifest.FileName)
	}
	if err != nil {
		return m, err
	}
	if m.ManifestVersion < 1 {
		return m, fmt.Errorf("%w: 需要 manifest_version", ErrRules)
	}
	return m, nil
}

// CheckDir 檢查本機的世界目錄是否符合匯入規則
func CheckDir(dir string, limits Limits) (manifest.Manifest, error) {
	var entries []entry
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir // 開發中的工作目錄
			}
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		entries = append(entries, entry{path: filepath.ToSlash(rel), mode: info.Mode(), size: info.Size()})
		if len(entries) > limits.Files {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return manifest.Manifest{}, err
	}
	if err := checkEntries(entries, limits); err != nil {
		return manifest.Manifest{}, err
	}
	return checkManifest(dir)
}
