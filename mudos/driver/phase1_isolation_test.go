package driver

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mudos/object"
)

func newPhase1Driver(t *testing.T, onShutdown func(int)) *Driver {
	t.Helper()
	worldDir, commonDir := setupOverlayDirs(t)
	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "run.c"), `
int beats;
void heart_beat() { beats++; }
int query_beats() { return beats; }
int recurse(int n) { return recurse(n + 1); }
int cross(int n) { return this_object()->cross(n + 1); }
string caught_recurse() { return catch(recurse(0)); }
int spin_while() { while (1) {} return 0; }
int spin_for() { for (;;) {} return 0; }
int spin_do() { do {} while (1); return 0; }
int bounded() { int i, s; for (i = 0; i < 5000; i++) s += 1; return s; }
int depth_ok(int n) { if (n <= 0) return 0; return 1 + depth_ok(n - 1); }
int ok_depth() { return depth_ok(400); }
int mix(int n) { if (n % 499 == 498) return this_object()->mix(n + 1); return mix(n + 1); }
void quit_server() { shutdown(1); }
`)
	d := New(DriverConfig{
		MudLibPath: worldDir, CommonPath: commonDir, DataPath: t.TempDir(),
		MasterFile: "/master.c", HeartBeatTick: time.Hour, OnShutdown: onShutdown,
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	t.Cleanup(d.Stop)
	return d
}

func loadRun(t *testing.T, d *Driver) *object.LPCObject {
	t.Helper()
	obj, err := d.LoadObject("/cmds/run.c")
	if err != nil {
		t.Fatalf("load run.c: %v", err)
	}
	return obj
}

func TestRunawayLPCDoesNotKillProcess(t *testing.T) {
	d := newPhase1Driver(t, nil)
	obj := loadRun(t, d)

	// 合理的迴圈與遞迴不受影響
	for fn, want := range map[string]int64{"bounded": 5000, "ok_depth": 400} {
		res, ok := d.CallFunction(obj, fn, nil).(*object.Integer)
		if !ok || res.Value != want {
			t.Fatalf("%s = %#v, want %d", fn, res, want)
		}
	}

	res, ok := d.CallFunction(obj, "caught_recurse", nil).(*object.String)
	if !ok || !strings.Contains(res.Value, "深度超過上限") {
		t.Fatalf("expected catchable depth error, got %#v", res)
	}

	// 以下呼叫只要能返回、測試程序存活即代表已攔截
	d.CallFunction(obj, "recurse", []object.Object{&object.Integer{Value: 0}})
	d.CallFunction(obj, "cross", []object.Object{&object.Integer{Value: 0}})
	// 物件內遞迴與跨物件呼叫交錯（兩個上限相乘的最壞情況），使用預設最大堆疊
	d.CallFunction(obj, "mix", []object.Object{&object.Integer{Value: 0}})
	for _, fn := range []string{"spin_while", "spin_for", "spin_do"} {
		d.CallFunction(obj, fn, nil)
	}
	if n := len(d.getCallStack()); n != 0 {
		t.Fatalf("call stack not unwound: %d", n)
	}
}

func TestHeartBeatPanicIsContained(t *testing.T) {
	d := newPhase1Driver(t, nil)
	good := loadRun(t, d)
	bad, err := d.CloneObject("/cmds/run.c")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	bad.Vars.Set("heart_beat", &object.Builtin{
		Fn: func(args ...object.Object) object.Object { panic("boom") },
	})
	d.SetHeartBeat(good, true)
	d.SetHeartBeat(bad, true)

	for i := 0; i < 3; i++ {
		d.processHeartBeats()
	}
	d.CallOut(bad, "heart_beat", 0)
	d.CallOut(good, "heart_beat", 0)
	d.processCallOuts()

	if got := d.CallFunction(good, "query_beats", nil).(*object.Integer).Value; got != 4 {
		t.Fatalf("healthy object beats=%d, want 4", got)
	}
	if n := len(d.getCallStack()); n != 0 {
		t.Fatalf("call stack not unwound after panic: %d", n)
	}
}

func TestShutdownHookReplacesProcessExit(t *testing.T) {
	codes := make(chan int, 1)
	d := newPhase1Driver(t, func(code int) { codes <- code })
	d.CallFunction(loadRun(t, d), "quit_server", nil)
	select {
	case code := <-codes:
		if code != 1 {
			t.Fatalf("exit code=%d", code)
		}
	default:
		t.Fatalf("shutdown hook not called")
	}
	time.Sleep(700 * time.Millisecond) // 若仍走 os.Exit，測試程序會在此終止
}

func TestShutdownEndsWritePump(t *testing.T) {
	before := runtime.NumGoroutine()
	conns := make([]*PlayerConnection, 20)
	for i := range conns {
		conns[i] = NewPlayerConnection(nil, nil)
	}
	for _, c := range conns {
		c.Shutdown()
		c.Shutdown() // 可重複呼叫
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before {
		t.Fatalf("goroutines leaked: before=%d after=%d", before, got)
	}
}
