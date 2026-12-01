package driver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mudos/object"
)

// 腳本的 exec()、set_this_player() 會改掉目前玩家。這個改變不可超出所在的進入點：
// 否則之後的排程會被當成那位玩家的動作（寫入權限、管理者判斷都依目前玩家決定）。
func TestCurrentPlayerDoesNotOutliveAnEntryPoint(t *testing.T) {
	lib := t.TempDir()
	for name, src := range map[string]string{
		"master.c": "void create() {}\n",
		// 沒有玩家連線的物件
		"daemon.c": `
void hand_over(object to, object from) { exec(to, from); }
void impersonate(object who) { set_this_player(who); }
`,
		"body.c": "void create() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(lib, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := New(DriverConfig{MudLibPath: lib, DataPath: t.TempDir(), MasterFile: "master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()

	var daemon, from, to *object.LPCObject
	conn := (*PlayerConnection)(nil)
	d.Exec(func() {
		load := func() *object.LPCObject {
			ob, err := d.CloneObject("/body.c")
			if err != nil {
				t.Fatal(err)
			}
			return ob
		}
		from, to = load(), load()
		var err error
		if daemon, err = d.CloneObject("/daemon.c"); err != nil {
			t.Fatal(err)
		}
		conn = NewPlayerConnection(nil, from)
		from.IsInteractive = true
		d.interactiveObjects.Store(from.Filename, conn)
	})
	defer conn.Shutdown()

	for _, tc := range []struct {
		name string
		args []object.Object
	}{
		{"hand_over", []object.Object{to, from}},
		{"impersonate", []object.Object{to}},
	} {
		// 與引擎執行排程的方式相同
		d.CallOut(daemon, tc.name, 0, tc.args...)
		time.Sleep(10 * time.Millisecond)
		d.processCallOuts()
		if p := d.GetCurrentPlayer(); p != nil {
			t.Errorf("%s: current player left behind after the scheduled call: %s", tc.name, p.Object.Filename)
			d.playerContexts.Delete(getGID())
		}
	}
	if conn.Object != to {
		t.Errorf("exec did not move the connection")
	}

	// 進入點原本就有目前玩家時，結束後要還原成原本那一位
	outer := NewPlayerConnection(nil, from)
	defer outer.Shutdown()
	restore := d.setPlayerContext(outer)
	defer restore()
	d.Exec(func() { d.CallFunction(daemon, "impersonate", []object.Object{to}) })
	if d.GetCurrentPlayer() != outer {
		t.Errorf("the previous current player was not restored")
	}
}
