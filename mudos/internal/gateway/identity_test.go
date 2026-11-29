package gateway

import (
	"os"
	"path/filepath"
	"testing"

	"mudos/object"
)

// 以真實的 common/secure/system_d.c 驗證 MudLib 身分與伺服器身分分離
func TestMudlibIdentityIsSeparateFromServerIdentity(t *testing.T) {
	commonDir := filepath.Join("..", "..", "..", "mudlib", "common")
	if _, err := os.Stat(commonDir); err != nil {
		t.Skip("mudlib/common not present")
	}
	worldsDir, dataDir := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(worldsDir, "idw", "manifest.json"),
		`{"manifest_version":1,"world_id":"idw","mudlib_id":"origin.lib","version":"0.1.0","name":"原始名稱"}`)

	boot := func() (*DriverRuntime, func(fn string, args ...string) string, func()) {
		reg, err := LoadWorlds(Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir})
		if err != nil {
			t.Fatalf("LoadWorlds: %v", err)
		}
		w, _ := reg.Get("idw")
		rt := w.(*DriverRuntime)
		call := func(fn string, args ...string) (out string) {
			d := rt.Driver()
			d.Exec(func() {
				sys, err := d.LoadObject("/secure/system_d.c")
				if err != nil {
					t.Errorf("load system_d: %v", err)
					return
				}
				var in []object.Object
				for _, a := range args {
					in = append(in, &object.String{Value: a})
				}
				if s, ok := d.CallFunction(sys, fn, in).(*object.String); ok {
					out = s.Value
				}
			})
			return out
		}
		return rt, call, reg.StopAll
	}
	check := func(call func(string, ...string) string, want map[string]string) {
		t.Helper()
		for fn, v := range want {
			if got := call(fn); got != v {
				t.Errorf("%s = %q, want %q", fn, got, v)
			}
		}
	}

	// 全新資料：伺服器身分沿用 MudLib 身分
	rt, call, stop := boot()
	check(call, map[string]string{"query_mudlib_id": "origin.lib", "query_server_id": "origin.lib", "query_server_name": "原始名稱"})
	call("set_server_identity", "My Server", "my.server")
	check(call, map[string]string{"query_mudlib_id": "origin.lib", "query_server_id": "my.server", "query_mudlib_name": "原始名稱"})
	rt.Driver().Exec(func() {
		if got := rt.Driver().ServerID(); got != "my.server" {
			t.Errorf("ServerID = %q", got)
		}
	})
	stop()

	// 重新啟動後保留
	_, call, stop = boot()
	check(call, map[string]string{"query_mudlib_id": "origin.lib", "query_server_id": "my.server", "query_server_name": "My Server"})
	stop()

	// 舊版 system.o（曾在遊戲內改名）：改名結果遷移為伺服器身分
	writeFile(t, filepath.Join(dataDir, "idw", "system.o"), `{"mudlib_id":"renamed.old","mudlib_name":"Renamed Old"}`)
	_, call, stop = boot()
	check(call, map[string]string{"query_mudlib_id": "origin.lib", "query_server_id": "renamed.old", "query_server_name": "Renamed Old"})
	stop()
	_, call, stop = boot()
	check(call, map[string]string{"query_server_id": "renamed.old", "query_server_name": "Renamed Old"})
	stop()
}
