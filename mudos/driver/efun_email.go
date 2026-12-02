package driver

import (
	"mudos/internal/emailverify"
	"mudos/object"
)

// emailRegistry 回傳本世界的「email → 角色」對應表；每個 Driver 一份
func (d *Driver) emailRegistry() *emailverify.Registry {
	d.emailRegOnce.Do(func() { d.emailReg = emailverify.NewRegistry(d.Config.DataPath) })
	return d.emailReg
}

func (d *Driver) registerEmailEfuns(obj *object.LPCObject) {
	str := func(v string) object.Object { return &object.String{Value: v} }
	num := func(ok bool) object.Object {
		if ok {
			return &object.Integer{Value: 1}
		}
		return &object.Integer{Value: 0}
	}
	arg := func(args []object.Object, i int) (string, bool) {
		if i >= len(args) {
			return "", false
		}
		s, ok := args[i].(*object.String)
		if !ok {
			return "", false
		}
		return s.Value, true
	}

	// 語法: string email_send_code(string email)
	// 說明: 寄認證碼到 email。回傳 "ok"、"invalid"（地址不正確）、"taken"（本世界已有角色使用這個 email）、
	//       "cooldown"（太快重寄）、"limit"（寄送次數已達上限）或 "unavailable"（伺服器沒有設定寄信）。
	//       信件內容固定，腳本只能指定收件地址。寄送在背景進行，不會卡住世界。
	obj.Vars.Set("email_send_code", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok := arg(args, 0)
		if !ok {
			return str(emailverify.Invalid)
		}
		if d.Config.Email == nil || !d.Config.Email.Available() {
			return str(emailverify.Unavailable)
		}
		if _, valid := emailverify.Canonical(email); !valid {
			return str(emailverify.Invalid)
		}
		if d.emailRegistry().Owner(email) != "" {
			return str("taken")
		}
		return str(d.Config.Email.Send(email))
	}})

	// 語法: int email_verify_code(string email, string code)
	// 說明: 檢查使用者貼上的認證碼。每個碼只能用一次，錯太多次就作廢。
	obj.Vars.Set("email_verify_code", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok1 := arg(args, 0)
		code, ok2 := arg(args, 1)
		return num(ok1 && ok2 && d.Config.Email.Verify(email, code))
	}})

	// 語法: string email_owner(string email)
	// 說明: 本世界已使用這個 email 的角色 ID；沒有時為 ""。地址不正確或對應表讀不到時回傳 "?"（視為已被使用）。
	obj.Vars.Set("email_owner", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok := arg(args, 0)
		if !ok {
			return str("?")
		}
		return str(d.emailRegistry().Owner(email))
	}})

	// 語法: int email_bind(string email, string character_id)
	// 說明: 把 email 登記給本世界的角色。這個 email 已屬於其他角色時回傳 0。請在角色確實存檔後呼叫。
	obj.Vars.Set("email_bind", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok1 := arg(args, 0)
		id, ok2 := arg(args, 1)
		return num(ok1 && ok2 && d.emailRegistry().Bind(email, id))
	}})

	// 語法: int email_release(string character_id)
	// 說明: 取消角色的 email 登記（角色被刪除時呼叫），讓該 email 可以再建角。
	obj.Vars.Set("email_release", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		id, ok := arg(args, 0)
		return num(ok && d.emailRegistry().Release(id))
	}})

	// 語法: int email_is_admin(string email)
	// 說明: email 是否就是伺服器設定的管理者信箱（SUPER_ADMIN_EMAIL）。請只對已通過認證碼驗證的 email 使用。
	obj.Vars.Set("email_is_admin", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok := arg(args, 0)
		return num(ok && d.Config.Email.IsAdmin(email))
	}})

	// 語法: string email_test_code(string email)
	// 說明: 只在測試模式（信件存在記憶體）回傳最後寄出的認證碼；正式伺服器永遠回傳 ""。
	obj.Vars.Set("email_test_code", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		email, ok := arg(args, 0)
		if !ok {
			return str("")
		}
		return str(d.Config.Email.TestCode(email))
	}})
}
