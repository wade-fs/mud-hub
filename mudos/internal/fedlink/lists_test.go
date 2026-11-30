package fedlink

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/driver"
	"mudos/internal/gateway"
)

func nodeID(s *server) string { return s.svc.nodeID }

func peerCount(s *server) (n int) {
	s.drv.Exec(func() { n = len(s.drv.FederationPeers()) })
	return n
}

func waitCount(t *testing.T, s *server, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for peerCount(s) != want {
		if time.Now().After(deadline) {
			t.Fatalf("peers = %d, want %d", peerCount(s), want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func writeList(t *testing.T, path string, ids ...string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(ids, "\n")+"\n# end\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond) // 超過清單的檢查間隔
}

// absent 傳送一則訊息後，以隨後一定會到達的本機訊息確認它沒有出現
func absent(t *testing.T, receiver *player, text string) {
	t.Helper()
	time.Sleep(2 * time.Second)
	receiver.send("fs 本機標記-" + text)
	deadline := time.After(30 * time.Second)
	for {
		select {
		case m := <-receiver.got:
			if strings.Contains(m.Payload, "本機標記-"+text) {
				return
			}
			if strings.Contains(m.Payload, text) {
				t.Fatalf("blocked message delivered: %q", m.Payload)
			}
		case <-deadline:
			t.Fatal("local marker not received")
		}
	}
}

// 接收端清單即時生效，不需重啟或重新連線；Hub 允許清單不擋自己
func TestReceiveListsApplyLive(t *testing.T) {
	dir := t.TempDir()
	block, hubAllow := filepath.Join(dir, "block"), filepath.Join(dir, "hub-allow")
	writeList(t, block)
	writeList(t, hubAllow)
	hubServer := startServer(t, "forgotten-space", "hubsrv", func(addr string) Options {
		return Options{HubHosts: addr, HubAllow: hubAllow, ReceiveBlock: block}
	})
	node := startServer(t, "formosa-saga", "nodesrv", func(string) Options { return Options{URL: "ws://" + hubServer.addr + Path} })

	// 尚未列入 Hub 允許清單的節點無法加入
	time.Sleep(3 * time.Second)
	if n := peerCount(hubServer); n != 0 {
		t.Fatalf("unlisted node visible: %d", n)
	}
	writeList(t, hubAllow, nodeID(node))
	waitPeers(t, hubServer, 1)
	waitPeers(t, node, 1)

	alice := login(t, hubServer, "zzalice", "愛麗絲")
	bob := login(t, node, "zzbob", "小明")
	bob.send("fs 封鎖前")
	alice.until("封鎖前")

	writeList(t, block, nodeID(node))
	waitCount(t, hubServer, 0) // 資訊一併隱藏
	bob.send("fs 封鎖中")
	absent(t, alice, "封鎖中")
	// 封鎖只影響接收：對方仍收得到本機的廣播
	alice.send("fs 單向")
	bob.until("單向")

	writeList(t, block)
	waitPeers(t, hubServer, 1) // 不需重新連線就恢復世界資訊
	bob.send("fs 解除後")
	alice.until("解除後")
}

func TestReceiveAllowlist(t *testing.T) {
	allow := filepath.Join(t.TempDir(), "allow")
	writeList(t, allow)
	hubServer := startServer(t, "formosa-saga", "hubsrv", func(addr string) Options { return Options{HubHosts: addr} })
	node := startServer(t, "formosa-saga", "nodesrv", func(string) Options {
		return Options{URL: "ws://" + hubServer.addr + Path, ReceiveAllow: allow}
	})
	waitPeers(t, hubServer, 1)
	alice := login(t, hubServer, "zzalice", "愛麗絲")
	bob := login(t, node, "zzbob", "小明")
	// 空的允許清單：什麼都不收，但 Hub 的上下線通知照常處理（含 Hub 伺服器自己的節點）
	alice.send("fs 未列入")
	absent(t, bob, "未列入")
	if n := peerCount(node); n != 0 {
		t.Fatalf("peers = %d", n)
	}
	writeList(t, allow, nodeID(hubServer))
	waitPeers(t, node, 1)
	alice.send("fs 已列入")
	bob.until("已列入")
}

func TestStartRefusesBadLists(t *testing.T) {
	data := t.TempDir()
	drv := driver.New(driver.DriverConfig{MudLibPath: t.TempDir(), DataPath: data})
	rt := gateway.NewDriverRuntime(gateway.WorldManifest{WorldID: "x"}, drv, "")
	outside := t.TempDir()
	good := filepath.Join(outside, "good")
	writeList(t, good)
	inside := filepath.Join(data, "list")
	writeList(t, inside)
	bad := filepath.Join(outside, "bad")
	if err := os.WriteFile(bad, []byte("oops\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url := "ws://hub.invalid/federation"
	for name, o := range map[string]Options{
		"allow inside the world":   {URL: url, ReceiveAllow: inside},
		"block inside the world":   {URL: url, ReceiveBlock: inside},
		"hub allow inside":         {HubHosts: "h.invalid", HubAllow: inside},
		"hub block inside":         {HubHosts: "h.invalid", Blocklist: inside},
		"missing allowlist":        {URL: url, ReceiveAllow: filepath.Join(outside, "typo")},
		"missing blocklist":        {URL: url, ReceiveBlock: filepath.Join(outside, "typo")},
		"malformed":                {URL: url, ReceiveBlock: bad},
		"hub allow without hub":    {URL: url, HubAllow: good},
		"lists without federation": {ReceiveBlock: good},
	} {
		o.KeyPath = filepath.Join(outside, "node.key")
		s, err := Start(Config{Options: o, Port: "1", Worlds: []gateway.WorldRuntime{rt}})
		if err == nil {
			s.Stop()
			t.Errorf("%s: accepted", name)
		}
	}
}
