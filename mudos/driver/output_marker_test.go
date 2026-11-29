package driver

import (
	"testing"
	"time"
)

// LPC 的一般輸出不得靠開頭標記變成 HTML 或其他瀏覽器訊息類型
func TestSendDefusesControlMarkers(t *testing.T) {
	got := make(chan string, 1)
	p := NewPlayerConnection(nil, nil)
	defer p.Shutdown()
	p.OutputCallback = func(s string) { got <- s }
	recv := func() string {
		select {
		case s := <-got:
			return s
		case <-time.After(2 * time.Second):
			t.Fatal("no output")
			return ""
		}
	}

	for in, want := range map[string]string{
		"__RAW__<img>":                   "<img>",
		"__JSON_MSG__{}":                 "{}",
		"__RAW____RAW__<img>":            "<img>",
		"__RAW____JSON_MSG____RAW__x":    "x",
		"__RA__RAW__W__<img>":            "__RA__RAW__W__<img>", // 開頭不是標記
		"說明文字提到 __RAW__ 不受影響":            "說明文字提到 __RAW__ 不受影響",
		`{"ui":"room_view","data":null}`: `{"ui":"room_view","data":null}`,
	} {
		p.Send(in)
		if s := recv(); s != want {
			t.Errorf("Send(%q) = %q, want %q", in, s, want)
		}
	}

	// write_raw 使用的路徑仍可送出 HTML
	p.OutputRaw = true
	p.Send("<b>ok</b>")
	p.OutputRaw = false
	if s := recv(); s != "__RAW__<b>ok</b>" {
		t.Errorf("raw output = %q", s)
	}
	// Driver 內部的控制訊息保留標記
	p.sendControl("__JSON_MSG__{}")
	if s := recv(); s != "__JSON_MSG__{}" {
		t.Errorf("control output = %q", s)
	}
}
