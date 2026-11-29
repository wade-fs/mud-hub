package signaling

import (
	"path/filepath"
	"testing"

	"mudos/driver"
	"mudos/internal/gateway"
)

func writeByeWorld(t *testing.T, worldDir string) {
	t.Helper()
	writeGatewayTestFile(t, filepath.Join(worldDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
object connect(string lang) { return clone_object("/std/player.c"); }
`)
	writeGatewayTestFile(t, filepath.Join(worldDir, "std", "player.c"), `
void logon() { write("LOGON\n"); }
int process_input(string cmd) {
    if (cmd == "bye") { destruct(this_object()); return 1; }
    write("ECHO:" + cmd + "\n");
    return 1;
}
`)
}

func TestLPCDisconnectReturnsToLobbyAndAllowsReselect(t *testing.T) {
	root := t.TempDir()
	world := filepath.Join(root, "worlds", "alpha")
	writeByeWorld(t, world)
	writeGatewayTestFile(t, filepath.Join(world, "manifest.json"), `{"world_id":"alpha","name":"alpha"}`)
	reg, err := gateway.LoadWorlds(gateway.Config{WorldsDir: filepath.Join(root, "worlds"), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll()
	h := NewGatewayHub(reg)
	go h.Run()

	c := join(h, "c1", "alpha")
	waitFor(t, c, "world_selected", "")
	for round := 0; round < 3; round++ {
		h.forward <- Message{Type: "cmd", From: "c1", Payload: "bye"}
		waitFor(t, c, "world_left", "")
		waitFor(t, c, "lobby", "alpha")
		h.forward <- Message{Type: "select_world", From: "c1", WorldID: "alpha"}
		waitFor(t, c, "world_selected", "")
		h.forward <- Message{Type: "cmd", From: "c1", Payload: "back"}
		waitFor(t, c, "mud_text", "ECHO:back")
	}
	// 重新選擇同一世界時，舊連線的收尾不得影響新連線
	h.forward <- Message{Type: "select_world", From: "c1", WorldID: "alpha"}
	waitFor(t, c, "world_selected", "")
	h.forward <- Message{Type: "cmd", From: "c1", Payload: "still-here"}
	waitFor(t, c, "mud_text", "ECHO:still-here")
}

func TestSingleWorldHubSurvivesLPCDisconnect(t *testing.T) {
	world := t.TempDir()
	writeByeWorld(t, world)
	d := driver.New(driver.DriverConfig{MudLibPath: world, DataPath: t.TempDir(), MasterFile: "/master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()
	h := NewHub(d)
	go h.Run()

	first := join(h, "c1", "")
	waitFor(t, first, "world_selected", "")
	h.forward <- Message{Type: "cmd", From: "c1", Payload: "bye"}

	second := join(h, "c2", "")
	waitFor(t, second, "world_selected", "")
	h.forward <- Message{Type: "cmd", From: "c2", Payload: "alive"}
	waitFor(t, second, "mud_text", "ECHO:alive")
	h.unregister <- first
}
