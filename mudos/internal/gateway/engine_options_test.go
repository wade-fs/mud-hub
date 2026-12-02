package gateway

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/manifest"
)

func TestApplyEngineDefaultsChangeNothing(t *testing.T) {
	base := driver.DriverConfig{
		MasterFile:      "master.c",
		CommonPath:      "/common",
		HeartBeatTick:   time.Second,
		CleanUpInterval: 5 * time.Minute,
	}
	got := base
	applyEngine(&got, manifest.Engine{})
	if !reflect.DeepEqual(got, base) {
		t.Fatalf("empty engine options changed the config: %+v", got)
	}
}

func TestApplyEngineOverrides(t *testing.T) {
	cfg := driver.DriverConfig{MasterFile: "master.c", CommonPath: "/common", CleanUpInterval: 5 * time.Minute}
	applyEngine(&cfg, manifest.Engine{
		Master: "/adm/obj/master.c", SimulEfun: "/adm/obj/simul_efun.c", GlobalInclude: "globals.h",
		StripModifiers: true, HeartBeatMS: 2000, CleanupMinutes: 15, NoCommon: true,
		WritablePaths: []string{"/adm/etc"},
	})
	if cfg.MasterFile != "/adm/obj/master.c" || cfg.SimulEfunFile != "/adm/obj/simul_efun.c" ||
		cfg.GlobalInclude != "globals.h" || !cfg.StripModifiers || cfg.CommonPath != "" ||
		cfg.HeartBeatTick != 2*time.Second || cfg.CleanUpInterval != 15*time.Minute ||
		!reflect.DeepEqual(cfg.WritablePaths, []string{"/adm/etc"}) {
		t.Fatalf("engine options not applied: %+v", cfg)
	}
}

// 世界用 engine 選項載入自己的 master 與 simul_efun，並且讀不到 common；
// 同一批世界裡沒有宣告 engine 的世界不受影響
func TestLoadWorldsEngineOptionsAreLocalToTheWorld(t *testing.T) {
	worldsDir, commonDir, dataDir := setupTestWorlds(t)
	legacy := filepath.Join(worldsDir, "legacy")
	writeFile(t, filepath.Join(legacy, "manifest.json"), `{
  "world_id": "legacy",
  "name": "Legacy",
  "engine": {"master": "/adm/obj/master.c", "simul_efun": "/adm/obj/simul_efun.c",
             "global_include": "globals.h", "strip_modifiers": true, "no_common": true}
}`)
	writeFile(t, filepath.Join(legacy, "include", "globals.h"), "#define LEGACY_MARK 42\n")
	writeFile(t, filepath.Join(legacy, "adm", "obj", "master.c"), `
#include <globals.h>
int mark() { return LEGACY_MARK; }
object connect(mixed arg) { return 0; }
`)
	writeFile(t, filepath.Join(legacy, "adm", "obj", "simul_efun.c"), "int legacy_simul() { return 7; }\n")

	reg, err := LoadWorlds(Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	defer reg.StopAll()

	rt, ok := reg.Get("legacy")
	if !ok {
		t.Fatalf("legacy world did not load: %+v", reg.List())
	}
	drv := rt.Driver()
	if drv.Config.MasterFile != "/adm/obj/master.c" || !drv.Config.StripModifiers || drv.Config.CommonPath != "" {
		t.Fatalf("legacy config: %+v", drv.Config)
	}
	if _, err := drv.ReadFile("/std/player.c"); err == nil {
		t.Fatalf("no_common world can still read common files")
	}
	if drv.MasterObject == nil || drv.SimulEfunObj == nil {
		t.Fatalf("legacy master/simul_efun not loaded: master=%v simul=%v", drv.MasterObject, drv.SimulEfunObj)
	}

	alpha, ok := reg.Get("alpha")
	if !ok {
		t.Fatalf("alpha missing")
	}
	if c := alpha.Driver().Config; c.MasterFile != "master.c" || c.StripModifiers || c.CommonPath == "" || c.SimulEfunFile != "" {
		t.Fatalf("a world without engine options changed: %+v", c)
	}
}
