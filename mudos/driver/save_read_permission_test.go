package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/object"
)

func timeAfter() <-chan time.Time { return time.After(2 * time.Second) }

// 回歸測試：玩家存檔（含密碼雜湊）只有本人與 god 能讀
func TestPlayerSavesAreProtected(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space"} {
		t.Run(world, func(t *testing.T) {
			data := t.TempDir()
			if err := os.MkdirAll(filepath.Join(data, "user"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"other", "mewizard", "mewizardx"} {
				if err := os.WriteFile(filepath.Join(data, "user", id+".o"), []byte(`{"password":"SECRET"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d := New(DriverConfig{MudLibPath: "../../mudlib/worlds/" + world, CommonPath: "../../mudlib/common", DataPath: data, MasterFile: "master.c"})
			if err := d.Start(); err != nil {
				t.Fatal(err)
			}
			defer d.Stop()

			d.Exec(func() {
				for _, role := range []string{"user", "wizard", "god"} {
					u, err := d.CloneObject("/std/user.c")
					if err != nil {
						t.Fatal(err)
					}
					d.CallFunction(u, "set_id", []object.Object{&object.String{Value: "me" + role}})
					d.CallFunction(u, "set_role", []object.Object{&object.String{Value: role}})
					conn := NewPlayerConnection(nil, u)
					sent := make(chan string, 16)
					conn.OutputCallback = func(s string) { sent <- s }
					d.playerContexts.Store(getGID(), conn)

					check := func(path string, want bool) {
						if ok, _ := d.CheckReadPermission(u, path, "read_file"); ok != want {
							t.Errorf("role %s reading %s: allowed=%v want %v", role, path, ok, want)
						}
					}
					god := role == "god"
					check("/data/user/other.o", god)
					check("/data/user/../user/other.o", god)
					check("/area/../data/user/other.o", god)
					check("/data/user", god)
					check("/data/user/*.o", god)
					check("/data/backup/user/other_20260101.o", god)
					check("/data/user/me"+role+".o", true)
					check("/data/user/me"+role+"x.o", god) // 前綴相同的他人帳號
					check("/include/config.h", true)

					d.playerContexts.Delete(getGID())
					conn.Shutdown()
				}
				// 沒有玩家身分的系統程式（登入流程）不受限
				if ok, msg := d.CheckReadPermission(d.MasterObject, "/data/user/other.o", "read_file"); !ok {
					t.Errorf("system read denied: %s", msg)
				}
			})
		})
	}
}

// request_web_edit 必須套用讀取權限
func TestWebEditChecksReadPermission(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"master.c":   `mixed valid_read(string path, object user, string func) { return path == "/secret.txt" ? "denied" : 1; }`,
		"probe.c":    `int edit(string p) { return request_web_edit(p); }`,
		"secret.txt": "TOPSECRET",
		"open.txt":   "PUBLIC",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := New(DriverConfig{MudLibPath: dir, MasterFile: "master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	got := make(chan string, 16)
	d.Exec(func() {
		probe, err := d.LoadObject("/probe.c")
		if err != nil {
			t.Fatal(err)
		}
		conn := NewPlayerConnection(nil, probe)
		conn.OutputCallback = func(s string) { got <- s }
		d.playerContexts.Store(getGID(), conn)
		defer d.playerContexts.Delete(getGID())
		for path, want := range map[string]string{"/secret.txt": "0", "/open.txt": "1"} {
			if r := d.CallFunction(probe, "edit", []object.Object{&object.String{Value: path}}).Inspect(); r != want {
				t.Errorf("request_web_edit(%s) = %s, want %s", path, r, want)
			}
		}
	})
	var all strings.Builder
	for done := false; !done; {
		select {
		case s := <-got:
			all.WriteString(s)
			done = strings.Contains(s, "PUBLIC")
		case <-timeAfter():
			done = true
		}
	}
	if strings.Contains(all.String(), "TOPSECRET") || !strings.Contains(all.String(), "PUBLIC") {
		t.Errorf("output: %q", all.String())
	}
}
