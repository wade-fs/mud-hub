package driver

import (
	"strings"

	"mudos/object"
)

// 舊版 MudOS 的 uid/euid 權限模型（manifest 的 engine.mudos_compat）。
//
//   - uid：物件建立時由 master 的 creator_file() 決定，之後只有 export_uid() 能改。
//   - euid：物件自己呼叫 seteuid() 取得，要經過 master 的 valid_seteuid() 同意；
//     valid_read/valid_write 等權限檢查看的是它。沒有呼叫 seteuid() 的物件 euid 是 0。
//   - export_uid(ob)：把呼叫者目前的 euid 交給 ob 當作 uid。
//
// 沒有開啟時，getuid/geteuid 是簡化版（見 registerStubUIDEfuns）。

const legacyRootUID = "Root"

// assignUID 在物件建立後決定它的 uid。master 與 simul_efun 還沒準備好之前建立的物件
// （包括它們自己）一律視為 root。
func (d *Driver) assignUID(ob *object.LPCObject, filename string) {
	if !d.Config.MudOSCompat {
		return
	}
	d.mu.RLock()
	master, ready := d.MasterObject, d.uidReady
	d.mu.RUnlock()
	if !ready || master == nil || ob == master || ob == d.SimulEfunObj {
		ob.UID = legacyRootUID
		return
	}
	file := strings.TrimSuffix(filename, ".c")
	if i := strings.IndexByte(file, '#'); i >= 0 {
		file = file[:i]
	}
	if res, ok := d.CallFunction(master, "creator_file", []object.Object{&object.String{Value: file}}).(*object.String); ok {
		ob.UID = res.Value
	}
}

func uidResult(uid string) object.Object {
	if uid == "" {
		return &object.Integer{Value: 0}
	}
	return &object.String{Value: uid}
}

func (d *Driver) registerMudOSUIDEfuns(obj *object.LPCObject) {
	target := func(args []object.Object) *object.LPCObject {
		if len(args) > 0 {
			if t, ok := args[0].(*object.LPCObject); ok {
				return t
			}
			return nil
		}
		return obj
	}

	// 語法: string getuid(object ob = this_object())
	obj.Vars.Set("getuid", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			t := target(args)
			if t == nil {
				return &object.Integer{Value: 0}
			}
			return uidResult(t.UID)
		},
	})

	// 語法: string geteuid(object ob = this_object())
	obj.Vars.Set("geteuid", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			t := target(args)
			if t == nil {
				return &object.Integer{Value: 0}
			}
			return uidResult(t.EUID)
		},
	})

	// 語法: int seteuid(string euid)  傳入 0 表示放棄 euid
	obj.Vars.Set("seteuid", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			if len(args) < 1 {
				return &object.Integer{Value: 0}
			}
			if _, isStr := args[0].(*object.String); !isStr {
				obj.EUID = ""
				return &object.Integer{Value: 1}
			}
			uid := args[0].(*object.String).Value
			d.mu.RLock()
			master := d.MasterObject
			d.mu.RUnlock()
			if master != nil && master != obj {
				if _, has := master.Vars.Get("valid_seteuid"); has {
					res := d.CallFunction(master, "valid_seteuid", []object.Object{obj, &object.String{Value: uid}})
					if n, ok := res.(*object.Integer); !ok || n.Value == 0 {
						return &object.Integer{Value: 0}
					}
				}
			}
			obj.EUID = uid
			return &object.Integer{Value: 1}
		},
	})

	// 語法: int export_uid(object ob)  把自己的 euid 交給 ob 當 uid
	obj.Vars.Set("export_uid", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			t := target(args)
			if len(args) == 0 || t == nil || obj.EUID == "" {
				return &object.Integer{Value: 0}
			}
			t.UID = obj.EUID
			return &object.Integer{Value: 1}
		},
	})
}
