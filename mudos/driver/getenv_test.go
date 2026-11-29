package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mudos/object"
)

// 部署環境常以環境變數存放密鑰，腳本只能讀允許清單中的名稱
func TestGetenvIsLimited(t *testing.T) {
	t.Setenv("MUD_TEST_SECRET", "s3cr3t")
	t.Setenv("MUD_TEST_MODE", "x-mode")
	dir := t.TempDir()
	for name, content := range map[string]string{"master.c": "", "probe.c": `mixed env(string n) { return getenv(n); }`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := New(DriverConfig{MudLibPath: dir, MasterFile: "master.c"})
	// MUD_TEST_MODE 只影響 master 的行為，這裡的 master 是空的
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	d.Exec(func() {
		probe, err := d.LoadObject("/probe.c")
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"MUD_TEST_SECRET": "nil", "HOME": "nil", "PATH": "nil", "MUD_TEST_MODE": `"x-mode"`} {
			if got := d.CallFunction(probe, "env", []object.Object{&object.String{Value: name}}).Inspect(); got != want {
				t.Errorf("getenv(%s) = %s, want %s", name, got, want)
			}
		}
	})
}
