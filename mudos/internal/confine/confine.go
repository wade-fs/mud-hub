// Package confine 存取由腳本或世界內容決定的路徑。
//
// 每個路徑由「管理者設定的根目錄」與「其下的相對路徑」組成，一律透過 os.Root 存取，
// 因此符號連結（例如由 Git 儲存庫夾帶）無法指向根目錄之外。os.Root 也拒絕所有
// 絕對路徑形式的連結；指向根目錄內的相對連結照常運作。根目錄本身可以是連結。
package confine

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

var errCrossRoot = errors.New("operation across roots is only supported for regular files")

// Path 是某個根目錄之下的位置
type Path struct {
	Base string // 管理者設定的目錄；空字串表示目前工作目錄
	Rel  string // 相對於 Base 的路徑
}

// New 建立 Path。rel 超出 Base 的字面路徑會被拒絕（連結則在存取時檢查）。
func New(base, rel string) (Path, error) {
	if base == "" {
		base = "."
	}
	clean := filepath.Clean(strings.TrimLeft(filepath.FromSlash(rel), string(filepath.Separator)))
	if clean != "." && !filepath.IsLocal(clean) {
		return Path{}, errors.New("chroot violation: " + rel)
	}
	return Path{Base: base, Rel: clean}, nil
}

// String 回傳字面上的完整路徑，僅供記錄與比較，不得用來開啟檔案
func (p Path) String() string { return filepath.Join(p.Base, p.Rel) }

func with[T any](p Path, fn func(*os.Root) (T, error)) (T, error) {
	root, err := os.OpenRoot(p.Base)
	if err != nil {
		var zero T
		return zero, err
	}
	defer root.Close() // 已開啟的檔案不受影響
	return fn(root)
}

func do(p Path, fn func(*os.Root) error) error {
	_, err := with(p, func(r *os.Root) (struct{}, error) { return struct{}{}, fn(r) })
	return err
}

func (p Path) Stat() (fs.FileInfo, error) {
	return with(p, func(r *os.Root) (fs.FileInfo, error) { return r.Stat(p.Rel) })
}

func (p Path) ReadFile() ([]byte, error) {
	return with(p, func(r *os.Root) ([]byte, error) { return r.ReadFile(p.Rel) })
}

func (p Path) Open() (*os.File, error) {
	return with(p, func(r *os.Root) (*os.File, error) { return r.Open(p.Rel) })
}

// ReadDir 回傳依名稱排序的目錄內容
func (p Path) ReadDir() ([]fs.DirEntry, error) {
	f, err := p.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

// Walk 走訪 p 之下的所有項目，rel 為相對於 p 的路徑。不會進入連結指向的目錄。
func (p Path) Walk(fn func(rel string, entry fs.DirEntry)) error {
	start := filepath.ToSlash(p.Rel)
	return do(p, func(r *os.Root) error {
		return fs.WalkDir(r.FS(), start, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && name != start {
				rel := name
				if start != "." {
					rel = strings.TrimPrefix(name, start+"/")
				}
				fn(rel, entry)
			}
			return nil
		})
	})
}

// Glob 以 p.Rel 為樣式比對根目錄之下的項目
func (p Path) Glob() ([]Path, error) {
	return with(p, func(r *os.Root) ([]Path, error) {
		names, err := fs.Glob(r.FS(), filepath.ToSlash(p.Rel))
		if err != nil {
			return nil, err
		}
		out := make([]Path, len(names))
		for i, name := range names {
			out[i] = Path{Base: p.Base, Rel: filepath.FromSlash(name)}
		}
		return out, nil
	})
}

// makeParent 建立根目錄（管理者設定，可能尚不存在）與 p 的上層目錄
func (p Path) makeParent() error {
	if err := os.MkdirAll(p.Base, 0o755); err != nil {
		return err
	}
	return do(p, func(r *os.Root) error { return r.MkdirAll(filepath.Dir(p.Rel), 0o755) })
}

// OpenFile 開啟檔案，必要時建立上層目錄
func (p Path) OpenFile(flag int, perm fs.FileMode) (*os.File, error) {
	if err := p.makeParent(); err != nil {
		return nil, err
	}
	return with(p, func(r *os.Root) (*os.File, error) { return r.OpenFile(p.Rel, flag, perm) })
}

// WriteFile 寫入檔案，必要時建立上層目錄
func (p Path) WriteFile(data []byte, perm fs.FileMode) error {
	if err := p.makeParent(); err != nil {
		return err
	}
	return do(p, func(r *os.Root) error { return r.WriteFile(p.Rel, data, perm) })
}

func (p Path) MkdirAll() error {
	if err := os.MkdirAll(p.Base, 0o755); err != nil {
		return err
	}
	return do(p, func(r *os.Root) error { return r.MkdirAll(p.Rel, 0o755) })
}

// Remove 移除檔案或空目錄；路徑本身是連結時移除連結
func (p Path) Remove() error {
	return do(p, func(r *os.Root) error { return r.Remove(p.Rel) })
}

// Rename 搬移到 to。跨根目錄時只支援一般檔案（複製後刪除）。
func (p Path) Rename(to Path) error {
	if p.Base == to.Base {
		if err := to.makeParent(); err != nil {
			return err
		}
		return do(p, func(r *os.Root) error { return r.Rename(p.Rel, to.Rel) })
	}
	info, err := with(p, func(r *os.Root) (fs.FileInfo, error) { return r.Lstat(p.Rel) })
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errCrossRoot
	}
	data, err := p.ReadFile()
	if err != nil {
		return err
	}
	if err := to.WriteFile(data, info.Mode().Perm()); err != nil {
		return err
	}
	return p.Remove()
}

// Link 建立硬連結。僅支援同一根目錄。
func (p Path) Link(to Path) error {
	if p.Base != to.Base {
		return errCrossRoot
	}
	return do(p, func(r *os.Root) error { return r.Link(p.Rel, to.Rel) })
}

// ServeFile 提供 base/dir 之下的靜態檔案。dir 本身也受限於 base（它可能是世界夾帶的連結）。
// 目錄只提供其 index.html，不列出內容。找不到或不允許時回傳 false，且未寫入任何回應。
func ServeFile(w http.ResponseWriter, r *http.Request, base, dir, request string) bool {
	if base == "" {
		base = "."
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer root.Close()
	if dir != "" && dir != "." {
		sub, err := root.OpenRoot(dir)
		if err != nil {
			return false
		}
		defer sub.Close()
		root = sub
	}
	name := strings.TrimPrefix(path.Clean("/"+request), "/")
	if name == "" {
		name = "."
	}
	info, err := root.Stat(name)
	if err != nil {
		return false
	}
	if info.IsDir() {
		name = path.Join(name, "index.html")
		if info, err = root.Stat(name); err != nil {
			return false
		}
	}
	if !info.Mode().IsRegular() { // 具名管線等會讓開啟永久阻塞
		return false
	}
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	return true
}
