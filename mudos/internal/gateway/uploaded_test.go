package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/internal/worldstore"
	"mudos/object"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

type uploadedSetup struct {
	cfg   Config
	store *worldstore.Store
}

func newUploadedSetup(t *testing.T) uploadedSetup {
	t.Helper()
	worldsDir, commonDir, dataDir := setupTestWorlds(t)
	root := filepath.Join(dataDir, "worlds")
	return uploadedSetup{
		cfg:   Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir, UploadedDir: root},
		store: worldstore.New(root),
	}
}

// install 放入一個上傳世界並回傳它的清單項目（尚未寫入清單）
func (s uploadedSetup) install(t *testing.T, id string, files map[string]string) worldstore.Entry {
	t.Helper()
	dir := filepath.Join(s.cfg.UploadedDir, id, testCommit)
	if _, ok := files["manifest.json"]; !ok {
		writeFile(t, filepath.Join(dir, "manifest.json"),
			fmt.Sprintf(`{"manifest_version":1,"world_id":%q,"version":"1.0.0","name":%q}`, id, id))
	}
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return worldstore.Entry{WorldID: id, Author: "owner", URL: "https://example.com/w.git", Ref: "refs/heads/main", Commit: testCommit}
}

func (s uploadedSetup) save(t *testing.T, entries ...worldstore.Entry) {
	t.Helper()
	if err := s.store.Save(entries); err != nil {
		t.Fatal(err)
	}
}

func (s uploadedSetup) load(t *testing.T) *Registry {
	t.Helper()
	reg, err := LoadWorlds(s.cfg)
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	t.Cleanup(reg.StopAll)
	return reg
}

func worldIDs(reg *Registry) string {
	var ids []string
	for _, w := range reg.List() {
		ids = append(ids, w.WorldID)
	}
	return strings.Join(ids, ",")
}

func (s uploadedSetup) entry(t *testing.T, id string) worldstore.Entry {
	t.Helper()
	entries, err := s.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.WorldID == id {
			return e
		}
	}
	t.Fatalf("no entry %s", id)
	return worldstore.Entry{}
}

func TestUploadedWorldsLoadBesideBuiltinsAndSurviveRestart(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "gamma", map[string]string{"web/theme/theme.css": "body{}"}))
	for round := 1; round <= 2; round++ {
		reg := s.load(t)
		mux := http.NewServeMux()
		RegisterHTTPHandlers(mux, reg, "")
		server := httptest.NewServer(mux)
		res, err := http.Get(server.URL + "/api/worlds")
		if err != nil {
			t.Fatal(err)
		}
		var list []WorldInfo
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if len(list) != 3 || list[2].WorldID != "gamma" || !list[2].HasTheme {
			t.Fatalf("round %d: %+v", round, list)
		}
		server.Close()
		reg.StopAll()
	}
	if _, _, found, _ := s.store.Starting(); found {
		t.Error("start marker left behind")
	}
}

func TestUploadedWorldCodeIsReadOnly(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "gamma", map[string]string{
		"keep.c": "// original",
		"probe.c": `
int write_code() { return write_file("/added.c", "x"); }
int overwrite_code() { return write_file("/keep.c", "x", 1); }
int remove_code() { return rm("/keep.c"); }
int move_code() { return rename("/keep.c", "/data/stolen.c"); }
int make_dir() { return mkdir("/newdir"); }
int write_data() { return write_file("/data/note.txt", "ok"); }
`,
		"broken.c": "int f( {{{ ;;; )",
	}))
	reg := s.load(t)
	rt, ok := reg.Get("gamma")
	if !ok {
		t.Fatal("gamma not loaded")
	}
	drv := rt.Driver()
	code := filepath.Join(s.cfg.UploadedDir, "gamma", testCommit)
	cwd, _ := os.Getwd()
	drv.Exec(func() {
		probe, err := drv.LoadObject("/probe.c")
		if err != nil {
			t.Fatal(err)
		}
		call := func(name string) string { return fmt.Sprint(inspect(drv.CallFunction(probe, name, nil))) }
		for _, name := range []string{"write_code", "overwrite_code", "remove_code", "move_code", "make_dir"} {
			if got := call(name); got != "0" {
				t.Errorf("%s = %s, want 0", name, got)
			}
		}
		if got := call("write_data"); got != "1" {
			t.Errorf("write_data = %s, want 1", got)
		}
		_, _ = drv.LoadObject("/broken.c")
	})
	if data, err := os.ReadFile(filepath.Join(code, "keep.c")); err != nil || string(data) != "// original" {
		t.Errorf("code changed: %q %v", data, err)
	}
	for _, p := range []string{filepath.Join(code, "added.c"), filepath.Join(code, "newdir"), filepath.Join(code, "data"), filepath.Join(cwd, "debug_broken.c.txt")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s should not exist", p)
		}
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "gamma", "note.txt")); err != nil {
		t.Errorf("data write: %v", err)
	}
	for _, p := range []string{"/x.c", "/std/x.c"} {
		if _, err := drv.ResolveWritePath(p); err == nil {
			t.Errorf("ResolveWritePath(%s) allowed", p)
		}
	}
}

func inspect(o object.Object) any {
	if o == nil {
		return nil
	}
	return o.Inspect()
}

