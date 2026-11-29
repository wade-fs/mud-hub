package gateway

import (
	"os"
	"path/filepath"
	"testing"

	"mudos/internal/manifest"
)

func TestWorldIDIsImmutable(t *testing.T) {
	worldsDir, commonDir, dataDir := setupTestWorlds(t)
	cfg := Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir}
	mf := filepath.Join(worldsDir, "alpha", "manifest.json")
	loaded := func() map[string]bool {
		t.Helper()
		reg, err := LoadWorlds(cfg)
		if err != nil {
			t.Fatalf("LoadWorlds: %v", err)
		}
		defer reg.StopAll()
		out := map[string]bool{}
		for _, w := range reg.List() {
			out[w.WorldID] = true
		}
		return out
	}

	// 既有、沒有紀錄的 data 目錄在首次載入時補上紀錄
	writeFile(t, filepath.Join(dataDir, "alpha", "user", "old.o"), `{}`)
	if !loaded()["alpha"] {
		t.Fatal("alpha should load")
	}
	record := filepath.Join(dataDir, "alpha", manifest.RecordFile)
	first, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("record not written: %v", err)
	}

	// 改掉 world_id → 拒絕，不得建立新的空資料目錄；其他世界不受影響
	writeFile(t, mf, `{"world_id":"alpha2","name":"Alpha World"}`)
	got := loaded()
	if got["alpha2"] || !got["beta"] {
		t.Fatalf("renamed world must be rejected: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "alpha2")); !os.IsNotExist(err) {
		t.Fatalf("rejected world must not create a data dir: %v", err)
	}

	// 改回原值 → 正常載入，紀錄不被覆寫
	writeFile(t, mf, `{"world_id":"alpha","name":"Alpha World"}`)
	if !loaded()["alpha"] {
		t.Fatal("alpha should load again")
	}
	if again, _ := os.ReadFile(record); string(again) != string(first) {
		t.Fatalf("record was overwritten: %s", again)
	}

	// 資料目錄的紀錄與 manifest 不符 → 拒絕
	writeFile(t, record, `{"world_id":"someone-else","world_dir":"other"}`)
	if loaded()["alpha"] {
		t.Fatal("foreign data dir must be rejected")
	}
}

func TestFailedWorldLeavesNoIdentityRecord(t *testing.T) {
	worldsDir, commonDir, dataDir := setupTestWorlds(t)
	writeFile(t, filepath.Join(worldsDir, "wip", "manifest.json"), `{"world_id":"typo"}`)
	writeFile(t, filepath.Join(worldsDir, "wip", "master.c"), `inherit "/std/does_not_exist.c";`)
	reg, err := LoadWorlds(Config{WorldsDir: worldsDir, CommonDir: commonDir, DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	reg.StopAll()
	if _, err := os.Stat(filepath.Join(dataDir, "typo", manifest.RecordFile)); !os.IsNotExist(err) {
		t.Fatalf("failed world must not be recorded: %v", err)
	}
}
