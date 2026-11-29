package gateway

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadWorldsSkipsBrokenWorlds(t *testing.T) {
	worldsDir, commonDir, dataDir := setupTestWorlds(t)
	// 壞掉的 master.c
	writeFile(t, filepath.Join(worldsDir, "broken", "manifest.json"), `{"world_id":"broken"}`)
	writeFile(t, filepath.Join(worldsDir, "broken", "master.c"), `inherit "/std/does_not_exist.c";`)
	// 壞掉的 manifest
	writeFile(t, filepath.Join(worldsDir, "badjson", "manifest.json"), `{`)
	// 逃出 data 目錄的 world_id
	writeFile(t, filepath.Join(worldsDir, "evil", "manifest.json"), `{"world_id":"../escaped"}`)
	// 重複的 world_id
	writeFile(t, filepath.Join(worldsDir, "zz-dup", "manifest.json"), `{"world_id":"alpha"}`)

	reg, err := LoadWorlds(Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	defer reg.StopAll()

	list := reg.List()
	if len(list) != 2 || list[0].WorldID != "alpha" || list[1].WorldID != "beta" {
		t.Fatalf("unexpected worlds: %+v", list)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "..", "escaped")); !os.IsNotExist(err) {
		t.Fatalf("world_id escaped data dir: %v", err)
	}
}

func TestLoadWorldsFailsWhenNoneLoad(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "worlds", "x", "manifest.json"), `{`)
	if _, err := LoadWorlds(Config{WorldsDir: filepath.Join(root, "worlds"), DataDir: filepath.Join(root, "data")}); err == nil {
		t.Fatalf("expected error")
	}
}
