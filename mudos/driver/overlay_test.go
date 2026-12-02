package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mudos/object"
)

func setupOverlayDirs(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	commonDir := filepath.Join(root, "common")
	worldDir := filepath.Join(root, "world")

	for _, dir := range []string{
		filepath.Join(commonDir, "include"),
		filepath.Join(commonDir, "std"),
		filepath.Join(commonDir, "cmds", "admin"),
		filepath.Join(worldDir, "include"),
		filepath.Join(worldDir, "cmds"),
		filepath.Join(worldDir, "rooms"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return worldDir, commonDir
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir parent for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestOverlayReadAndOverride(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)

	writeTestFile(t, filepath.Join(commonDir, "include", "config.h"), "#define MASTER_FILE \"/master.c\"\n#define LAYER \"common\"\n")
	writeTestFile(t, filepath.Join(commonDir, "std", "base.c"), "string query_layer() { return \"common\"; }\n")
	writeTestFile(t, filepath.Join(worldDir, "std", "override.c"), "string query_layer() { return \"world\"; }\n")
	writeTestFile(t, filepath.Join(commonDir, "std", "override.c"), "string query_layer() { return \"common_shadowed\"; }\n")

	d := New(DriverConfig{
		MudLibPath: worldDir,
		CommonPath: commonDir,
	})

	if master := d.DiscoverMasterFile(); master != "/master.c" {
		t.Fatalf("expected DiscoverMasterFile=/master.c, got %q", master)
	}

	content, err := d.ReadFile("/std/base")
	if err != nil || !strings.Contains(string(content), `"common"`) {
		t.Fatalf("expected fallback to common /std/base.c, got content=%q err=%v", string(content), err)
	}

	overrideContent, err := d.ReadFile("/std/override")
	if err != nil || !strings.Contains(string(overrideContent), `"world"`) {
		t.Fatalf("expected world override to shadow common, got content=%q err=%v", string(overrideContent), err)
	}
}

func TestOverlayChrootAndWritePinning(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	secretInCommon := filepath.Join(commonDir, "secret.txt")
	writeTestFile(t, secretInCommon, "untouched")

	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "tester.c"), `
int test_writes() {
    write_file("/data/out.txt", "world_only\n", 1);
    cp("/secret.txt", "/data/copied_secret.txt");
    rm("/secret.txt");
    return 1;
}
`)

	d := New(DriverConfig{
		MudLibPath: worldDir,
		CommonPath: commonDir,
		MasterFile: "/master.c",
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()

	// Chroot traversal without leading "/" must fail
	if _, err := d.ResolveWritePath("../common/secret.txt"); err == nil {
		t.Fatalf("expected chroot violation for ../common/secret.txt")
	}
	if _, err := d.ReadFile("../common/secret.txt"); err == nil {
		t.Fatalf("expected chroot violation on ReadFile traversal")
	}
	// Leading "/../" clamps at virtual root inside worldDir, never touching commonDir
	clampedPath, err := d.ResolveWritePath("/../common/secret.txt")
	if err != nil || !isWithinBase(worldDir, clampedPath.String()) {
		t.Fatalf("expected /../common/secret.txt to clamp inside worldDir, got %q err=%v", clampedPath, err)
	}

	tester, err := d.LoadObject("/cmds/tester.c")
	if err != nil {
		t.Fatalf("load /cmds/tester.c: %v", err)
	}
	d.CallFunction(tester, "test_writes", nil)

	// Verify world data was written, while common remains completely untouched
	outData, err := os.ReadFile(filepath.Join(worldDir, "data", "out.txt"))
	if err != nil || string(outData) != "world_only\n" {
		t.Fatalf("expected worldDir/data/out.txt written, got %q err=%v", string(outData), err)
	}
	copied, err := os.ReadFile(filepath.Join(worldDir, "data", "copied_secret.txt"))
	if err != nil || string(copied) != "untouched" {
		t.Fatalf("expected cp from common to world data, got %q err=%v", string(copied), err)
	}
	commonData, err := os.ReadFile(secretInCommon)
	if err != nil || string(commonData) != "untouched" {
		t.Fatalf("common/secret.txt must remain untouched after rm(), got %q err=%v", string(commonData), err)
	}
}

func TestOverlayGetDirAndStat(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)

	writeTestFile(t, filepath.Join(commonDir, "cmds", "cmd_look.c"), "// common look\n")
	writeTestFile(t, filepath.Join(commonDir, "cmds", "cmd_say.c"), "// common say\n")
	writeTestFile(t, filepath.Join(commonDir, "cmds", "admin", "cmd_shutdown.c"), "// common admin\n")
	writeTestFile(t, filepath.Join(worldDir, "cmds", "cmd_look.c"), "// world custom look (longer)\n")
	writeTestFile(t, filepath.Join(worldDir, "cmds", "cmd_world.c"), "// world only\n")

	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "inspect.c"), `
mixed list_flat() { return get_dir("/cmds/"); }
mixed list_glob() { return get_dir("/cmds/cmd_*.c"); }
mixed list_rec()  { return get_dir("/cmds/", 1); }
int size_look()   { return file_size("/cmds/cmd_look.c"); }
int size_say()    { return file_size("/cmds/cmd_say.c"); }
mixed stat_say()  { return stat("/cmds/cmd_say.c"); }
`)

	d := New(DriverConfig{
		MudLibPath: worldDir,
		CommonPath: commonDir,
		MasterFile: "/master.c",
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()

	insp, err := d.LoadObject("/cmds/inspect.c")
	if err != nil {
		t.Fatalf("load inspect.c: %v", err)
	}

	flat := d.CallFunction(insp, "list_flat", nil).(*object.Array)
	var names []string
	for _, el := range flat.Elements {
		names = append(names, el.(*object.String).Value)
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"admin/", "cmd_look.c", "cmd_say.c", "cmd_world.c"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("flat get_dir missing %q in %q", want, joined)
		}
	}
	if strings.Count(joined, "cmd_look.c") != 1 {
		t.Fatalf("expected deduplicated cmd_look.c in %q", joined)
	}

	glob := d.CallFunction(insp, "list_glob", nil).(*object.Array)
	if len(glob.Elements) != 3 {
		t.Fatalf("expected 3 glob matches (cmd_look, cmd_say, cmd_world), got %d", len(glob.Elements))
	}

	rec := d.CallFunction(insp, "list_rec", nil).(*object.Array)
	var recNames []string
	for _, el := range rec.Elements {
		recNames = append(recNames, el.(*object.String).Value)
	}
	if !strings.Contains(strings.Join(recNames, ","), "admin/cmd_shutdown.c") {
		t.Fatalf("expected recursive get_dir to include admin/cmd_shutdown.c, got %v", recNames)
	}

	szLook := d.CallFunction(insp, "size_look", nil).(*object.Integer).Value
	if szLook != int64(len("// world custom look (longer)\n")) {
		t.Fatalf("expected overridden world size, got %d", szLook)
	}
	szSay := d.CallFunction(insp, "size_say", nil).(*object.Integer).Value
	if szSay != int64(len("// common say\n")) {
		t.Fatalf("expected common fallback size, got %d", szSay)
	}
	stSay, ok := d.CallFunction(insp, "stat_say", nil).(*object.Array)
	if !ok || len(stSay.Elements) != 3 {
		t.Fatalf("expected stat() on common fallback to return 3-element array, got %#v", stSay)
	}
}

