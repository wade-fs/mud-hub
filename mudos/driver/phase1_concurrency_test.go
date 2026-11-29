package driver

import (
	"sync"
	"testing"
	"time"

	"mudos/object"
)

// 排程與指令同時操作同一批物件。需以 -race 執行才能偵測資料競爭。
func TestSchedulerAndCommandsAreSerialized(t *testing.T) {
	d := newPhase1Driver(t, nil)
	obj := loadRun(t, d)
	d.SetHeartBeat(obj, true)

	const rounds = 200
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			d.processHeartBeats()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			d.CallOut(obj, "heart_beat", 0)
			d.processCallOuts()
			d.processCleanUp()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			d.Exec(func() { d.CallFunction(obj, "heart_beat", nil) })
		}
	}()
	wg.Wait()

	var got int64
	d.Exec(func() { got = d.CallFunction(obj, "query_beats", nil).(*object.Integer).Value })
	// 若呼叫有交錯，beats++ 會遺失更新
	if got < 2*rounds {
		t.Fatalf("beats=%d, want at least %d", got, 2*rounds)
	}
}

// 某世界的 LPC 佔住執行鎖時，另一個世界的指令與排程照常進行
func TestExecLockIsPerWorld(t *testing.T) {
	a, b := newPhase1Driver(t, nil), newPhase1Driver(t, nil)
	objB := loadRun(t, b)
	b.SetHeartBeat(objB, true)

	held, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go a.Exec(func() { close(held); <-release })
	<-held

	done := make(chan struct{})
	go func() {
		b.processHeartBeats()
		b.Exec(func() { b.CallFunction(objB, "query_beats", nil) })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("world B blocked by world A")
	}
}
