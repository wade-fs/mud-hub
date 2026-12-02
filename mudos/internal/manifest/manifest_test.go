package manifest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validV1 = `{"manifest_version":1,"world_id":"my-world","version":"0.1.0"`

func TestParseAccepts(t *testing.T) {
	legacy, err := Parse([]byte(`{"name":"Old"}`), "Old.World")
	if err != nil || legacy.WorldID != "Old.World" || len(legacy.Warnings) == 0 {
		t.Fatalf("legacy: %+v err=%v", legacy, err)
	}

	m, err := Parse([]byte(validV1+`,
		"features":{"flag":true,"limit":3,"list":["a"]},
		"custom_fields":{"quest":["x"]},
		"requires":{"driver_api":1},
		"source":{"world_id":"origin","repository":"https://example.invalid/w.git","commit":"abc123"}}`), "dir")
	if err != nil {
		t.Fatal(err)
	}
	if m.MudlibID != "my-world" {
		t.Fatalf("mudlib_id should default to world_id, got %q", m.MudlibID)
	}
	if m.Features["limit"] != float64(3) || m.Source.WorldID != "origin" || m.Source.Commit != "abc123" || len(m.Warnings) != 0 {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	dotted, err := Parse([]byte(validV1+`,"mudlib_id":"forgotten.space"}`), "dir")
	if err != nil || dotted.MudlibID != "forgotten.space" {
		t.Fatalf("dotted mudlib_id: %+v err=%v", dotted, err)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		`{`: "parse manifest",
		`{"manifest_version":2,"world_id":"a","version":"1.0.0"}`:      "unsupported manifest_version",
		`{"manifest_version":-1}`:                                      "unsupported manifest_version",
		`{"manifest_version":1,"version":"1.0.0"}`:                     "invalid world_id",
		`{"manifest_version":1,"world_id":"Bad.ID","version":"1.0.0"}`: "invalid world_id",
		`{"world_id":"../escape"}`:                                     "invalid world_id",
		validV1 + `,"mudlib_id":"Has Space"}`:                          "invalid mudlib_id",
		`{"manifest_version":1,"world_id":"a"}`:                        "invalid version",
		`{"manifest_version":1,"world_id":"a","version":"v1.2"}`:       "invalid version",
		validV1 + `,"requires":{"driver_api":999}}`:                    "requires driver_api 999",
		`{"world_id":"old","requires":{"driver_api":999}}`:             "requires driver_api 999",
	}
	for input, want := range cases {
		if _, err := Parse([]byte(input), "dir"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%s) err=%v, want containing %q", input, err, want)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(t.TempDir(), "x"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
}

// repo 內所有世界（含範本）的 manifest 都必須能載入
func TestRepositoryManifestsLoad(t *testing.T) {
	worlds := filepath.Join("..", "..", "..", "mudlib", "worlds")
	entries, err := os.ReadDir(worlds)
	if err != nil {
		t.Skip("mudlib/worlds not present")
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "_template" {
			continue // 範本的 world_id 由 new_world.py 填入
		}
		m, err := Load(filepath.Join(worlds, e.Name()), e.Name())
		if err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		} else if m.ManifestVersion != CurrentVersion {
			t.Errorf("%s: manifest_version = %d, want %d", e.Name(), m.ManifestVersion, CurrentVersion)
		}
	}
}

func TestEngineOptionsParseAndValidate(t *testing.T) {
	m, err := Parse([]byte(`{"manifest_version":1,"world_id":"fantasy","version":"1.0.0",
		"engine":{"master":"/adm/obj/master.c","heartbeat_ms":2000,"cleanup_minutes":15,"no_common":true}}`), "fantasy")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Engine.Master != "/adm/obj/master.c" || m.Engine.HeartBeatMS != 2000 || !m.Engine.NoCommon {
		t.Fatalf("engine not parsed: %+v", m.Engine)
	}
	if plain, err := Parse([]byte(`{"manifest_version":1,"world_id":"plain","version":"1.0.0"}`), "plain"); err != nil || !plain.Engine.IsZero() {
		t.Fatalf("a manifest without engine must leave it empty: %+v, %v", plain.Engine, err)
	}

	for name, engine := range map[string]string{
		"relative master":      `{"master":"adm/master.c"}`,
		"escaping master":      `{"master":"/../master.c"}`,
		"escaping simul_efun":  `{"simul_efun":"/adm/../../x.c"}`,
		"escaping include":     `{"global_include":"../globals.h"}`,
		"heartbeat too fast":   `{"heartbeat_ms":1}`,
		"heartbeat too slow":   `{"heartbeat_ms":600000}`,
		"negative cleanup":     `{"cleanup_minutes":-1}`,
		"cleanup out of range": `{"cleanup_minutes":100000}`,
	} {
		raw := `{"manifest_version":1,"world_id":"bad","version":"1.0.0","engine":` + engine + `}`
		if _, err := Parse([]byte(raw), "bad"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestEngineWritablePaths(t *testing.T) {
	good := `{"manifest_version":1,"world_id":"w","version":"1.0.0","engine":{"writable_paths":["/adm/etc","/open/death"]}}`
	m, err := Parse([]byte(good), "w")
	if err != nil {
		t.Fatalf("valid writable_paths rejected: %v", err)
	}
	if len(m.Engine.WritablePaths) != 2 || m.Engine.IsZero() {
		t.Fatalf("writable_paths not parsed: %+v", m.Engine)
	}
	for _, bad := range []string{"/", "adm/etc", "/adm/../etc", "/adm//etc", "/adm/etc/", "/data", "/data/x", "/log", "/log/a", "/adm/./etc"} {
		doc := `{"manifest_version":1,"world_id":"w","version":"1.0.0","engine":{"writable_paths":["` + bad + `"]}}`
		if _, err := Parse([]byte(doc), "w"); err == nil {
			t.Errorf("writable path %q should be rejected", bad)
		}
	}
}
