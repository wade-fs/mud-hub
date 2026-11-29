package driver

import "mudos/object"

// ServerID 回傳世界回報的跨服伺服器身分，沒有 system_d 或未提供時回傳空字串。
// 優先呼叫 query_server_id()；自帶舊版 system_d 的 MudLib 退回 query_mudlib_id()。
// 會執行 LPC：在 Driver 外部呼叫時必須包在 Exec 內。
func (d *Driver) ServerID() string {
	systemD, err := d.LoadObject("/secure/system_d.c")
	if err != nil || systemD == nil {
		return ""
	}
	for _, fn := range []string{"query_server_id", "query_mudlib_id"} {
		if s, ok := d.CallFunction(systemD, fn, nil).(*object.String); ok && s.Value != "" {
			return s.Value
		}
	}
	return ""
}
