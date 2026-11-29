package gateway

import (
	"os"
	"path/filepath"
	"testing"

	"mudos/driver"
)

// Web IDE 存檔不得經由連結寫到世界之外
func TestSaveWebFileDoesNotFollowLinksOut(t *testing.T) {
	root := t.TempDir()
	world, outside := filepath.Join(root, "world"), filepath.Join(root, "outside")
	for _, dir := range []string{world, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		filepath.Join(world, "master.c"):     "int valid_write(string p, object o, string f) { return 1; }\n",
		filepath.Join(world, "editor.c"):     "void create() {}\n",
		filepath.Join(outside, "victim.txt"): "KEEP",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../outside", filepath.Join(world, "esc")); err != nil {
		t.Fatal(err)
	}
	d := driver.New(driver.DriverConfig{MudLibPath: world, MasterFile: "master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	rt := NewDriverRuntime(WorldManifest{WorldID: "w"}, d, world)
	var conn *driver.PlayerConnection
	d.Exec(func() {
		editor, err := d.LoadObject("/editor.c")
		if err != nil {
			t.Fatal(err)
		}
		conn = driver.NewPlayerConnection(nil, editor)
	})
	defer conn.Shutdown()

	for _, path := range []string{"/esc/victim.txt", "/esc/new.txt"} {
		if ok, _, _ := rt.SaveWebFile(conn, path, "CHANGED"); ok {
			t.Errorf("save to %s succeeded", path)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "victim.txt")); string(got) != "KEEP" {
		t.Errorf("outside file = %q", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Error("file created outside the world")
	}
	// 對照：世界內的存檔仍可寫入
	rt.SaveWebFile(conn, "/inside.txt", "OK")
	if got, err := os.ReadFile(filepath.Join(world, "inside.txt")); err != nil || string(got) != "OK" {
		t.Errorf("in-world save: %q %v", got, err)
	}
}
