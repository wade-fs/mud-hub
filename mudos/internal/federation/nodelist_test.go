package federation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeListReloadAndFailureModes(t *testing.T) {
	a, b := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	for _, denyOnError := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "list")
		if _, err := OpenNodeList(path, denyOnError); err == nil {
			t.Fatal("missing file accepted at startup")
		}
		write := func(content string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("not-a-node-id\n")
		if _, err := OpenNodeList(path, denyOnError); err == nil {
			t.Fatal("malformed file accepted at startup")
		}
		write("# comment\n\n  " + strings.ToUpper(a) + "  # friend\n")
		l, err := OpenNodeList(path, denyOnError)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		l.now = func() time.Time { return now }
		expect := func(id string, listed, ok bool) {
			t.Helper()
			if gotListed, gotOK := l.Lookup(id); gotOK != ok || ok && gotListed != listed {
				t.Errorf("deny=%v lookup: listed=%v ok=%v, want %v %v", denyOnError, gotListed, gotOK, listed, ok)
			}
		}
		expect(a, true, true)
		expect(b, false, true)

		write(b + "\n" + a + "\n")
		expect(b, false, true) // 間隔內不重讀
		now = now.Add(listCheckInterval)
		expect(b, true, true)

		for _, breakIt := range []func(){
			func() { write(b + "\ngarbage line here\n") },
			func() { _ = os.Remove(path) },
		} {
			breakIt()
			now = now.Add(listCheckInterval)
			if denyOnError {
				expect(a, false, false)
				if (NodeFilter{Allow: l}).Admits(a) {
					t.Error("unusable allowlist admitted a node")
				}
			} else {
				expect(a, true, true) // 沿用上次成功的內容
				if (NodeFilter{Block: l}).Admits(a) {
					t.Error("block was lost")
				}
			}
			write(b + "\n" + a + "\n") // 修好後恢復
			now = now.Add(listCheckInterval)
			expect(a, true, true)
		}
	}
}
