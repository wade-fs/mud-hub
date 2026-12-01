package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mudos/object"
)

// 回歸測試：user.c 曾以 `string id` 宣告帳號，蓋掉 id() 函式，present() 因此找不到玩家。
// 舊存檔仍有 "id" 鍵，讀檔時不可再蓋掉函式。
func TestRestoreOldSaveKeepsIDFunction(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space", "_template"} {
		t.Run(world, func(t *testing.T) {
			data := t.TempDir()
			if err := os.MkdirAll(filepath.Join(data, "user"), 0o755); err != nil {
				t.Fatal(err)
			}
			// 範本的舊存檔識別字清單是空的，內建世界的有帳號
			ids := `[]`
			if world != "_template" {
				ids = `["bobby"]`
			}
			old := `{"id":"bobby","id_list":` + ids + `,"role":"player"}`
			if err := os.WriteFile(filepath.Join(data, "user", "bobby.o"), []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			d := New(DriverConfig{MudLibPath: "../../mudlib/worlds/" + world, CommonPath: "../../mudlib/common", DataPath: data, MasterFile: "master.c"})
			if err := d.Start(); err != nil {
				t.Fatal(err)
			}
			defer d.Stop()

			d.Exec(func() {
				u, err := d.CloneObject("/std/user.c")
				if err != nil {
					t.Fatal(err)
				}
				name := &object.String{Value: "bobby"}
				d.CallFunction(u, "set_id", []object.Object{name})
				restore := "restore"
				if world == "_template" {
					restore = "do_restore"
				}
				if res := d.CallFunction(u, restore, nil); !isLPCTrue(res) {
					t.Fatalf("%s() = %v", restore, res)
				}
				if res := d.CallFunction(u, "id", []object.Object{name}); res == nil || res.Inspect() != "1" {
					t.Errorf("id(bobby) = %v, want 1", res)
				}
				res := d.CallFunction(u, "get_id", nil)
				if str, ok := res.(*object.String); !ok || str.Value != "bobby" {
					t.Errorf("get_id() = %v, want bobby", res)
				}
			})
		})
	}
}
