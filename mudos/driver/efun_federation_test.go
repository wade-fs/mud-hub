package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFederationEfuns(t *testing.T) {
	dir := t.TempDir()
	src := `
int chat() { return federation_chat("hi"); }
void legacy() { p2p_broadcast("fs_session|a|b", "someone"); }
string nodes() {
    mapping *list = federation_nodes();
    if (!sizeof(list)) return "none";
    return list[0]["node_id"] + "," + list[0]["name"] + "," + list[0]["worlds"][0]["world_id"] + "," + list[0]["worlds"][0]["name"] + "," + list[0]["worlds"][0]["online"];
}
`
	if err := os.WriteFile(filepath.Join(dir, "t.c"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	d := New(DriverConfig{MudLibPath: dir})
	sent := 0
	d.Exec(func() {
		obj, err := d.LoadObject("/t.c")
		if err != nil {
			t.Fatal(err)
		}
		call := func(fn string) string { return strings.Trim(d.CallFunction(obj, fn, nil).Inspect(), `"`) }

		if got := call("nodes"); got != "none" {
			t.Errorf("without federation: %q", got)
		}
		d.FederationChat = func(string, string) bool { sent++; return true }
		// 沒有目前玩家（例如 heart_beat）不得送出
		if got := call("chat"); got != "0" || sent != 0 {
			t.Errorf("chat without a player: %s sent=%d", got, sent)
		}
		call("legacy") // 已停用的 efun 仍可呼叫且沒有作用
		if sent != 0 {
			t.Error("p2p_broadcast must not send anything")
		}
		d.FederationPeers = func() []FederationPeer {
			return []FederationPeer{{NodeID: "id1", Name: "srv", Worlds: []FederationWorld{{WorldID: "w", Name: "世界", Online: 3}}}}
		}
		if got := call("nodes"); !strings.Contains(got, "id1,srv,w,世界,3") {
			t.Errorf("nodes: %q", got)
		}
	})
}
