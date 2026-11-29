package driver

import (
	"mudos/evaluator"
	"mudos/object"
)

// FederationPeer 是另一台在線的伺服器。名稱與世界資訊由對方自行宣告。
type FederationPeer struct {
	NodeID string
	Name   string
	Worlds []FederationWorld
}

type FederationWorld struct {
	WorldID string
	Name    string
	Online  int
}

func (d *Driver) registerFederationEfuns(obj *object.LPCObject) {
	// 語法: int federation_chat(string text)
	// 說明: 以目前玩家的身分送出跨服聊天（本機各世界與已連線的其他伺服器）。
	// 寄件者名稱由 Driver 取自玩家物件，LPC 無法指定。沒有目前玩家時回傳 0。
	// 範例: federation_chat("哈囉");
	obj.Vars.Set("federation_chat", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			result := func(ok bool) object.Object {
				if ok {
					return &object.Integer{Value: 1}
				}
				return &object.Integer{Value: 0}
			}
			if len(args) < 1 || d.FederationChat == nil {
				return result(false)
			}
			content, ok := args[0].(*object.String)
			p := d.GetCurrentPlayer()
			if !ok || content.Value == "" || p == nil || p.Object == nil {
				return result(false)
			}
			sender := p.Username
			if name, ok := d.CallFunction(p.Object, "query_name", nil).(*object.String); ok && name.Value != "" {
				sender = name.Value
			}
			return result(d.FederationChat(sender, content.Value))
		},
	})

	// 語法: mapping *federation_nodes()
	// 說明: 列出在線的其他伺服器: ({ ([ "node_id":, "name":, "worlds": ({ ([ "world_id":, "name":, "online": ]) }) ]) })
	// 名稱由對方自行宣告，只有 node_id 經過認證。
	obj.Vars.Set("federation_nodes", &object.Builtin{
		Fn: func(args ...object.Object) object.Object {
			list := &object.Array{Elements: []object.Object{}}
			if d.FederationPeers == nil {
				return list
			}
			for _, peer := range d.FederationPeers() {
				worlds := &object.Array{Elements: []object.Object{}}
				for _, w := range peer.Worlds {
					worlds.Elements = append(worlds.Elements, stringKeyMapping(map[string]object.Object{
						"world_id": &object.String{Value: w.WorldID},
						"name":     &object.String{Value: w.Name},
						"online":   &object.Integer{Value: int64(w.Online)},
					}))
				}
				list.Elements = append(list.Elements, stringKeyMapping(map[string]object.Object{
					"node_id": &object.String{Value: peer.NodeID},
					"name":    &object.String{Value: peer.Name},
					"worlds":  worlds,
				}))
			}
			return list
		},
	})

	// 語法: void p2p_broadcast(string content, ...)
	// 說明: 已停用，不做任何事。舊跨服協議沒有認證，已移除；
	// 保留名稱只為讓仍呼叫它的舊腳本照常執行。聊天請改用 federation_chat。
	obj.Vars.Set("p2p_broadcast", &object.Builtin{
		Fn: func(args ...object.Object) object.Object { return evaluator.NilValue },
	})
}

func stringKeyMapping(values map[string]object.Object) *object.Mapping {
	m := &object.Mapping{Pairs: make(map[object.HashKey]object.HashPair)}
	for k, v := range values {
		key := &object.String{Value: k}
		m.Pairs[key.HashKey()] = object.HashPair{Key: key, Value: v}
	}
	return m
}
