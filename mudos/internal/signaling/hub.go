package signaling

import (
	"encoding/json"
	"log"
	"strings"

	"mudos/driver"
	"mudos/internal/gateway"
)

// localSender 標記伺服器端產生的訊息。客戶端訊息的 From 一律被覆寫為其 ID，無法偽造。
const localSender = "local"

type usernameUpdate struct {
	sid     string
	newName string
}

type disconnectEvent struct {
	sid     string
	worldID string
}

type Hub struct {
	clients         map[string]*Client
	register        chan *Client
	unregister      chan *Client
	forward         chan Message
	disconnects     chan disconnectEvent
	usernameUpdates chan usernameUpdate
	remote          chan Message // 遠端節點送入的訊息（瀏覽器無法寫入此 channel）
	ended           chan sessionEnded
	workers         map[string]*worldWorker // 僅限 Run() 的 goroutine 存取
	unloads         chan unloadRequest
	closing         bool // 關機中，不再接受玩家；僅限 Run() 的 goroutine 存取

	registry     gateway.WorldRegistry
	defaultWorld gateway.WorldRuntime
}

// NewHub 建立相容單一 Driver 模式的信令與 WebSocket Hub
func NewHub(d *driver.Driver) *Hub {
	rt := gateway.NewDriverRuntime(gateway.WorldManifest{WorldID: "default"}, d, "")
	reg := gateway.NewRegistry()
	_ = reg.Register(rt)

	h := &Hub{
		clients:         make(map[string]*Client),
		register:        make(chan *Client),
		unregister:      make(chan *Client),
		forward:         make(chan Message, 1024),
		disconnects:     make(chan disconnectEvent, 256),
		usernameUpdates: make(chan usernameUpdate, 256),
		remote:          make(chan Message, 256),
		ended:           make(chan sessionEnded, 256),
		unloads:         make(chan unloadRequest),
		workers:         make(map[string]*worldWorker),
		registry:        reg,
		defaultWorld:    rt,
	}
	h.bindRuntimeCallbacks(rt)
	return h
}

// NewGatewayHub 建立 Multi-World Gateway 共用信令 Hub（支援 select_world / leave_world 路由）
func NewGatewayHub(reg *gateway.Registry) *Hub {
	h := &Hub{
		clients:         make(map[string]*Client),
		register:        make(chan *Client),
		unregister:      make(chan *Client),
		forward:         make(chan Message, 1024),
		disconnects:     make(chan disconnectEvent, 256),
		usernameUpdates: make(chan usernameUpdate, 256),
		remote:          make(chan Message, 256),
		ended:           make(chan sessionEnded, 256),
		unloads:         make(chan unloadRequest),
		workers:         make(map[string]*worldWorker),
		registry:        reg,
	}
	for _, rt := range reg.Runtimes() {
		h.bindRuntimeCallbacks(rt)
	}
	return h
}

func (h *Hub) bindRuntimeCallbacks(rt gateway.WorldRuntime) {
	if rt == nil {
		return
	}
	worldID := rt.WorldID()
	rt.SetCallbacks(
		func(sid, newName string) {
			h.UpdateClientUsername(sid, newName)
		},
		func(sid string) {
			select {
			case h.disconnects <- disconnectEvent{sid: sid, worldID: worldID}:
			default:
			}
		},
		nil,
	)
}

func (h *Hub) sendToClient(client *Client, msg Message) {
	if client == nil {
		return
	}
	client.trySend(msg)
}

func (h *Hub) makeOutputCallback(client *Client, session *worldSession) func(string) {
	return func(mudText string) {
		msg := Message{Type: "mud_text", WorldID: session.worldID, Payload: mudText}
		if strings.HasPrefix(mudText, "__JSON_MSG__") {
			var customMsg Message
			if err := json.Unmarshal([]byte(strings.TrimPrefix(mudText, "__JSON_MSG__")), &customMsg); err == nil {
				msg = customMsg
			}
		} else if strings.HasPrefix(mudText, "__RAW__") {
			msg.Type = "mud_html"
			msg.Payload = strings.TrimPrefix(mudText, "__RAW__")
		}
		session.ifOpen(func() { h.sendToClient(client, msg) })
	}
}