func TestCompileObjectVirtualFactory(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)

	writeTestFile(t, filepath.Join(commonDir, "std", "json_room.c"), `
string room_title;
void set_title(string t) { room_title = t; }
string query_title() { return room_title; }
string my_name() { return object_name(this_object()); }
string my_base() { return base_name(this_object()); }
`)
	writeTestFile(t, filepath.Join(worldDir, "rooms", "virtual_hall.json"), `{"title":"星門大廳"}`)
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
object compile_object(string path) {
    string json_path = path + ".json";
    if (file_size(json_path) > 0) {
        string raw = read_file(json_path);
        mapping data = json_decode(raw);
        object r = clone_object("/std/json_room.c");
        if (r && mapp(data)) {
            r->set_title(data["title"]);
            return r;
        }
    }
    return 0;
}
void create() {}
`)

	d := New(DriverConfig{
		MudLibPath: worldDir,
		CommonPath: commonDir,
		MasterFile: "/master.c",
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()

	room, err := d.LoadObject("/rooms/virtual_hall")
	if err != nil {
		t.Fatalf("LoadObject virtual room: %v", err)
	}

	title := d.CallFunction(room, "query_title", nil).(*object.String).Value
	if title != "星門大廳" {
		t.Fatalf("expected virtual room title '星門大廳', got %q", title)
	}
	objName := d.CallFunction(room, "my_name", nil).(*object.String).Value
	baseName := d.CallFunction(room, "my_base", nil).(*object.String).Value
	if objName != "/rooms/virtual_hall.c" || baseName != "/rooms/virtual_hall.c" {
		t.Fatalf("expected virtual object filename /rooms/virtual_hall.c, got objName=%q baseName=%q", objName, baseName)
	}
	if found := d.FindObject("/rooms/virtual_hall"); found != room {
		t.Fatalf("expected FindObject to locate virtual room")
	}

	d.DestructObject(room)
	if found := d.FindObject("/rooms/virtual_hall"); found != nil {
		t.Fatalf("expected DestructObject to clear virtual room from ObjectTable")
	}
}

// 唯讀的世界目錄：writable_paths 內的寫入改存到資料目錄，讀取先看到寫入後的內容。
func TestWritablePathsRedirectToDataDir(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := t.TempDir()
	seed := filepath.Join(worldDir, "adm", "etc")
	if err := os.MkdirAll(seed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "banned_ip"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := New(DriverConfig{
		MudLibPath: worldDir, CommonPath: commonDir, DataPath: dataDir, MasterFile: "/master.c",
		WritablePaths: []string{"/adm/etc"}, ReadOnlyCode: true,
	})

	inData := func(p string) bool {
		got, err := d.ResolveWritePath(p)
		return err == nil && isWithinBase(filepath.Join(dataDir, "_world"), got.String())
	}
	if !inData("/adm/etc/banned_ip") || !inData("/adm/etc/sub/deep") {
		t.Fatal("writes under a writable path must land in the data directory")
	}
	// 名稱只是前綴相同、或不在清單內：照舊（ReadOnlyCode 下直接拒絕）
	for _, p := range []string{"/adm/etcetera/x", "/adm/other/x", "/cmds/x", "/adm"} {
		if _, err := d.ResolveWritePath(p); err == nil {
			t.Errorf("%s must stay read-only", p)
		}
	}
	// 用 .. 繞回清單之外，或逃出根目錄，都不能寫到世界目錄或資料目錄之外
	for _, p := range []string{"/adm/etc/../../cmds/x", "/adm/etc/../../../x", "/adm/etc/../other"} {
		if got, err := d.ResolveWritePath(p); err == nil && !isWithinBase(filepath.Join(dataDir, "_world"), got.String()) {
			t.Errorf("%s escaped to %s", p, got)
		}
	}

	// 讀取：寫入前看到世界目錄原有的檔案，寫入後看到新的內容
	if b, err := d.ReadExactFile("/adm/etc/banned_ip"); err != nil || string(b) != "seed\n" {
		t.Fatalf("seed not readable: %q %v", b, err)
	}
	w, err := d.ResolveWritePath("/adm/etc/banned_ip")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteFile([]byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if b, err := d.ReadExactFile("/adm/etc/banned_ip"); err != nil || string(b) != "changed\n" {
		t.Fatalf("overlay not preferred: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(seed, "banned_ip")); string(b) != "seed\n" {
		t.Fatal("the world directory must not be modified")
	}
}

// 從 LPC 走完整條路：唯讀的世界目錄裡，writable_paths 內的 write_file/read_file/file_size/rm 可用，
// 其他路徑照樣被擋，世界目錄原有的檔案不被動到。
func TestWritablePathsThroughEfuns(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := t.TempDir()
	writeTestFile(t, filepath.Join(worldDir, "adm", "etc", "seed"), "seed\n")
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "tester.c"), `
mixed run() {
    mixed r = ({});
    r += ({ write_file("/adm/etc/banned_ip", "1.2.3.4\n") });
    r += ({ write_file("/adm/etc/seed", "overwritten\n", 1) });
    r += ({ write_file("/cmds/evil.c", "int x;\n") });
    r += ({ write_file("/adm/other", "x") });
    r += ({ read_file("/adm/etc/banned_ip") });
    r += ({ read_file("/adm/etc/seed") });
    r += ({ file_size("/adm/etc/banned_ip") });
    r += ({ sizeof(get_dir("/adm/etc/")) });
    r += ({ rm("/adm/etc/banned_ip") });
    r += ({ file_size("/adm/etc/banned_ip") });
    return r;
}
`)
	d := New(DriverConfig{
		MudLibPath: worldDir, CommonPath: commonDir, DataPath: dataDir, MasterFile: "/master.c",
		WritablePaths: []string{"/adm/etc"}, ReadOnlyCode: true,
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()
	tester, err := d.LoadObject("/cmds/tester.c")
	if err != nil {
		t.Fatalf("load tester: %v", err)
	}
	res := d.CallFunction(tester, "run", nil)
	arr, ok := res.(*object.Array)
	if !ok || len(arr.Elements) != 10 {
		t.Fatalf("unexpected result: %v", res)
	}
	want := []string{"1", "1", "0", "0", "\"1.2.3.4\n\"", "\"overwritten\n\"", "8", "2", "1", "-1"}
	for i, w := range want {
		if got := arr.Elements[i].Inspect(); got != w {
			t.Errorf("step %d: got %q want %q", i, got, w)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(worldDir, "adm", "etc", "seed")); string(b) != "seed\n" {
		t.Errorf("world file modified: %q", b)
	}
	if _, err := os.Stat(filepath.Join(worldDir, "cmds", "evil.c")); err == nil {
		t.Error("code directory was written")
	}
}

// /log 下的記錄檔達到上限就換新檔，舊的留成 .1，磁碟用量有上限。
func TestLogFilesAreRotated(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := t.TempDir()
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "tester.c"), `
void spam(int n) { for (int i = 0; i < n; i++) write_file("/log/test/spam", "0123456789\n"); }
void other() { write_file("/data/notalog", "0123456789\n"); }
`)
	d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, DataPath: dataDir, MasterFile: "/master.c", LogMaxBytes: 100})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()
	tester, err := d.LoadObject("/cmds/tester.c")
	if err != nil {
		t.Fatal(err)
	}
	d.CallFunction(tester, "spam", []object.Object{&object.Integer{Value: 25}})

	logDir := filepath.Join(dataDir, "log", "test")
	cur, err1 := os.Stat(filepath.Join(logDir, "spam"))
	old, err2 := os.Stat(filepath.Join(logDir, "spam.1"))
	if err1 != nil || err2 != nil {
		t.Fatalf("expected spam and spam.1: %v %v", err1, err2)
	}
	if cur.Size() > 110 || old.Size() > 110 {
		t.Errorf("log files grew past the limit: current=%d backup=%d", cur.Size(), old.Size())
	}
	if ents, _ := os.ReadDir(logDir); len(ents) != 2 {
		t.Errorf("only one backup should be kept, found %d files", len(ents))
	}
}

// 舊版相容：mudos_compat 開啟時，比對成功的 %* 也算進回傳值；預設維持只算有接收變數的轉換。
func TestMudOSCompatSscanfIsOptIn(t *testing.T) {
	run := func(flag bool) []string {
		worldDir, commonDir := setupOverlayDirs(t)
		writeTestFile(t, filepath.Join(commonDir, "master.c"), "void create() {}\n")
		writeTestFile(t, filepath.Join(commonDir, "cmds", "tester.c"), `