func TestBadUploadedEntriesDoNotAffectOthers(t *testing.T) {
	s := newUploadedSetup(t)
	good := s.install(t, "good", nil)
	badID, badCommit, upper, missing := good, good, good, good
	badID.WorldID = "../alpha"
	badCommit.WorldID, badCommit.Commit = "traversal", "../../good/"+testCommit
	upper.WorldID, upper.Commit = "upper", strings.ToUpper(testCommit)
	missing.WorldID = "missing"
	mismatch := s.install(t, "mismatch", map[string]string{"manifest.json": `{"manifest_version":1,"world_id":"other","version":"1.0.0","name":"x"}`})
	legacy := s.install(t, "legacy", map[string]string{"manifest.json": `{"world_id":"legacy"}`})
	broken := s.install(t, "broken", map[string]string{"master.c": `inherit "/std/does_not_exist.c";`})
	linked := s.install(t, "linked", nil)
	linkDir := filepath.Join(s.cfg.UploadedDir, "linked", testCommit)
	if err := os.RemoveAll(linkDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(s.cfg.UploadedDir, "good", testCommit), linkDir); err != nil {
		t.Skip("symlinks not supported")
	}
	s.install(t, "unlisted", nil) // 目錄存在但清單沒有
	s.save(t, badID, badCommit, upper, missing, mismatch, legacy, broken, linked, good)
	if got := worldIDs(s.load(t)); got != "alpha,beta,good" {
		t.Fatalf("worlds = %s", got)
	}
}

func TestCorruptRegistryKeepsBuiltins(t *testing.T) {
	s := newUploadedSetup(t)
	writeFile(t, filepath.Join(s.cfg.UploadedDir, "registry.json"), "{")
	if got := worldIDs(s.load(t)); got != "alpha,beta" {
		t.Fatalf("worlds = %s", got)
	}
}

func TestUploadedWorldCannotTakeABuiltinID(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "alpha", map[string]string{"manifest.json": `{"manifest_version":1,"world_id":"alpha","version":"1.0.0","name":"impostor"}`}))
	reg := s.load(t)
	if got := worldIDs(reg); got != "alpha,beta" || reg.List()[0].Name != "Alpha World" {
		t.Fatalf("worlds = %s %q", got, reg.List()[0].Name)
	}
}

func TestInterruptedStartDisablesThatWorld(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "crashy", nil), s.install(t, "fine", nil))
	if err := s.store.SetStarting("crashy", testCommit); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		reg := s.load(t)
		if got := worldIDs(reg); got != "alpha,beta,fine" {
			t.Fatalf("round %d: worlds = %s", round, got)
		}
		reg.StopAll()
	}
	if e := s.entry(t, "crashy"); !e.Disabled || e.DisabledReason == "" || e.FailedCommit != testCommit {
		t.Errorf("entry = %+v", e)
	}
	if _, _, found, _ := s.store.Starting(); found {
		t.Error("marker not cleared")
	}
}

func TestInterruptedStartOfANewVersionKeepsTheRegisteredOne(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "steady", nil))
	if err := s.store.SetStarting("steady", strings.Repeat("f", 40)); err != nil {
		t.Fatal(err)
	}
	if got := worldIDs(s.load(t)); got != "alpha,beta,steady" {
		t.Fatalf("worlds = %s", got)
	}
	if e := s.entry(t, "steady"); e.Disabled || e.FailedCommit != strings.Repeat("f", 40) {
		t.Errorf("disabled: %+v", e)
	}
	if _, _, found, _ := s.store.Starting(); found {
		t.Error("marker not cleared")
	}
}

func TestInterruptedFirstPublishSetsItsDataAside(t *testing.T) {
	s := newUploadedSetup(t)
	writeFile(t, filepath.Join(s.cfg.DataDir, "newone", "system.o"), "partial")
	writeFile(t, filepath.Join(s.cfg.DataDir, "ran", ".world.json"), "{}")
	for _, id := range []string{"newone", "ran"} {
		if err := s.store.SetStarting(id, testCommit); err != nil {
			t.Fatal(err)
		}
		s.load(t).StopAll()
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "newone")); !os.IsNotExist(err) {
		t.Error("data of the failed first publish still blocks the ID")
	}
	if _, err := os.Stat(filepath.Join(s.cfg.UploadedDir, ".failed", "newone", "system.o")); err != nil {
		t.Errorf("not kept aside: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "ran", ".world.json")); err != nil {
		t.Errorf("data of a world that has run must stay: %v", err)
	}
}

func TestSlowUploadedWorldDoesNotBlockStartup(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "slow", map[string]string{"master.c": `
void create() {
    int i, j, n;
    for (i = 0; i < 4000; i++) { for (j = 0; j < 4000; j++) { n = n + 1; } }
}
`}), s.install(t, "zfine", nil))
	s.cfg.UploadedStartTimeout = 500 * time.Millisecond
	began := time.Now()
	reg := s.load(t)
	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Errorf("startup took %s", elapsed)
	}
	if got := worldIDs(reg); got != "alpha,beta,zfine" {
		t.Fatalf("worlds = %s", got)
	}
	if e := s.entry(t, "slow"); !e.Disabled {
		t.Errorf("slow world not disabled: %+v", e)
	}
	if _, _, found, _ := s.store.Starting(); found {
		t.Error("marker not cleared")
	}
}

func TestUploadedWorldsCanBeSwitchedOff(t *testing.T) {
	s := newUploadedSetup(t)
	s.save(t, s.install(t, "gamma", nil), s.install(t, "delta", nil))
	s.cfg.DisabledWorlds = []string{"gamma", "beta"}
	if got := worldIDs(s.load(t)); got != "alpha,delta" {
		t.Errorf("disable list: %s", got)
	}
	s.cfg.UploadedDir, s.cfg.DisabledWorlds = "", nil
	if got := worldIDs(s.load(t)); got != "alpha,beta" {
		t.Errorf("switch off: %s", got)
	}
}
