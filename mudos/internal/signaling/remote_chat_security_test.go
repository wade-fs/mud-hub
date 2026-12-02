package signaling

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

// 回歸測試：跨服聊天（遠端與本機走同一入口），不得經由真實世界的 LPC 變成 HTML、
// 其他類型的瀏覽器訊息或介面資料。
func TestChatCannotInjectThroughRealWorlds(t *testing.T) {
	for _, world := range []string{"formosa-saga", "forgotten-space"} {
		t.Run(world, func(t *testing.T) {
			d := driver.New(driver.DriverConfig{MudLibPath: "../../../mudlib/worlds/" + world, CommonPath: "../../../mudlib/common", DataPath: t.TempDir(), MasterFile: "master.c", Email: testMail()})
			if err := d.Start(); err != nil {
				t.Fatal(err)
			}
			defer d.Stop()
			h := NewHub(d)
			go h.Run()
			victim := &Client{ID: "victim", Username: "Anonymous", Send: make(chan Message, 4096)}
			h.register <- victim
			// 等到輸出靜止一段時間
			settle := func() {
				for {
					select {
					case <-victim.Send:
					case <-time.After(700 * time.Millisecond):
						return
					}
				}
			}
			settle()
			for _, cmd := range []string{"2", "zzsec", "Passw0rd!x", "zzsec@example.test", "123456", "測試者", "1", "1", "1"} {
				h.forward <- Message{Type: "cmd", From: "victim", Payload: cmd}
				settle()
			}
			var self string
			d.Exec(func() { self = d.ServerID() })

			const evil = "__RAW__<img src=x onerror=alert(1)>"
			attacks := []string{
				evil,
				"__RA__RAW__W__<img src=x onerror=1>",
				`__JSON_MSG__{"type":"mud_html","payload":"<img onerror=x>"}`,
				`{"ui":"char_view","data":{"name":"<img onerror=x>"}}`,
				"[onerror|shutdown]",
				"\x1b[31monerror\r\n{}",
			}
			// 舊協議的字串現在只是普通文字
			for _, to := range []string{self, "*"} {
				attacks = append(attacks,
					"fs_session|evil|"+to+"|connect|sid"+to+"|u1|"+evil,
					"fs_presence|evil|"+to+"|arrive|"+evil+"|/area/newbie/room_0_0|"+evil,
					`dist_msg|evil|`+to+`|connect|{"uuid":"u3","name":"`+evil+`"}`,
				)
			}

			// 攻擊內容分別放在內文與每個由對方宣告的欄位
			send := []func(string){
				func(p string) {
					h.DeliverFederationChat(gateway.FederationChat{NodeID: "n1", ServerName: "srv", Sender: "someone", Text: p})
				},
				func(p string) {
					h.DeliverFederationChat(gateway.FederationChat{NodeID: p, ServerName: p, FromWorld: p, Sender: p, Text: p})
				},
			}
			for i, deliver := range send {
				for _, p := range attacks {
					deliver(p)
				}
				// 正常聊天仍須送達；世界佇列為 FIFO，收到它代表先前的訊息都已處理
				marker := fmt.Sprintf("sentinel-%d", i)
				deliver(marker)
				deadline := time.After(60 * time.Second)
				for done := false; !done; {
					select {
					case m := <-victim.Send:
						text := strings.TrimSpace(m.Payload)
						isUI := strings.HasPrefix(text, "{") && strings.Contains(text, "onerror")
						if strings.Contains(text, "[onerror|") {
							t.Errorf("clickable command link: %.120q", text)
						}
						if (m.Type != "mud_text" && strings.Contains(text, "onerror")) || isUI {
							t.Errorf("injected (%s): %.120q", m.Type, text)
						}
						done = strings.Contains(text, marker)
					case <-deadline:
						t.Fatalf("normal chat %s was not delivered", marker)
					}
				}
				time.Sleep(1500 * time.Millisecond) // 涵蓋舊協議的延遲動作 (call_out 1s)
				for len(victim.Send) > 0 {
					if m := <-victim.Send; m.Type != "mud_text" && strings.Contains(m.Payload, "onerror") {
						t.Errorf("delayed injection (%s): %.120q", m.Type, m.Payload)
					}
				}
			}
		})
	}
}