mixed run() {
    int v;
    return ({ sscanf("/data/x", "/data/%*s"), sscanf("/etc/x", "/data/%*s"),
              sscanf("prefix#123", "%*s#%d", v), sscanf("12", "%d", v) });
}
`)
		d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, MasterFile: "/master.c", MudOSCompat: flag})
		if err := d.Start(); err != nil {
			t.Fatal(err)
		}
		defer d.Stop()
		tester, err := d.LoadObject("/cmds/tester.c")
		if err != nil {
			t.Fatal(err)
		}
		arr, ok := d.CallFunction(tester, "run", nil).(*object.Array)
		if !ok {
			t.Fatal("run() did not return an array")
		}
		var out []string
		for _, e := range arr.Elements {
			out = append(out, e.Inspect())
		}
		return out
	}
	if got := strings.Join(run(false), ","); got != "0,0,1,1" {
		t.Errorf("default semantics changed: %s", got)
	}
	if got := strings.Join(run(true), ","); got != "1,0,2,1" {
		t.Errorf("legacy semantics: %s", got)
	}
}

// mudos_compat：explode 略過開頭的分隔符號；預設維持原樣。
func TestMudOSCompatExplodeIsOptIn(t *testing.T) {
	run := func(flag bool) string {
		worldDir, commonDir := setupOverlayDirs(t)
		writeTestFile(t, filepath.Join(commonDir, "master.c"), "void create() {}\n")
		writeTestFile(t, filepath.Join(commonDir, "cmds", "tester.c"), `