func (h *Hub) worker(worldID string) *worldWorker {
	w, ok := h.workers[worldID]
	if !ok {
		w = newWorldWorker(worldID)
		h.workers[worldID] = w
	}
	return w
}

func (h *Hub) attachWorld(client *Client, rt gateway.WorldRuntime) {
	if client == nil || rt == nil {
		return
	}
	if client.session != nil {
		h.detachWorld(client, true)
	}

	session := &worldSession{rt: rt, worldID: rt.WorldID()}
	client.session = session
	client.WorldID = session.worldID

	// 於 Hub goroutine 複製欄位，worker 不得讀取可變的 Client 狀態
	sid, username, lang := client.ID, client.Username, client.Language
	onOutput := h.makeOutputCallback(client, session)

	h.worker(session.worldID).post(func() {
		if session.closed.Load() {
			return
		}
		pConn, err := rt.AttachSession(sid, username, lang, onOutput, func() {
			session.ifOpen(func() {
				h.sendToClient(client, Message{
					Type:    "world_selected",
					From:    "system",
					To:      sid,
					WorldID: session.worldID,
				})
			})
		})
		if err != nil {
			log.Printf("⚠️ 世界 %s 拒絕了 %s 的連線: %v", session.worldID, username, err)
			h.ended <- sessionEnded{sid: sid, session: session, err: err}
			return
		}
		session.pConn = pConn
	})
}

func (h *Hub) detachWorld(client *Client, notify bool) {
	if client == nil {
		return
	}
	session := client.session
	client.session = nil
	client.WorldID = ""
	if session == nil {
		return
	}

	session.close()
	h.worker(session.worldID).post(func() {
		if session.pConn != nil {
			session.rt.DetachSession(session.pConn)
			session.pConn = nil
		}
	})
	if notify {
		h.sendToClient(client, Message{
			Type:    "world_left",
			From:    "system",
			To:      client.ID,
			WorldID: session.worldID,
		})
	}
}

// withSession 將玩家操作排入其所在世界的 worker
func (h *Hub) withSession(client *Client, fn func(rt gateway.WorldRuntime, pConn *driver.PlayerConnection)) {
	session := client.session
	if session == nil {
		return
	}
	if !h.worker(session.worldID).tryPost(func() {
		if session.pConn != nil {
			fn(session.rt, session.pConn)
		}
	}) {
		h.sendToClient(client, Message{
			Type:    "mud_text",
			From:    "system",
			To:      client.ID,
			WorldID: session.worldID,
			Payload: "⚠️ 世界忙碌中，指令未執行。\r\n",
		})
	}
}

func (h *Hub) saveFile(client *Client, payload string) {
	session := client.session
	if session == nil {
		return
	}
	sid := client.ID
	h.withSession(client, func(rt gateway.WorldRuntime, pConn *driver.PlayerConnection) {
		var saveReq struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(payload), &saveReq); err != nil {
			if drv := rt.Driver(); drv != nil {
				drv.Exec(func() {
					if pConn.Object != nil {
						drv.TellObject(pConn.Object, "❌ 存檔失敗：無效的 JSON 格式\n")
					}
				})
			}
			return
		}
		okCompile, resolvedPath, errMsg := rt.SaveWebFile(pConn, saveReq.Path, saveReq.Content)
		reply := Message{Type: "compile_error", From: "system", To: sid, WorldID: session.worldID, Payload: errMsg}
		if okCompile {
			reply.Type = "compile_success"
			reply.Payload = resolvedPath
		}
		session.ifOpen(func() { h.sendToClient(client, reply) })
	})
}

func (h *Hub) sendLobbyState(client *Client) {
	if h.registry == nil {
		return
	}
	raw, err := json.Marshal(h.registry.List())
	if err != nil {
		return
	}
	h.sendToClient(client, Message{
		Type:    "lobby",
		From:    "system",
		To:      client.ID,
		Payload: string(raw),
	})
}

