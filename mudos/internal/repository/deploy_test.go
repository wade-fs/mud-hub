package repository

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mudos/internal/gateway"
	"mudos/internal/manifest"
	"mudos/internal/platform"
)

// 大小寫不同的欄位在解析時會互相覆蓋，改寫後不得留下
const upstreamManifest = `{"World_ID":"smuggled","Source":{"commit":"forged"},"manifest_version":1,"world_id":"upstream","version":"1.0.0","name":"U<&>","requires":{"driver_api":1},
"features":{"platform_auth":true,"off":false},"custom_fields":{"big":12345678901234567}}`

func testDeployer(t *testing.T) *Deployer {
	t.Helper()
	root := t.TempDir()
	d := &Deployer{WorldsDir: filepath.Join(root, "worlds"), DataDir: filepath.Join(root, "data")}
	for _, dir := range []string{d.WorldsDir, d.DataDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func deploy(t *testing.T, d *Deployer, repo, id string) error {
	t.Helper()
	plan, err := d.Prepare(context.Background(), Request{Repository: repo, Ref: "main"}, id)
	if err != nil {
		return err
	}
	defer plan.Close()
	return plan.Apply()
}

func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := hashTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestDeployCreatesADerivedWorld(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": upstreamManifest, "master.c": "// v1"})
	head := run(t, repo, "rev-parse", "HEAD")
	d := testDeployer(t)
	plan, err := d.Prepare(context.Background(), Request{Repository: repo, Ref: "main"}, "upstream-a")
	if err != nil {
		t.Fatal(err)
	}
	// Apply 之前伺服器上看不到任何世界
	if _, err := os.Stat(d.worldDir("upstream-a")); err == nil {
		t.Fatal("deployed before Apply")
	}
	if !slices.Equal(plan.Features, []string{"platform_auth"}) {
		t.Errorf("features: %v", plan.Features)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	plan.Close()

	m, err := manifest.Load(d.worldDir("upstream-a"), "upstream-a")
	if err != nil {
		t.Fatal(err)
	}
	want := manifest.Source{WorldID: "upstream", Repository: repo, Commit: head}
	if m.WorldID != "upstream-a" || m.MudlibID != "upstream" || m.Source != want {
		t.Fatalf("%+v", m)
	}
	raw, _ := os.ReadFile(filepath.Join(d.worldDir("upstream-a"), "manifest.json"))
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"12345678901234567", "U<&>"} {
		if !strings.Contains(string(raw), s) {
			t.Errorf("manifest lost %q: %s", s, raw)
		}
	}
	if strings.Contains(string(raw), "smuggled") || strings.Contains(string(raw), "forged") {
		t.Errorf("case variants kept: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(d.worldDir("upstream-a"), ".git")); err == nil {
		t.Error(".git deployed")
	}
	if left, _ := os.ReadDir(filepath.Join(d.WorldsDir, stagingDir)); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
}

// 預設沿用作者的 world_id；同一世界之後用 update，不會因再次 deploy 而多出一個
func TestDeployKeepsTheAuthorsWorldID(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": upstreamManifest, "master.c": "// v1"})
	d := testDeployer(t)
	if err := deploy(t, d, repo, ""); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(d.worldDir("upstream"), "upstream")
	if err != nil || m.WorldID != "upstream" || m.Source.WorldID != "upstream" {
		t.Fatalf("%+v %v", m, err)
	}
	if err := deploy(t, d, repo, ""); err == nil || !strings.Contains(err.Error(), "已被使用") {
		t.Errorf("second deploy: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Join(d.WorldsDir, stagingDir)); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
}

// deploy 不覆蓋：任何已使用過的 ID 都拒絕，且既有內容不受影響
func TestDeployNeverOverwrites(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": upstreamManifest, "master.c": "// new"})
	d := testDeployer(t)
	writeFiles(t, d.WorldsDir, map[string]string{
		"taken/master.c": "// mine", "taken/manifest.json": strings.Replace(goodManifest, `"upstream"`, `"taken"`, 1),
		"folder/manifest.json": strings.Replace(goodManifest, `"upstream"`, `"inner-id"`, 1),
	})
	writeFiles(t, d.DataDir, map[string]string{"olddata/user/hero.o": "{}"})
	if err := os.Mkdir(d.worldDir("emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 名為 once-dir 的世界目錄曾以其他 ID 建立過資料
	writeFiles(t, d.DataDir, map[string]string{"renamed/.world.json": `{"world_id":"renamed","world_dir":"once-dir"}`})
	store, err := platform.OpenStore(d.accountsPath())
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.Create("player", "player-password-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.BindCharacter(account.ID, "was-bound", "player"); err != nil {
		t.Fatal(err)
	}
	before := snapshotDir(t, d.WorldsDir)

	for _, id := range []string{"taken", "inner-id", "emptydir", "olddata", "once-dir", "was-bound", "platform", "worlds", "../x", "_hidden", "UPPER"} {
		if err := deploy(t, d, repo, id); err == nil {
			t.Errorf("%q accepted", id)
		}
	}
	after := snapshotDir(t, d.WorldsDir)
	if len(before) != len(after) {
		t.Errorf("worlds changed: %v -> %v", before, after)
	}
	if err := deploy(t, d, repo, "fresh"); err != nil {
		t.Fatal(err)
	}
	if err := deploy(t, d, repo, "fresh"); err == nil {
		t.Error("second deploy to the same id accepted")
	}
}

func TestPreparedPlanRechecksAndFailureLeavesNothing(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": upstreamManifest})
	d := testDeployer(t)
	plan, err := d.Prepare(context.Background(), Request{Repository: repo, Ref: "main"}, "race")
	if err != nil {
		t.Fatal(err)
	}
	// 準備之後有人建立了同名的空目錄
	if err := os.Mkdir(d.worldDir("race"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err == nil {
		t.Fatal("applied over a directory created meanwhile")
	}
	plan.Close()

	if err := os.Symlink("x", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "bad")
	if err := deploy(t, d, repo, "bad"); err == nil {
		t.Fatal("link deployed")
	}
	for _, path := range []string{d.worldDir("bad"), d.recordPath("bad"), d.recordPath("race"), filepath.Join(d.WorldsDir, lockName)} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("left behind: %s", path)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(d.WorldsDir, stagingDir)); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
}

// 部署出的世界能由伺服器載入，與來源世界並存且資料目錄獨立
func TestDeployedRealWorldBootsBesideTheOriginal(t *testing.T) {
	repo := newRepo(t, map[string]string{})
	if err := os.CopyFS(repo, os.DirFS("../../../mudlib/worlds/_template")); err != nil {
		t.Fatal(err)
	}
	// 範本的 world_id 是佔位值
	raw, err := os.ReadFile(filepath.Join(repo, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, repo, map[string]string{"manifest.json": strings.Replace(string(raw), `"_template"`, `"story"`, 1)})
	commitAll(t, repo, "world")
	d := testDeployer(t)
	if err := deploy(t, d, repo, "story-a"); err != nil {
		t.Fatal(err)
	}
	// 伺服器先跑過一次（留下資料與身分紀錄），之後才部署第二個衍生世界
	first, err := gateway.LoadWorlds(gateway.Config{WorldsDir: d.WorldsDir, CommonDir: "../../../mudlib/common", DataDir: d.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	first.StopAll()
	if err := deploy(t, d, repo, "story-b"); err != nil {
		t.Fatal(err)
	}
	reg, err := gateway.LoadWorlds(gateway.Config{WorldsDir: d.WorldsDir, CommonDir: "../../../mudlib/common", DataDir: d.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll()
	if got := reg.List(); len(got) != 2 {
		t.Fatalf("worlds: %+v", got)
	}
	for _, id := range []string{"story-a", "story-b"} {
		rt, ok := reg.Get(id)
		if !ok || rt.Driver().Config.DataPath != filepath.Join(d.DataDir, id) {
			t.Fatalf("%s not isolated", id)
		}
	}
}
