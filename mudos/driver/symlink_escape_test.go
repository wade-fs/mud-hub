package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mudos/object"
)

// 回歸測試：世界目錄中的符號連結（例如由 Git 儲存庫夾帶）不得讓腳本存取目錄以外的檔案
func TestSymlinksCannotLeaveTheWorld(t *testing.T) {
	const secret = "OUTSIDE-SECRET"
	root := t.TempDir()
	world, data, common, outside := filepath.Join(root, "world"), filepath.Join(root, "data"), filepath.Join(root, "common"), filepath.Join(root, "outside")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	// 權限全部放行，只驗證路徑限制本身
	write(filepath.Join(world, "master.c"), "int valid_write(string p, object o, string f) { return 1; }\nint valid_read(string p, object o, string f) { return 1; }\n")
	write(filepath.Join(world, "real", "inside.txt"), "INSIDE")
	write(filepath.Join(outside, "secret.txt"), secret)
	write(filepath.Join(outside, "secret.o"), `{"stolen":"`+secret+`"}`)
	write(filepath.Join(outside, "secret.h"), `#define STOLEN "`+secret+`"`)
	write(filepath.Join(outside, "keep", "file.txt"), "KEEP")
	write(filepath.Join(world, "probe.c"), `
mixed stolen;
mixed read(string p) { return read_file(p); }
mixed bytes(string p) { return read_bytes(p); }
int size(string p) { return file_size(p); }
mixed list(string p) { return get_dir(p); }
mixed deep(string p) { return get_dir(p, 2); }
int put(string p) { return write_file(p, "CHANGED", 1); }
int putbytes(string p) { return write_bytes(p, 0, "CHANGED"); }
int copy(string a, string b) { return cp(a, b); }
int move(string a, string b) { return rename(a, b); }
int del(string p) { return rm(p); }
int md(string p) { return mkdir(p); }
int hard(string a, string b) { return link(a, b); }
int save(string p) { return save_object(p); }
mixed load(string p) { restore_object(p); return stolen; }
`)
	write(filepath.Join(world, "inc.c"), "#include \"/esc/secret.h\"\nstring get() { return STOLEN; }\n")
	// 夾帶的連結：指向目錄、指向檔案、絕對路徑，各層各一
	link("../outside", filepath.Join(world, "esc"))
	link("../outside/secret.txt", filepath.Join(world, "file.txt"))
	link(outside, filepath.Join(world, "abs"))
	link("../outside", filepath.Join(common, "cesc"))
	link("../outside", filepath.Join(data, "desc"))
	// 留在目錄內的相對連結必須照常運作
	link("real", filepath.Join(world, "alias"))

	d := New(DriverConfig{MudLibPath: world, CommonPath: common, DataPath: data, MasterFile: "master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()

	d.Exec(func() {
		probe, err := d.LoadObject("/probe.c")
		if err != nil {
			t.Fatal(err)
		}
		call := func(fn string, args ...string) string {
			var in []object.Object
			for _, a := range args {
				in = append(in, &object.String{Value: a})
			}
			r := d.CallFunction(probe, fn, in)
			if r == nil {
				return ""
			}
			return r.Inspect()
		}
		leak := func(fn string, args ...string) {
			t.Helper()
			if got := call(fn, args...); strings.Contains(got, secret) || strings.Contains(got, "secret.txt") {
				t.Errorf("%s%v leaked %q", fn, args, got)
			}
		}
		for _, p := range []string{"/file.txt", "/esc/secret.txt", "/abs/secret.txt", "/cesc/secret.txt", "/data/desc/secret.txt"} {
			leak("read", p)
			if got := call("bytes", p); got != "nil" {
				t.Errorf("read_bytes(%s) returned %q", p, got)
			}
			if got := call("size", p); got != "-1" {
				t.Errorf("size(%s) = %s", p, got)
			}
		}
		for _, p := range []string{"/esc", "/esc/", "/esc/*", "/abs/*.txt", "/cesc/", "/data/desc/*", "/"} {
			if p != "/" {
				leak("list", p)
			}
			leak("deep", p)
		}
		leak("load", "/esc/secret")
		leak("load", "/data/desc/secret")

		call("put", "/file.txt")
		call("put", "/esc/secret.txt")
		call("put", "/data/desc/secret.txt")
		call("putbytes", "/esc/secret.txt")
		call("put", "/esc/new.txt")
		call("save", "/esc/saved.o")
		call("save", "/data/desc/saved.o")
		call("md", "/esc/newdir")
		call("copy", "/real/inside.txt", "/esc/copied.txt")
		call("copy", "/esc/secret.txt", "/stolen.txt")
		leak("read", "/stolen.txt")
		call("move", "/esc/keep/file.txt", "/moved.txt")
		call("move", "/real/inside.txt", "/esc/movedout.txt")
		call("del", "/esc/keep/file.txt")
		call("hard", "/esc/secret.txt", "/hard.txt")
		leak("read", "/hard.txt")

		if obj, err := d.LoadObject("/inc.c"); err == nil {
			if got := d.CallFunction(obj, "get", nil); got != nil && strings.Contains(got.Inspect(), secret) {
				t.Errorf("#include through a link leaked the file")
			}
		}

		// 目錄內的連結照常可讀寫
		if got := call("bytes", "/alias/inside.txt"); got == "nil" {
			t.Error("read_bytes through an in-world link returned nothing")
		}
		if got := call("read", "/alias/inside.txt"); !strings.Contains(got, "INSIDE") {
			t.Errorf("in-world link: %q", got)
		}
		if got := call("list", "/alias/"); !strings.Contains(got, "inside.txt") {
			t.Errorf("in-world link listing: %q", got)
		}
		if got := call("put", "/alias/new.txt"); got != "1" {
			t.Errorf("write through in-world link: %s", got)
		}
		// 跨資料層與世界層的搬移仍可用
		if call("put", "/data/a.txt") != "1" || call("move", "/data/a.txt", "/real/b.txt") != "1" || !strings.Contains(call("read", "/real/b.txt"), "CHANGED") {
			t.Error("rename across /data and the world failed")
		}
	})

	// 目錄外的內容完全沒有變動
	for path, want := range map[string]string{"secret.txt": secret, "keep/file.txt": "KEEP"} {
		if got, _ := os.ReadFile(filepath.Join(outside, path)); string(got) != want {
			t.Errorf("outside %s = %q", path, got)
		}
	}
	entries, _ := os.ReadDir(outside)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 4 {
		t.Errorf("outside directory changed: %v", names)
	}
}