mixed run() { return ({ sizeof(explode("/adm/x", "/")), explode("/adm/x", "/")[0], sizeof(explode("a/b", "/")), sizeof(explode("///", "/")), file_name(this_object()), base_name(this_object()) }); }
`)
		d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, MasterFile: "/master.c", MudOSCompat: flag})
		if err := d.Start(); err != nil {
			t.Fatal(err)
		}
		defer d.Stop()
		tester, _ := d.LoadObject("/cmds/tester.c")
		arr, ok := d.CallFunction(tester, "run", nil).(*object.Array)
		if !ok {
			t.Fatal("run() did not return an array")
		}
		var out []string
		for _, e := range arr.Elements {
			out = append(out, e.Inspect())
		}
		return strings.Join(out, ",")
	}
	if got := run(false); got != `3,"",2,4,"/cmds/tester.c","/cmds/tester.c"` {
		t.Errorf("default explode changed: %s", got)
	}
	if got := run(true); got != `2,"adm",2,0,"/cmds/tester","/cmds/tester"` {
		t.Errorf("mudos_compat explode: %s", got)
	}
}

// mudos_compat 的 uid/euid：uid 來自 master 的 creator_file()，euid 要 seteuid()，
// seteuid 受 valid_seteuid 管，export_uid 把 euid 交給別的物件。
func TestMudOSCompatUIDModel(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
string creator_file(string file) {
    if (file == "/cmds/boss") return "Root";
    if (file == "/cmds/clerk") return "clerk";
    return "nobody";
}
int valid_seteuid(object ob, string uid) { return uid == getuid(ob) || getuid(ob) == "Root"; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "boss.c"), `
mixed run(object other) {
    mixed r = ({ getuid(), geteuid() });
    r += ({ seteuid("Root") });
    r += ({ seteuid("stranger") });
    r += ({ geteuid() });
    r += ({ export_uid(other), getuid(other) });
    return r;
}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "clerk.c"), `
mixed run() { return ({ getuid(), seteuid("Root"), geteuid(), seteuid(getuid()), geteuid(), seteuid(0), geteuid() }); }
mixed exporter(object o) { return ({ export_uid(o) }); }
`)
	d := New(DriverConfig{MudLibPath: worldDir, CommonPath: commonDir, MasterFile: "/master.c", MudOSCompat: true})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	boss, err1 := d.LoadObject("/cmds/boss.c")
	clerk, err2 := d.LoadObject("/cmds/clerk.c")
	if err1 != nil || err2 != nil {
		t.Fatalf("load: %v %v", err1, err2)
	}
	inspect := func(o object.Object) string {
		arr, ok := o.(*object.Array)
		if !ok {
			t.Fatalf("not an array: %v", o)
		}
		var out []string
		for _, e := range arr.Elements {
			out = append(out, e.Inspect())
		}
		return strings.Join(out, ",")
	}
	// clerk 不是 root：只能成為自己；euid 一開始是 0
	if got := inspect(d.CallFunction(clerk, "run", nil)); got != `"clerk",0,0,1,"clerk",1,0` {
		t.Errorf("clerk: %s", got)
	}
	// boss 的 uid 是 Root：什麼都可以成為；export_uid 把 euid 交給 clerk
	if got := inspect(d.CallFunction(boss, "run", []object.Object{clerk})); got != `"Root",0,1,1,"stranger",1,"stranger"` {
		t.Errorf("boss: %s", got)
	}
	// 沒有 euid 的物件不能 export_uid
	if got := inspect(d.CallFunction(clerk, "exporter", []object.Object{boss})); got != `0` {
		t.Errorf("export without euid: %s", got)
	}
}
