package signaling

import (
	"path/filepath"
	"testing"
	"time"

	"mudos/internal/gateway"
)

// Phase 1 整合測試：兩個真實 Driver 經 Gateway Hub 同時運行，
// 其中一個世界發生各種錯誤時，另一個世界與該世界本身都仍能回應。
func TestTwoWorldsOneFailingDoesNotStopTheOther(t *testing.T) {
	root := t.TempDir()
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
int recurse(int n) { return recurse(n + 1); }
int xrecurse(int n) { return this_object()->xrecurse(n + 1); }
void heart_beat() { recurse(0); }
void logon() { write("LOGON\n"); }
int process_input(string cmd) {
    if (cmd == "recurse") { recurse(0); }
    if (cmd == "xrecurse") { xrecurse(0); }
    if (cmd == "spin") { while (1) {} }
    if (cmd == "die") { shutdown(1); }
    if (cmd == "badbeat") { set_heart_beat(1); }
    write("ECHO:`+w+`:" + cmd + "\n");
    return 1;
}
`)
	}
	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir: filepath.Join(root, "worlds"), DataDir: filepath.Join(root, "data"),
		HeartBeatTick: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll()
	h := NewGatewayHub(reg)
	go h.Run()

	a, b := join(h, "a", "alpha"), join(h, "b", "beta")
	waitFor(t, a, "world_selected", "")
	waitFor(t, b, "world_selected", "")
	send := func(id, cmd string) { h.forward <- Message{Type: "cmd", From: id, Payload: cmd} }

	for _, failure := range []string{"recurse", "xrecurse", "spin", "die", "badbeat"} {
		send("a", failure)
		send("b", "during-"+failure)
		waitFor(t, b, "mud_text", "ECHO:beta:during-"+failure)
		if failure == "die" {
			time.Sleep(700 * time.Millisecond) // 若仍走 os.Exit，測試程序會在此終止
		}
		if failure == "badbeat" {
			time.Sleep(100 * time.Millisecond) // 讓出錯的 heart_beat 執行數次
		}
		send("a", "ping-"+failure)
		waitFor(t, a, "mud_text", "ECHO:alpha:ping-"+failure)
		send("b", "ping-"+failure)
		waitFor(t, b, "mud_text", "ECHO:beta:ping-"+failure)
	}
}
