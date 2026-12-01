// Package fedlink 將 Federation 協議接到本機世界。cmd/mud 與 cmd/fsmud 共用。
package fedlink

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"mudos/driver"
	"mudos/internal/federation"
	"mudos/internal/gateway"
	"mudos/internal/signaling"
)

// Path 是 Hub 端點路徑
const Path = "/federation"

// Options 是命令列選項。全部留空時只有本機世界之間的聊天。
type Options struct {
	HubHosts  string // 非空時提供 Hub：本 Hub 的公開主機名稱，逗號分隔
	URL       string // 要連往的 Hub
	HubID     string // 固定 Hub 公鑰指紋
	KeyPath   string
	Blocklist string
	Name      string

	HubAllow     string
	ReceiveBlock string
	ReceiveAllow string
}

func RegisterFlags(fs *flag.FlagSet) *Options {
	o := &Options{}
	fs.StringVar(&o.HubHosts, "federation-hub", "", "serve a federation hub at /federation; value is its public host[:port] as other servers dial it (comma separated)")
	fs.StringVar(&o.URL, "federation-url", "", "federation hub to join, e.g. wss://hub.example/federation")
	fs.StringVar(&o.HubID, "federation-hub-id", "", "require this hub key fingerprint")
	fs.StringVar(&o.KeyPath, "node-key", "", "server identity key file (created if missing; back it up)")
	fs.StringVar(&o.Blocklist, "federation-blocklist", "", "hub only: file with one blocked node id per line")
	fs.StringVar(&o.HubAllow, "federation-hub-allow", "", "hub only: only node ids listed in this file may join")
	fs.StringVar(&o.ReceiveBlock, "federation-receive-block", "", "ignore chat and info from node ids listed in this file")
	fs.StringVar(&o.ReceiveAllow, "federation-receive-allow", "", "only accept chat and info from node ids listed in this file")
	fs.StringVar(&o.Name, "federation-name", "", "display name of this server (default: server identity of the first world)")
	return o
}

type Config struct {
	Options
	DefaultKeyPath string
	Port           string // 本機監聽埠，供 Hub 伺服器連回自己
	Hub            *signaling.Hub
	Worlds         []gateway.WorldRuntime
}

type Service struct {
	relay  *federation.Relay
	client *federation.Client
	nodeID string // 本機節點 ID；未啟用跨服通訊時為空
}

// startupLockWait 是啟動時等待單一世界執行鎖的上限
const startupLockWait = 5 * time.Second

// Start 依選項啟動 Hub 與節點，並讓各世界的 federation_chat 可用
func Start(cfg Config) (*Service, error) {
	s := &Service{}
	if cfg.HubAllow != "" && cfg.HubHosts == "" {
		return nil, errors.New("-federation-hub-allow requires -federation-hub")
	}
	if (cfg.ReceiveBlock != "" || cfg.ReceiveAllow != "") && cfg.HubHosts == "" && cfg.URL == "" {
		return nil, errors.New("-federation-receive-block/-allow require federation (-federation-url or -federation-hub)")
	}
	if cfg.HubHosts != "" || cfg.URL != "" {
		if err := s.connect(cfg); err != nil {
			s.Stop()
			return nil, err
		}
	}
	for _, rt := range cfg.Worlds {
		s.wire(cfg.Hub, rt)
	}
	return s, nil
}

