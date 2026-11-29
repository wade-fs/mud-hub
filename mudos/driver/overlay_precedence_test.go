package driver

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"mudos/object"
)

// 固定 docs/world-spec.md 描述的 Overlay 優先順序。修改行為時須同步更新該文件。
func TestOverlayPrecedenceAcrossAllReadPaths(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := t.TempDir()

	both := func(rel, world, common string) {
		writeTestFile(t, filepath.Join(worldDir, rel), world)
		writeTestFile(t, filepath.Join(commonDir, rel), common)
	}
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	both("text/who.txt", "world", "common")
	writeTestFile(t, filepath.Join(commonDir, "text", "only_common.txt"), "common-only")
	both("include/who.h", `#define SYS_WHO "world"`, `#define SYS_WHO "common"`)
	both("lib/local.h", `#define LOCAL_WHO "world"`, `#define LOCAL_WHO "common"`)
	both("lib/parent.c", `string inherited_who() { return "world"; }`, `string inherited_who() { return "common"; }`)
	// 覆寫以整個檔案為單位：World 的同名檔案不會與 Common 版本合併
	both("lib/whole.c", `int from_world() { return 1; }`, `int from_common() { return 1; }`)
	// 位於 Common 的檔案引入或繼承時，仍先查 World 層
	writeTestFile(t, filepath.Join(commonDir, "lib", "probe.c"), `
#include <who.h>
#include "local.h"
inherit "/lib/parent";

string sys_who() { return SYS_WHO; }
string local_who() { return LOCAL_WHO; }
string read_who() { return read_file("/text/who.txt"); }
string read_fallback() { return read_file("/text/only_common.txt"); }
mixed list_text() { return get_dir("/text/"); }
void put(string path, string s) { write_file(path, s, 1); }
string get(string path) { return read_file(path); }
`)
	// /data：資料目錄 → World → Common
	both("data/seed.txt", "world-seed", "common-seed")

	d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, DataPath: dataDir, MasterFile: "/master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	probe, err := d.LoadObject("/lib/probe.c")
	if err != nil {
		t.Fatal(err)
	}
	str := func(fn string, args ...string) string {
		var in []object.Object
		for _, a := range args {
			in = append(in, &object.String{Value: a})
		}
		if s, ok := d.CallFunction(probe, fn, in).(*object.String); ok {
			return s.Value
		}
		return ""
	}

	for fn, want := range map[string]string{
		"sys_who":       "world",       // #include <...>
		"local_who":     "world",       // #include "..."
		"inherited_who": "world",       // inherit
		"read_who":      "world",       // read_file
		"read_fallback": "common-only", // World 沒有時退回 Common
	} {
		if got := str(fn); got != want {
			t.Errorf("%s = %q, want %q", fn, got, want)
		}
	}

	arr, ok := d.CallFunction(probe, "list_text", nil).(*object.Array)
	if !ok {
		t.Fatal("get_dir did not return array")
	}
	var names []string
	for _, e := range arr.Elements {
		names = append(names, e.(*object.String).Value)
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != "only_common.txt,who.txt" {
		t.Errorf("get_dir merged = %q", got)
	}

	whole, err := d.LoadObject("/lib/whole.c")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := whole.Vars.Get("from_common"); ok {
		t.Error("common definitions leaked into overriding world file")
	}

	// 寫入只落在 Data / World，絕不改動 Common
	str("put", "/text/only_common.txt", "changed")
	if got := str("get", "/text/only_common.txt"); got != "changed" {
		t.Errorf("after write = %q", got)
	}
	if raw, _ := os.ReadFile(filepath.Join(commonDir, "text", "only_common.txt")); string(raw) != "common-only" {
		t.Errorf("common layer was modified: %q", raw)
	}

	if got := str("get", "/data/seed.txt"); got != "world-seed" {
		t.Errorf("/data fallback = %q, want world-seed", got)
	}
	str("put", "/data/seed.txt", "runtime")
	if got := str("get", "/data/seed.txt"); got != "runtime" {
		t.Errorf("/data after write = %q, want runtime", got)
	}
}

// 現行的不一致：#include 只查 World 與 Common，不查 DataPath / LogPath
func TestIncludeDoesNotConsultDataPath(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := t.TempDir()
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(dataDir, "gen.h"), `#define GEN 1`)
	writeTestFile(t, filepath.Join(worldDir, "cmds", "inc.c"), `
#include "/data/gen.h"
int gen() { return GEN; }
`)
	d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, DataPath: dataDir, MasterFile: "/master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	if _, err := d.ReadFile("/data/gen.h"); err != nil {
		t.Fatalf("read path should see DataPath: %v", err)
	}
	if _, err := d.LoadObject("/cmds/inc.c"); err == nil {
		t.Fatal("#include now consults DataPath; update docs/world-spec.md and this test")
	}
}
