package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mudos/internal/gateway"
	"mudos/internal/worldstore"
)

func TestBuiltinIDsExcludeUploadedWorlds(t *testing.T) {
	root := t.TempDir()
	cfg := gateway.Config{
		WorldsDir: filepath.Join(root, "worlds"), CommonDir: filepath.Join(root, "common"),
		DataDir: filepath.Join(root, "data"), UploadedDir: filepath.Join(root, "data", "worlds"),
	}
	commit := "0123456789abcdef0123456789abcdef01234567"
	for name, content := range map[string]string{
		"common/master.c":                             `object connect(string lang) { return 0; }`,
		"worlds/built/manifest.json":                  `{"world_id":"built","name":"B"}`,
		"data/worlds/up/" + commit + "/manifest.json": `{"manifest_version":1,"world_id":"up","version":"1.0.0","name":"U"}`,
	} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := worldstore.New(cfg.UploadedDir).Save([]worldstore.Entry{{WorldID: "up", Commit: commit}}); err != nil {
		t.Fatal(err)
	}
	reg, err := gateway.LoadWorlds(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll()
	if _, loaded := reg.Get("up"); !loaded {
		t.Fatal("uploaded world not loaded")
	}
	if got := builtinIDs(cfg.WorldsDir, reg); !slices.Equal(got, []string{"built"}) {
		t.Errorf("builtin IDs = %v", got)
	}
}