func (h *Hub) resolveWorld(worldID string) (gateway.WorldRuntime, bool) {
	if h.closing {
		return nil, false
	}
	if worldID == "" {
		if h.defaultWorld != nil {
			return h.defaultWorld, true
		}
		return nil, false
	}
	if h.registry != nil {
		if rt, ok := h.registry.Get(worldID); ok {
			return rt, true
		}
	}
	return nil, false
}

func (h *Hub) Run() {
	for {
		select {
		case upd := <-h.usernameUpdates:
			if client, ok := h.clients[upd.sid]; ok {
				client.Username = upd.newName
			}

		case disc := <-h.disconnects:
			client, ok := h.clients[disc.sid]
			if !ok || client.session == nil || client.session.worldID != disc.worldID {
				continue
			}
			// 通知可能屬於同一客戶端的舊 session，需由 worker 確認目前連線確實已中斷
			sid, session := disc.sid, client.session
			h.worker(session.worldID).post(func() {
				if session.pConn != nil && !session.pConn.IsActive() {
					session.pConn.Shutdown()
					session.pConn = nil
					h.ended <- sessionEnded{sid: sid, session: session}
				}
			})

		case ev := <-h.ended:
			client, ok := h.clients[ev.sid]
			if !ok || client.session != ev.session {
				continue
			}
			client.session = nil
			client.WorldID = ""
			ev.session.close()
			if ev.err != nil {
				h.sendToClient(client, Message{
					Type:    "world_error",
					From:    "system",
					To:      client.ID,
					WorldID: ev.session.worldID,
					Payload: ev.err.Error(),
				})
			} else if h.defaultWorld == nil {
				h.sendToClient(client, Message{
					Type:    "world_left",
					From:    "system",
					To:      client.ID,
					WorldID: ev.session.worldID,
				})
				h.sendLobbyState(client)
			}

		case req := <-h.unloads:
			h.handleUnload(req)

		case msg := <-h.remote:
			h.deliverChatToWorlds(msg.Username, msg.Payload)

		case client := <-h.register:
			h.clients[client.ID] = client

			h.sendToClient(client, Message{
				Type:     "welcome",
				To:       client.ID,
				Username: client.Username,
			})

			if !client.IsP2P {
				if h.closing {
					client.WorldID = ""
					h.sendToClient(client, Message{Type: "world_error", From: "system", To: client.ID, Payload: "server is shutting down"})
				} else if h.defaultWorld != nil {
					h.attachWorld(client, h.defaultWorld)
				} else if client.WorldID != "" {
					if rt, ok := h.resolveWorld(client.WorldID); ok {
						h.attachWorld(client, rt)
					} else {
						invalidID := client.WorldID
						client.WorldID = ""
						h.sendToClient(client, Message{
							Type:    "world_error",
							From:    "system",
							To:      client.ID,
							WorldID: invalidID,
							Payload: "unknown world: " + invalidID,
						})
						h.sendLobbyState(client)
					}
				} else {
					h.sendLobbyState(client)
				}
			}

			for id, peer := range h.clients {
				if id != client.ID {
					h.sendToClient(peer, Message{
						Type:     "peer-joined",
						From:     client.ID,
						To:       id,
						Username: client.Username,
					})
					h.sendToClient(client, Message{
						Type:     "peer-joined",
						From:     id,
						To:       client.ID,
						Username: peer.Username,
					})
				}
			}

			if client.IsP2P {
				// Run() 不可阻塞寫入自己讀取的 channel；佇列已滿時放棄這則通知
				select {
				case h.forward <- Message{Type: "chat", From: localSender, Username: "SYSTEM", Payload: "一個新的 MUD 伺服器節點已加入星際網路。"}:
				default:
				}
			}

		case client := <-h.unregister:
			if _, ok := h.clients[client.ID]; ok {
				delete(h.clients, client.ID)
				h.detachWorld(client, false)
				client.closeSend()
			}

			for id := range h.clients {
				if peer, ok := h.clients[id]; ok {
					h.sendToClient(peer, Message{
						Type:     "peer-left",
						From:     client.ID,
						To:       id,
						Username: client.Username,
					})
				}
			}

		case msg := <-h.forward:
			if sender, ok := h.clients[msg.From]; ok && !sender.IsP2P {
				msg.Username = sender.Username
			}

			switch msg.Type {
			case "select_world":
				client, ok := h.clients[msg.From]
				if !ok || client.IsP2P {
					continue
				}
				targetID := strings.TrimSpace(msg.WorldID)
				if targetID == "" {
					targetID = strings.TrimSpace(msg.Payload)
				}
				rt, found := h.resolveWorld(targetID)
				if !found {
					h.sendToClient(client, Message{
						Type:    "world_error",
						From:    "system",
						To:      client.ID,
						WorldID: targetID,
						Payload: "unknown world: " + targetID,
					})
					continue
				}
				h.attachWorld(client, rt)

			case "leave_world":
				client, ok := h.clients[msg.From]
				if !ok {
					continue
				}
				h.detachWorld(client, true)
				if h.defaultWorld == nil {
					h.sendLobbyState(client)
				}

			case "cmd":
				client, ok := h.clients[msg.From]
				if !ok {
					continue
				}
				input := msg.Payload
				h.withSession(client, func(rt gateway.WorldRuntime, pConn *driver.PlayerConnection) {
					rt.ProcessCommand(pConn, input)
				})

			case "save_file":
				if client, ok := h.clients[msg.From]; ok {
					h.saveFile(client, msg.Payload)
				}

			case "request_edit":
				client, ok := h.clients[msg.From]
				if !ok {
					continue
				}
				input := "edit " + msg.Payload
				h.withSession(client, func(rt gateway.WorldRuntime, pConn *driver.PlayerConnection) {
					rt.ProcessCommand(pConn, input)
				})

			case "close_file":
				if client, ok := h.clients[msg.From]; ok {
					h.withSession(client, func(rt gateway.WorldRuntime, pConn *driver.PlayerConnection) {
						rt.CloseEditor(pConn)
					})
				}

			case "chat":
				if !h.mayRelay(msg.From) {
					continue
				}
				h.deliverChatToWorlds(msg.Username, msg.Payload)
				for id, peer := range h.clients {
					if peer.IsP2P || id != msg.From {
						h.sendToClient(peer, msg)
					}
				}

			default:
				if !h.mayRelay(msg.From) {
					continue
				}
				if peer, ok := h.clients[msg.To]; ok {
					h.sendToClient(peer, msg)
				}
			}
		}
	}
}

