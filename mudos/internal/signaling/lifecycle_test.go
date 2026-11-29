package signaling

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/internal/gateway"
)

// savingWorlds 兩個真實 Driver 世界，玩家 net_dead 時存檔
func savingWorlds(t *testing.T) (*gateway.Registry, *Hub, string) {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	for _, w := range []string{"alpha", "beta"} {
		dir := filepath.Join(root, "worlds", w)
		writeGatewayTestFile(t, filepath.Join(dir, "manifest.json"), `{"world_id":"`+w+`","name":"`+w+`"}`)
		writeGatewayTestFile(t, filepath.Join(dir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
object connect(string lang) { return clone_object("/std/player.c"); }
`)
		writeGatewayTestFile(t, filepath.Join(dir, "std", "player.c"), `
void logon() { write("LOGON\n"); }
int process_input(string cmd) { write("ECHO:`+w+`:" + cmd + "\n"); return 1; }
void net_dead() { write_file("/data/saved.txt", "saved\n"); }
`)
	}
	reg, err := gateway.LoadWorlds(gateway.Config{WorldsDir: filepath.Join(root, "worlds"), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reg.StopAll)
	h := NewGatewayHub(reg)
	go h.Run()
	return reg, h, dataDir
}

// saves 回傳世界中 net_dead 被呼叫的次數
func saves(dataDir, world string) int {
	raw, _ := os.ReadFile(filepath.Join(dataDir, world, "saved.txt"))
	return strings.Count(string(raw), "saved")
}

func within(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestUnloadWorldSavesPlayersAndLeavesOthersRunning(t *testing.T) {
	reg, h, dataDir := savingWorlds(t)
	a1, a2, b := join(h, "a1", "alpha"), join(h, "a2", "alpha"), join(h, "b", "beta")
	for _, c := range []*Client{a1, a2, b} {
		waitFor(t, c, "world_selected", "")
	}

	if err := h.UnloadWorld(within(t, 5*time.Second), "alpha"); err != nil {
		t.Fatalf("UnloadWorld: %v", err)
	}
	// 回傳時存檔必須已完成
	if got := saves(dataDir, "alpha"); got != 2 {
		t.Fatalf("alpha saves = %d, want 2", got)
	}
	if got := saves(dataDir, "beta"); got != 0 {
		t.Fatalf("beta must be untouched, saves = %d", got)
	}
	for _, c := range []*Client{a1, a2} {
		waitFor(t, c, "world_left", "")
		waitFor(t, c, "lobby", "beta")
	}
	if list := reg.List(); len(list) != 1 || list[0].WorldID != "beta" {
		t.Fatalf("registry = %+v", list)
	}

	h.forward <- Message{Type: "select_world", From: "a1", WorldID: "alpha"}
	waitFor(t, a1, "world_error", "unknown world")
	h.forward <- Message{Type: "cmd", From: "b", Payload: "still"}
	waitFor(t, b, "mud_text", "ECHO:beta:still")
	h.DeliverFederationChat(gateway.FederationChat{Sender: "remote", Text: "hi"}) // 不得因已卸載的世界出錯
	h.forward <- Message{Type: "select_world", From: "a1", WorldID: "beta"}
	waitFor(t, a1, "world_selected", "")

	if err := h.UnloadWorld(within(t, time.Second), "alpha"); err == nil {
		t.Fatal("unloading an unloaded world should fail")
	}
}

func TestShutdownSavesAllPlayersAndRejectsNewOnes(t *testing.T) {
	_, h, dataDir := savingWorlds(t)
	a, b := join(h, "a", "alpha"), join(h, "b", "beta")
	waitFor(t, a, "world_selected", "")
	waitFor(t, b, "world_selected", "")

	if err := h.Shutdown(within(t, 5*time.Second)); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if saves(dataDir, "alpha") != 1 || saves(dataDir, "beta") != 1 {
		t.Fatalf("saves alpha=%d beta=%d", saves(dataDir, "alpha"), saves(dataDir, "beta"))
	}
	late := join(h, "late", "alpha")
	waitFor(t, late, "world_error", "")
}

func TestServeSavesPlayersWhenSignalled(t *testing.T) {
	_, h, dataDir := savingWorlds(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, signal := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, &http.Server{Handler: http.NotFoundHandler()}, listener, h, 5*time.Second) }()

	c := join(h, "a", "alpha")
	waitFor(t, c, "world_selected", "")
	signal()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
	}
	if got := saves(dataDir, "alpha"); got != 1 {
		t.Fatalf("alpha saves = %d, want 1", got)
	}
}

// 卡住的世界不得讓卸載永遠等下去，也不得拖住其他世界的存檔
func TestShutdownTimesOutOnStuckWorld(t *testing.T) {
	stuck, fine := newFake("alpha"), newFake("beta")
	stuck.block = make(chan struct{})
	defer close(stuck.block)
	h := newFakeHub(t, stuck, fine)
	a, b := join(h, "a", "alpha"), join(h, "b", "beta")
	waitFor(t, a, "world_selected", "")
	waitFor(t, b, "world_selected", "")
	h.forward <- Message{Type: "cmd", From: "a", Payload: "hang"}
	<-stuck.entered

	start := time.Now()
	err := h.Shutdown(within(t, 500*time.Millisecond))
	if err == nil || !strings.Contains(err.Error(), "alpha") || strings.Contains(err.Error(), "beta") {
		t.Fatalf("expected only alpha to time out, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %v", elapsed)
	}
}
