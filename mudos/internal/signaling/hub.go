package signaling

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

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
	chats           chan gateway.FederationChat // 跨服聊天（瀏覽器無法寫入此 channel）
	ended           chan sessionEnded
	workers         map[string]*worldWorker // 僅限 Run() 的 goroutine 存取
	unloads         chan unloadRequest
	adds            chan addRequest
	closing         bool // 關機中，不再接受玩家；僅限 Run() 的 goroutine 存取

	auth        Authenticator // nil 表示未啟用平台認證
	checkOrigin func(*http.Request) bool
	// 以下兩欄實作「一個帳號同時只有一個工作階段」：新的工作階段須等
	// 先前者存檔完成才能進入任何世界。僅限 Run() 的 goroutine 存取。
	releasing      map[string]<-chan struct{} // 帳號 ID → 最近一個工作階段
	waiting        map[*worldSession]<-chan struct{}
	ready          chan sessionReady
	releaseTimeout time.Duration

	tokenRequests chan chan []string
	kicks         chan kickRequest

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
		chats:           make(chan gateway.FederationChat, 256),
		ended:           make(chan sessionEnded, 256),
		unloads:         make(chan unloadRequest),
		adds:            make(chan addRequest),
		checkOrigin:     OriginPolicy(nil),
		tokenRequests:   make(chan chan []string),
		kicks:           make(chan kickRequest),
		releasing:       make(map[string]<-chan struct{}),
		waiting:         make(map[*worldSession]<-chan struct{}),
		ready:           make(chan sessionReady),
		releaseTimeout:  defaultReleaseTimeout,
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
		chats:           make(chan gateway.FederationChat, 256),
		ended:           make(chan sessionEnded, 256),
		unloads:         make(chan unloadRequest),
		adds:            make(chan addRequest),
		checkOrigin:     OriginPolicy(nil),
		tokenRequests:   make(chan chan []string),
		kicks:           make(chan kickRequest),
		releasing:       make(map[string]<-chan struct{}),
		waiting:         make(map[*worldSession]<-chan struct{}),
		ready:           make(chan sessionReady),
		releaseTimeout:  defaultReleaseTimeout,
		workers:         make(map[string]*worldWorker),
		registry:        reg,
	}
	for _, rt := range reg.Runtimes() {
		h.bindRuntimeCallbacks(rt)
	}
	return h
}

// SetOriginPolicy 取代預設的同來源檢查。須在接受連線之前呼叫。
func (h *Hub) SetOriginPolicy(check func(*http.Request) bool) { h.checkOrigin = check }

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

	session := &worldSession{rt: rt, worldID: rt.WorldID(), released: make(chan struct{})}
	client.session = session
	client.WorldID = session.worldID

	// 只有平台帳號需要跨世界排序：同一帳號可能在另一個世界或另一條連線上
	var prev <-chan struct{}
	if account := client.Account.ID; account != "" {
		prev = h.releasing[account]
		h.releasing[account] = session.released
	}
	if prev == nil || isClosed(prev) {
		h.postAttach(client, session)
		return
	}
	h.waiting[session] = prev
	h.sendToClient(client, Message{Type: "mud_text", From: "system", To: client.ID, WorldID: session.worldID,
		Payload: "⏳ 正在等待上一個工作階段存檔...\r\n"})
	go h.awaitRelease(client.ID, session, prev, h.releaseTimeout)
}

func (h *Hub) postAttach(client *Client, session *worldSession) {
	session.posted = true
	rt := session.rt
	// 於 Hub goroutine 複製欄位，worker 不得讀取可變的 Client 狀態
	sid, username, lang := client.ID, client.Username, client.Language
	onOutput := h.makeOutputCallback(client, session)
	var identity *driver.PlatformIdentity
	if a := client.Account; a.ID != "" {
		identity = &driver.PlatformIdentity{AccountID: a.ID, Name: a.Name, Admin: a.Admin}
	}

	h.worker(session.worldID).post(func() {
		if session.closed.Load() {
			return
		}
		pConn, err := rt.AttachSession(sid, username, lang, identity, onOutput, func() {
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
			session.release()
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
	if !session.posted {
		// 尚在等待先前的存檔：沒有東西可卸下，但不能讓下一個工作階段跳過等待
		session.releaseAfter(h.waiting[session])
		delete(h.waiting, session)
	} else {
		h.worker(session.worldID).post(func() {
			defer session.release()
			if session.pConn != nil {
				session.rt.DetachSession(session.pConn)
				session.pConn = nil
			}
		})
	}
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
					session.release()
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

		case ev := <-h.ready:
			h.handleReady(ev)

		case reply := <-h.tokenRequests:
			reply <- h.liveTokens()

		case req := <-h.kicks:
			h.handleKick(req)

		case req := <-h.unloads:
			h.handleUnload(req)

		case req := <-h.adds:
			h.handleAdd(req)

		case chat := <-h.chats:
			h.deliverChatToWorlds(chat)

		case client := <-h.register:
			// 一個帳號同時只有一個工作階段：新連線取代舊連線
			if client.Account.ID != "" {
				for _, other := range h.clients {
					if other.Account.ID == client.Account.ID {
						h.drop(other, "session_replaced", "此帳號已在其他地方登入")
					}
				}
			}
			h.clients[client.ID] = client

			h.sendToClient(client, Message{
				Type:     "welcome",
				To:       client.ID,
				Username: client.Username,
			})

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

		case client := <-h.unregister:
			if _, ok := h.clients[client.ID]; ok {
				delete(h.clients, client.ID)
				h.detachWorld(client, false)
				client.closeSend()
			}

		case msg := <-h.forward:
			if sender, ok := h.clients[msg.From]; ok {
				msg.Username = sender.Username
			}

			switch msg.Type {
			case "select_world":
				client, ok := h.clients[msg.From]
				if !ok {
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

			}
		}
	}
}

// DeliverFederationChat 將跨服聊天送進目標世界（本機與遠端訊息的共同路徑）。
// 可由任何 goroutine 呼叫，永不阻塞；佇列已滿時丟棄並回傳 false。
func (h *Hub) DeliverFederationChat(chat gateway.FederationChat) bool {
	select {
	case h.chats <- chat:
		return true
	default:
		return false
	}
}

// deliverChatToWorlds 僅限 Run() 的 goroutine 呼叫
func (h *Hub) deliverChatToWorlds(chat gateway.FederationChat) {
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
		// 單一世界模式的 runtime 以 "default" 註冊，且沒有其他世界可選，因此不過濾
		if h.defaultWorld == nil && chat.ToWorld != "" && chat.ToWorld != "*" && chat.ToWorld != rt.Manifest().WorldID {
			continue
		}
		if !h.worker(rt.WorldID()).tryPost(func() { rt.ReceiveFederationChat(chat) }) {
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
