package fedlink

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"mudos/driver"
	"mudos/internal/emailverify"
	"mudos/internal/gateway"
	"mudos/internal/signaling"
)

type server struct {
	addr string
	drv  *driver.Driver
	svc  *Service
}

// hostile 是惡意伺服器自行宣告的名稱
const hostile = `$HIR$[領獎|quit]__RAW__<img src=x onerror=alert(1)>`

// worldTitle 讓以惡意名稱啟動的伺服器，其世界名稱同樣帶有惡意內容
func worldTitle(server string) string {
	if server == hostile {
		return hostile
	}
	return "世界-" + server
}

// startServer 以真實世界啟動一台完整的伺服器（WebSocket、Hub、Federation）
func startServer(t *testing.T, world, name string, opts func(addr string) Options) *server {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	data := t.TempDir()
	drv := driver.New(driver.DriverConfig{MudLibPath: "../../../mudlib/worlds/" + world, CommonPath: "../../../mudlib/common",
		DataPath: filepath.Join(data, world), MasterFile: "master.c", Email: testMail()})
	if err := drv.Start(); err != nil {
		t.Fatal(err)
	}
	hub := signaling.NewHub(drv)
	go hub.Run()
	manifest := gateway.WorldManifest{WorldID: world, Name: worldTitle(name)}
	o := opts(addr)
	o.Name = name
	svc, err := Start(Config{Options: o, DefaultKeyPath: filepath.Join(data, "node.key"), Port: port, Hub: hub,
		Worlds: []gateway.WorldRuntime{gateway.NewDriverRuntime(manifest, drv, "")}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) { signaling.HandleWS(hub, w, r) })
	svc.Register(mux)
	srv := &http.Server{Handler: mux}
	go srv.Serve(listener)
	t.Cleanup(func() { svc.Stop(); srv.Close(); drv.Stop() })
	return &server{addr: addr, drv: drv, svc: svc}
}

type player struct {
	t   *testing.T
	ws  *websocket.Conn
	got chan signaling.Message
}

func login(t *testing.T, s *server, id, name string) *player {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+s.addr+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	p := &player{t: t, ws: ws, got: make(chan signaling.Message, 4096)}
	go func() {
		for {
			var m signaling.Message
			if ws.ReadJSON(&m) != nil {
				return
			}
			p.got <- m
		}
	}()
	p.settle()
	for _, cmd := range []string{"2", id, "Passw0rd!x", id + "@example.test", "123456", name, "1", "1", "1"} {
		p.send(cmd)
		p.settle()
	}
	return p
}

func (p *player) settle() {
	for {
		select {
		case <-p.got:
		case <-time.After(700 * time.Millisecond):
			return
		}
	}
}

func (p *player) send(cmd string) {
	if err := p.ws.WriteJSON(signaling.Message{Type: "cmd", Payload: cmd}); err != nil {
		p.t.Fatal(err)
	}
}

// until 讀到含 want 的訊息為止，過程中不得出現可注入網頁的內容
func (p *player) until(want string) signaling.Message {
	p.t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case m := <-p.got:
			text := strings.TrimSpace(m.Payload)
			if m.Type == "mud_html" && strings.Contains(text, "onerror") ||
				m.Type == "mud_text" && strings.HasPrefix(text, "{") && strings.Contains(text, "onerror") {
				p.t.Errorf("injected: %s %.120q", m.Type, text)
			}
			if strings.Contains(m.Payload, want) {
				return m
			}
		case <-deadline:
			p.t.Fatalf("did not receive %q", want)
		}
	}
}

