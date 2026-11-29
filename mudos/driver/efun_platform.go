package driver

import "mudos/object"

// PlatformIdentity 是通過平台認證的身分
type PlatformIdentity struct {
	AccountID string
	Name      string
	Admin     bool
}

// PlatformCharacters 存取平台保存的「帳號 → 本世界角色」對應。
// 世界 ID 由伺服器固定，腳本無法指定其他世界。在世界執行鎖內呼叫。
type PlatformCharacters struct {
	Character func(accountID string) (string, error)
	Bind      func(accountID, characterID string) error
}

// platformIdentity 回傳目前玩家的平台身分；世界不支援或未認證時為 nil
func (d *Driver) platformIdentity() *PlatformIdentity {
	if d.Platform == nil {
		return nil
	}
	if p := d.GetCurrentPlayer(); p != nil {
		return p.Platform
	}
	return nil
}

func (d *Driver) registerPlatformEfuns(obj *object.LPCObject) {
	str := func(name string, get func(*PlatformIdentity) string) {
		obj.Vars.Set(name, &object.Builtin{Fn: func(...object.Object) object.Object {
			if id := d.platformIdentity(); id != nil {
				return &object.String{Value: get(id)}
			}
			return &object.String{Value: ""}
		}})
	}
	flag := func(ok bool) object.Object {
		if ok {
			return &object.Integer{Value: 1}
		}
		return &object.Integer{Value: 0}
	}

	// 語法: string query_platform_account()
	// 說明: 目前玩家的平台帳號 ID；未啟用平台認證或本世界不支援時為 ""。
	str("query_platform_account", func(id *PlatformIdentity) string { return id.AccountID })

	// 語法: string query_platform_name()
	// 說明: 目前玩家的平台帳號名稱。
	str("query_platform_name", func(id *PlatformIdentity) string { return id.Name })

	// 語法: int query_platform_admin()
	// 說明: 目前玩家是否列於伺服器的管理者設定 (-admins)。
	obj.Vars.Set("query_platform_admin", &object.Builtin{Fn: func(...object.Object) object.Object {
		id := d.platformIdentity()
		return flag(id != nil && id.Admin)
	}})

	// 語法: string query_platform_character()
	// 說明: 目前平台帳號在本世界綁定的角色 ID；沒有時為 ""。
	str("query_platform_character", func(id *PlatformIdentity) string {
		character, err := d.Platform.Character(id.AccountID)
		if err != nil {
			return ""
		}
		return character
	})

	// 語法: int bind_platform_character(string character_id)
	// 說明: 將角色綁定給目前平台帳號。角色已屬他人或帳號在本世界已有其他角色時回傳 0。
	obj.Vars.Set("bind_platform_character", &object.Builtin{Fn: func(args ...object.Object) object.Object {
		id := d.platformIdentity()
		if id == nil || len(args) < 1 {
			return flag(false)
		}
		character, ok := args[0].(*object.String)
		return flag(ok && d.Platform.Bind(id.AccountID, character.Value) == nil)
	}})
}
