package signaling

import (
	"strings"
	"testing"
	"time"
)

// 共用的 say：任何語言的指令詞都一樣；NPC 用 catch_tell 要求的格式聽到（任務與關鍵字
// 回應依它運作），說話者自己只看到一次。
func TestSayInAnyLanguageReachesNPCsAndEchoesOnce(t *testing.T) {
	h := templateWorldHub(t, map[string]string{
		"npc/probe.c": `
inherit "/std/npc.c";
void catch_tell(string msg) {
    if (this_player()) tell_object(this_player(), "NPC-HEARD[" + trim(msg) + "]\n");
}
`,
		"cmds/cmd_zzprobe.c": `
inherit "/std/object.c";
string *query_verbs() { return ({ "zzprobe" }); }
string query_category() { return "General"; }
int main(object me, string verb, string arg) {
    object npc = clone_object("/npc/probe.c");
    npc->move(environment(me));
    write("PROBE-READY\n");
    return 1;
}
`,
	})
	c := joinAs(h, "speaker", "account-speaker", "fresh")
	// collect 回傳指令之後一段時間內收到的文字（不含側欄資料）
	collect := func() []string {
		var lines []string
		quiet := time.NewTimer(3 * time.Second)
		defer quiet.Stop()
		for {
			select {
			case m := <-c.Send:
				if m.Type == "mud_text" && !strings.HasPrefix(m.Payload, "{") {
					lines = append(lines, m.Payload)
				}
				quiet.Reset(1500 * time.Millisecond)
			case <-quiet.C:
				return lines
			}
		}
	}
	send := func(line string) string {
		h.forward <- Message{Type: "cmd", From: c.ID, Payload: line}
		return strings.Join(collect(), "\n")
	}
	collect()
	for _, line := range []string{"newbie", "Secret-123", "Secret-123", "newbie@example.test", "123456"} {
		send(line)
	}
	if out := send("zzprobe"); !strings.Contains(out, "PROBE-READY") {
		t.Fatalf("probe not placed: %q", out)
	}
	for i, command := range []string{"say ", "說 ", "说 ", "\" ", "'"} {
		word := "我有勇氣" + strings.Repeat("!", i+1)
		out := send(command + word)
		if !strings.Contains(out, "說：「"+word+"」]") {
			t.Errorf("%q: NPC did not hear it in the expected form: %q", command, out)
		}
		own := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, word) && !strings.Contains(line, "NPC-HEARD") {
				own++
			}
		}
		if own != 1 {
			t.Errorf("%q: speaker sees the line %d times: %q", command, own, out)
		}
	}
	if out := send("emote 揮手示意"); strings.Count(out, "揮手示意") != 1 {
		t.Errorf("emote echoed %d times: %q", strings.Count(out, "揮手示意"), out)
	}
}