// mayRelay 僅允許本機廣播與節點連線轉送 chat 及任意訊息；瀏覽器客戶端一律丟棄。
// 注意：這不是安全邊界，p2p=true 目前由客戶端自行宣告，節點認證屬 Federation 協議範圍。
func (h *Hub) mayRelay(from string) bool {
	if from == localSender {
		return true
	}
	sender, ok := h.clients[from]
	return ok && sender.IsP2P
}

// DeliverRemoteChat 將遠端節點收到的訊息送進所有本機世界。
// 可由任何 goroutine 呼叫。
func (h *Hub) DeliverRemoteChat(sender, content string) {
	h.remote <- Message{Type: "chat", Username: sender, Payload: content}
}

// deliverChatToWorlds 是本機與遠端聊天共用的唯一扇出路徑（僅限 Run() 的 goroutine 呼叫）
func (h *Hub) deliverChatToWorlds(sender, content string) {
	var targets []gateway.WorldRuntime
	if h.closing {
		return
	}
	if h.defaultWorld != nil {
		targets = []gateway.WorldRuntime{h.defaultWorld}
	} else if reg, ok := h.registry.(*gateway.Registry); ok && reg != nil {
		targets = reg.Runtimes()
	}
	for _, rt := range targets {
		if !h.worker(rt.WorldID()).tryPost(func() { rt.ReceiveP2PMessage(sender, content) }) {
			log.Printf("⚠️ 世界 %s 忙碌，丟棄一則跨界訊息", rt.WorldID())
		}
	}
}

func (h *Hub) UpdateClientUsername(id, newName string) {
	select {
	case h.usernameUpdates <- usernameUpdate{sid: id, newName: newName}:
	default:
	}
}

func (h *Hub) BroadcastChat(sender, content string) {
	h.forward <- Message{
		Type:     "chat",
		From:     localSender,
		Username: sender,
		Payload:  content,
	}
}
