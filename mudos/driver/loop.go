// driver/loop.go
package driver

import (
	"log"
	"runtime/debug"
	"time"

	"mudos/object"
)

type ScheduledCall struct {
	Caller   *object.LPCObject
	FuncName string
	Closure  *object.Closure // 🚀 新增：支援直接呼叫閉包
	Args     []object.Object
	FireTime time.Time
}

func (d *Driver) runGameLoop() {
	ticker := time.NewTicker(d.Config.HeartBeatTick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			d.processHeartBeats()
			d.processCallOuts()
		case <-d.shutdownCh:
			return
		}
	}
}

func (d *Driver) processHeartBeats() {
	d.mu.RLock()
	targets := make([]*object.LPCObject, 0, len(d.Heartbeats))
	for obj := range d.Heartbeats {
		if obj != nil {
			targets = append(targets, obj)
		}
	}
	d.mu.RUnlock()

	for _, obj := range targets {
		d.runScheduled("heart_beat", obj, func() {
			d.CallFunction(obj, "heart_beat", nil)
		})
	}
}

// runScheduled 執行一個背景排程呼叫：綁定玩家上下文，並將 panic 限制在該次呼叫內，
// 避免整個程序（含其他世界）因單一物件而終止。
func (d *Driver) runScheduled(op string, obj *object.LPCObject, fn func()) {
	defer func() {
		if rec := recover(); rec != nil {
			name := "<nil>"
			if obj != nil {
				name = obj.Filename
			}
			log.Printf("🛡️ [Driver:%s] recovered panic in %s (%s): %v\n%s",
				d.Config.MudLibPath, op, name, rec, debug.Stack())
		}
	}()
	// 鎖以單次呼叫為單位，讓玩家指令能穿插在排程之間
	d.Exec(func() {
		if conn := d.GetConnectionFromObject(obj); conn != nil {
			restore := d.setPlayerContext(conn)
			defer restore()
		}
		fn()
	})
}

func (d *Driver) CallOut(caller *object.LPCObject, funcName string, delay time.Duration, args ...object.Object) {
	fireTime := time.Now().Add(delay)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.CallOuts = append(d.CallOuts, &ScheduledCall{
		Caller: caller, FuncName: funcName, Args: args, FireTime: fireTime,
	})
}

// 🚀 新增：支援閉包排程
func (d *Driver) CallOutClosure(caller *object.LPCObject, closure *object.Closure, delay time.Duration, args ...object.Object) {
	fireTime := time.Now().Add(delay)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.CallOuts = append(d.CallOuts, &ScheduledCall{
		Caller: caller, Closure: closure, Args: args, FireTime: fireTime,
	})
}

func (d *Driver) processCallOuts() {
	now := time.Now()
	d.mu.Lock()
	var pending, ready []*ScheduledCall
	for _, call := range d.CallOuts {
		if now.After(call.FireTime) || now.Equal(call.FireTime) {
			ready = append(ready, call)
		} else {
			pending = append(pending, call)
		}
	}
	d.CallOuts = pending
	d.mu.Unlock()
	for _, call := range ready {
		d.runScheduled("call_out", call.Caller, func() {
			if call.Closure != nil {
				d.ExecuteCallback(call.Caller, call.Closure, call.Args)
			} else {
				d.CallFunction(call.Caller, call.FuncName, call.Args)
			}
		})
	}
}

func (d *Driver) SetHeartBeat(obj *object.LPCObject, enable bool) {
	if obj == nil || obj.IsDestructed {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if enable {
		d.Heartbeats[obj] = true
	} else {
		delete(d.Heartbeats, obj)
	}
}

func (d *Driver) runCleanUpLoop() {
	ticker := time.NewTicker(d.Config.CleanUpInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			d.processCleanUp()
		case <-d.shutdownCh:
			return
		}
	}
}

func (d *Driver) processCleanUp() {
	d.mu.Lock()
	objs := make([]*object.LPCObject, 0, len(d.ObjectTable))
	for _, obj := range d.ObjectTable {
		if obj != nil {
			objs = append(objs, obj)
		}
	}
	d.mu.Unlock()

	for _, obj := range objs {
		d.runScheduled("clean_up", obj, func() {
			// 如果是 Master Object 或正在線上的玩家，不清理
			if obj == d.MasterObject || obj.IsInteractive {
				return
			}
			// 呼叫 LPC 層級的 clean_up(inherited_count)
			// 這裡傳入 0 代表目前不追蹤繼承計數 (或是可以簡單實作)
			// 是否銷毀由 LPC 的 clean_up 決定（已銷毀的物件 CallFunction 會略過）
			d.CallFunction(obj, "clean_up", []object.Object{&object.Integer{Value: 0}})
		})
	}
}