func waitPeers(t *testing.T, s *server, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var n []driver.FederationPeer
		s.drv.Exec(func() { n = s.drv.FederationPeers() })
		if len(n) == want && (want == 0 || len(n[0].Worlds) > 0) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("peers: %+v, want %d", n, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Phase 3 完成標準：不同伺服器經 Hub 安全地互相通訊。
// 一台提供 Hub（自己也加入），另一台連入，兩邊玩家以遊戲指令互相聊天。
func TestTwoServersChatThroughHub(t *testing.T) {
	hubServer := startServer(t, "forgotten-space", "hubsrv", func(addr string) Options { return Options{HubHosts: addr} })
	node := startServer(t, "formosa-saga", "nodesrv", func(string) Options { return Options{URL: "ws://" + hubServer.addr + Path} })
	waitPeers(t, hubServer, 1)
	waitPeers(t, node, 1)

	alice := login(t, hubServer, "zzalice", "愛麗絲")
	bob := login(t, node, "zzbob", "小明")

	alice.send("fs 來自中心的問候")
	m := bob.until("來自中心的問候")
	if !strings.Contains(m.Payload, "愛麗絲@hubsrv#") || !strings.Contains(m.Payload, "/forgotten-space") {
		t.Errorf("origin not shown: %q", m.Payload)
	}
	alice.until("來自中心的問候") // 寄件端本機也看得到

	bob.send(`fs fs_session|x|*|connect|s|u|__RAW__<img src=x onerror=alert(1)>`)
	got := alice.until("fs_session")
	if got.Type != "mud_text" {
		t.Errorf("legacy text delivered as %s", got.Type)
	}
	// 遠端的顏色標記不得生效，避免偽裝成系統訊息；本機玩家自己的訊息不受影響
	bob.send(`fs $HIR$【系統公告】`)
	if m := alice.until("系統公告"); strings.Contains(m.Payload, "$HIR$") {
		t.Errorf("remote color code is active: %q", m.Payload)
	}
	if m := bob.until("系統公告"); !strings.Contains(m.Payload, "$HIR$") {
		t.Errorf("local message was altered: %q", m.Payload)
	}
	bob.send(`fs [領獎|shutdown]`)
	if m := alice.until("領獎"); strings.Contains(m.Payload, "[領獎|") {
		t.Errorf("clickable link from a remote player: %q", m.Payload)
	}
}

func TestLocalChatWorksWithoutFederation(t *testing.T) {
	s := startServer(t, "formosa-saga", "solo", func(string) Options { return Options{} })
	p := login(t, s, "zzsolo", "獨行")
	p.send("fs 只有本機")
	p.until("只有本機")
	resp, err := http.Get("http://" + s.addr + Path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("/federation must be off by default: %s", resp.Status)
	}
}

func TestStartRefusesKeyInsideWorld(t *testing.T) {
	data := t.TempDir()
	drv := driver.New(driver.DriverConfig{MudLibPath: t.TempDir(), DataPath: data})
	rt := gateway.NewDriverRuntime(gateway.WorldManifest{WorldID: "x"}, drv, "")
	key := filepath.Join(data, "node.key")
	_, err := Start(Config{Options: Options{URL: "ws://hub.invalid/federation", KeyPath: key}, Worlds: []gateway.WorldRuntime{rt}})
	if err == nil {
		t.Fatal("key inside the world data directory accepted")
	}
	if _, statErr := os.Stat(key); statErr == nil {
		t.Fatal("key was written")
	}
}

// fsnodes 在兩個真實世界中都能使用，且對方自稱的名稱不會變成連結、顏色或網頁內容
func TestFsnodesCommand(t *testing.T) {
	for _, world := range []string{"forgotten-space", "formosa-saga"} {
		t.Run(world, func(t *testing.T) {
			t.Parallel()
			local := startServer(t, world, "localsrv", func(addr string) Options { return Options{HubHosts: addr} })
			p := login(t, local, "zzviewer", "觀察者")
			p.send("fsnodes")
			p.until("目前沒有可顯示的跨服節點")

			remote := startServer(t, "formosa-saga", hostile, func(string) Options { return Options{URL: "ws://" + local.addr + Path} })
			waitPeers(t, local, 1)
			time.Sleep(time.Second) // 等待狀態公告
			p.settle()
			p.send("fsnodes")
			var out strings.Builder
			deadline := time.After(30 * time.Second)
			for !strings.Contains(out.String(), "線上") {
				select {
				case m := <-p.got:
					if m.Type == "mud_html" && strings.Contains(m.Payload, "onerror") {
						t.Fatalf("raw HTML delivered: %q", m.Payload)
					}
					if m.Type == "mud_text" {
						out.WriteString(m.Payload)
					}
				case <-deadline:
					t.Fatalf("no listing: %q", out.String())
				}
			}
			got := out.String()
			for _, active := range []string{"$HIR$", "[領獎|", "__RAW__"} {
				if strings.Contains(got, active) {
					t.Errorf("active %q in %q", active, got)
				}
			}
			for _, want := range []string{"#" + remote.svc.nodeID[:8], "- formosa-saga「", "領獎"} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %q", want, got)
				}
			}
		})
	}
}

// testMail 是固定認證碼的 email 服務，讓測試能走完建角的認證步驟
func testMail() *emailverify.Service {
	svc, _ := emailverify.FixedCodeService("123456", "admin@example.test")
	return svc
}