func (s *Service) connect(cfg Config) error {
	keyPath := cfg.KeyPath
	if keyPath == "" {
		keyPath = cfg.DefaultKeyPath
	}
	if keyPath == "" {
		return errors.New("-node-key is required: there is no data directory to derive it from")
	}
	var roots []string
	var worlds []federation.WorldPayload
	for _, rt := range cfg.Worlds {
		c := rt.Driver().Config
		roots = append(roots, c.MudLibPath, c.CommonPath, c.DataPath, c.LogPath)
		m := rt.Manifest()
		worlds = append(worlds, federation.WorldPayload{WorldID: m.WorldID, Name: m.Name})
	}
	if err := federation.CheckKeyLocation(keyPath, roots); err != nil {
		return err
	}
	// 能寫清單就等於能授權節點，因此清單同樣不得位於腳本可存取之處
	for _, path := range []string{cfg.Blocklist, cfg.HubAllow, cfg.ReceiveBlock, cfg.ReceiveAllow} {
		if path != "" {
			if err := federation.CheckKeyLocation(path, roots); err != nil {
				return fmt.Errorf("federation node list: %w", err)
			}
		}
	}
	openList := func(path string, denyOnError bool) (*federation.NodeList, error) {
		if path == "" {
			return nil, nil
		}
		list, err := federation.OpenNodeList(path, denyOnError)
		if err != nil {
			return nil, fmt.Errorf("federation node list: %w", err)
		}
		return list, nil
	}
	hubAllow, err := openList(cfg.HubAllow, true)
	if err != nil {
		return err
	}
	var filter federation.NodeFilter
	if filter.Block, err = openList(cfg.ReceiveBlock, false); err != nil {
		return err
	}
	if filter.Allow, err = openList(cfg.ReceiveAllow, true); err != nil {
		return err
	}
	identity, err := federation.LoadOrCreateIdentity(keyPath)
	if err != nil {
		return err
	}
	s.nodeID = identity.NodeID()
	log.Printf("🔑 federation: 本機節點 ID %s（金鑰 %s，請備份）", identity.NodeID(), keyPath)

	url, hubID, selfHost := cfg.URL, cfg.HubID, ""
	if cfg.HubHosts != "" {
		var hosts []string
		for _, h := range strings.Split(cfg.HubHosts, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
		if url == "" {
			selfHost = net.JoinHostPort("127.0.0.1", cfg.Port)
			url, hubID = "ws://"+selfHost+Path, identity.NodeID()
		}
		s.relay, err = federation.NewRelay(federation.RelayConfig{
			Identity: identity, Hosts: hosts, SelfHost: selfHost, BlocklistPath: cfg.Blocklist, Allow: hubAllow,
		})
		if err != nil {
			return err
		}
		joining := "開放加入"
		if hubAllow != nil {
			joining = "僅允許清單中的節點"
		}
		log.Printf("🛰️ federation: 提供 Hub 端點 %s（公開名稱 %s，%s）", Path, strings.Join(hosts, ", "), joining)
	}

	name := cfg.Name
	if name == "" && len(cfg.Worlds) > 0 {
		drv := cfg.Worlds[0].Driver()
		named := make(chan string, 1)
		drv.ExecSoon(startupLockWait, func() { named <- drv.ServerID() })
		select {
		case name = <-named:
		default: // 世界忙碌中：不等它
		}
	}

	// OnlineCount 不需要世界執行鎖，卡住的世界不會擋住公告
	status := func() []federation.WorldStatus {
		var out []federation.WorldStatus
		for _, rt := range cfg.Worlds {
			out = append(out, federation.WorldStatus{WorldID: rt.Manifest().WorldID, Online: rt.Driver().OnlineCount()})
		}
		return out
	}

	limit := newInboundLimiter()
	s.client, err = federation.NewClient(federation.ClientConfig{
		Identity: identity, URL: url, HubID: hubID, Name: name, Worlds: worlds, Status: status,
		Accept: filter.Admits,
		Handler: func(in federation.Inbound) {
			if chat, ok := toChat(in); ok && limit.allow(chat.NodeID, time.Now()) {
				cfg.Hub.DeliverFederationChat(chat)
			}
		},
	})
	if err != nil {
		return err
	}
	s.client.Start()
	return nil
}

func toChat(in federation.Inbound) (gateway.FederationChat, bool) {
	if in.Envelope.Type != federation.TypeWorldChat {
		return gateway.FederationChat{}, false
	}
	var p federation.ChatPayload
	if json.Unmarshal(in.Envelope.Payload, &p) != nil || p.Text == "" {
		return gateway.FederationChat{}, false
	}
	return gateway.FederationChat{
		NodeID: in.Envelope.From.NodeID, ServerName: noColor(in.NodeName),
		FromWorld: in.Envelope.From.WorldID, ToWorld: in.Envelope.To.WorldID,
		Sender: noColor(p.Sender), Text: noColor(p.Text),
	}, true
}

// noColor 讓遠端文字中的顏色標記（如 $HIR$）失效，避免偽裝成系統訊息。
// 只用於其他伺服器送來的內容。
func noColor(s string) string { return strings.ReplaceAll(s, "$", "＄") }

// wire 設定一個世界的聊天出口。兩個函式都在世界執行鎖內被呼叫，不得阻塞。
func (s *Service) wire(hub *signaling.Hub, rt gateway.WorldRuntime) {
	drv := rt.Driver()
	worldID := rt.Manifest().WorldID
	drv.ExecSoon(startupLockWait, func() {
		drv.FederationChat = func(sender, text string) bool {
			sender = federation.CleanText(sender, federation.MaxSenderRunes)
			text = federation.CleanText(text, federation.MaxChatRunes)
			if text == "" {
				return false
			}
			local := gateway.FederationChat{ServerName: drv.ServerID(), FromWorld: worldID, Sender: sender, Text: text}
			if !hub.DeliverFederationChat(local) {
				return false
			}
			if s.client != nil {
				err := s.client.Send(federation.Address{NodeID: federation.Broadcast, WorldID: federation.Broadcast},
					worldID, federation.TypeWorldChat, federation.ChatPayload{Sender: sender, Text: text})
				// 未連上 Hub 時只送達本機，屬正常狀況
				if err != nil && !errors.Is(err, federation.ErrNotConnected) {
					log.Printf("⚠️ federation: 聊天未送往其他伺服器: %v", err)
				}
			}
			return true
		}
		drv.FederationPeers = s.peers
	})
}

func (s *Service) peers() []driver.FederationPeer {
	if s.client == nil {
		return nil
	}
	var out []driver.FederationPeer
	for _, n := range s.client.Nodes() {
		p := driver.FederationPeer{NodeID: n.NodeID, Name: n.Name}
		for _, w := range n.Worlds {
			p.Worlds = append(p.Worlds, driver.FederationWorld{WorldID: w.WorldID, Name: w.Name, Online: w.Online})
		}
		out = append(out, p)
	}
	return out
}

// WireWorld 讓伺服器執行中加入的世界能使用聊天。須在玩家能進入該世界之前呼叫。
// 向其他伺服器公告的世界清單與線上人數仍是啟動時的內容。
func (s *Service) WireWorld(hub *signaling.Hub, rt gateway.WorldRuntime) { s.wire(hub, rt) }

// Register 在提供 Hub 時掛上 /federation 端點
func (s *Service) Register(mux *http.ServeMux) {
	if s.relay != nil {
		mux.Handle(Path, s.relay)
	}
}

// Stop 中斷節點與 Hub 的所有連線
func (s *Service) Stop() {
	if s.client != nil {
		s.client.Stop()
	}
	if s.relay != nil {
		s.relay.Close()
	}
}
