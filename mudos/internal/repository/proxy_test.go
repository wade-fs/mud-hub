package repository

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPublicAddress(t *testing.T) {
	for _, ok := range []string{"8.8.8.8", "140.82.112.3", "2606:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(ok)) {
			t.Errorf("%s rejected", ok)
		}
	}
	for _, bad := range []string{
		"0.0.0.0", "0.1.2.3", "127.0.0.1", "127.8.8.8", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "192.0.0.8", "198.18.0.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "fe80::1", "fc00::1", "fd12::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:8.8.8.8",
		"64:ff9b::a00:1", "2002:a00:1::1", "2001:0:1::1",
	} {
		if publicAddress(netip.MustParseAddr(bad)) {
			t.Errorf("%s accepted", bad)
		}
	}
}

// connect 向代理送出 CONNECT，回傳狀態碼與之後可讀取的連線
func connect(t *testing.T, p *downloadProxy, target string) (int, io.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, r
}

func testProxy(t *testing.T, max int64, addrs []string, dialed *[]netip.AddrPort, payload int) *downloadProxy {
	t.Helper()
	p, err := startProxy(proxyRules{
		maxBytes: max, port: 443, allowed: publicAddress,
		resolve: func(context.Context, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, a := range addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			return out, nil
		},
		dial: func(_ context.Context, a netip.AddrPort) (net.Conn, error) {
			*dialed = append(*dialed, a)
			near, far := net.Pipe()
			go func() {
				defer far.Close()
				_, _ = far.Write(make([]byte, payload))
			}()
			return near, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestProxyDialsOnlyTheCheckedAddress(t *testing.T) {
	var dialed []netip.AddrPort
	p := testProxy(t, 1<<20, []string{"8.8.8.8"}, &dialed, 10)
	if code, _ := connect(t, p, "repo.example.com:443"); code != 200 {
		t.Fatalf("status %d", code)
	}
	if len(dialed) != 1 || dialed[0].String() != "8.8.8.8:443" {
		t.Fatalf("dialed %v", dialed)
	}
}

func TestProxyRefusesPrivateTargetsAndOtherPorts(t *testing.T) {
	for _, c := range []struct {
		addrs  []string
		target string
	}{
		{[]string{"10.0.0.1"}, "repo.example.com:443"},
		{[]string{"8.8.8.8", "127.0.0.1"}, "repo.example.com:443"}, // 任一位址不合格就拒絕
		{[]string{"8.8.8.8"}, "repo.example.com:22"},
		{[]string{"8.8.8.8"}, "repo.example.com:80"},
	} {
		var dialed []netip.AddrPort
		p := testProxy(t, 1<<20, c.addrs, &dialed, 10)
		if code, _ := connect(t, p, c.target); code == 200 || len(dialed) != 0 {
			t.Errorf("%v %s: status %d, dialed %v", c.addrs, c.target, code, dialed)
		}
		if !errors.Is(p.Err(), errBlockedAddress) {
			t.Errorf("%v %s: Err() = %v", c.addrs, c.target, p.Err())
		}
	}
}

func TestProxyRefusesPlainHTTP(t *testing.T) {
	var dialed []netip.AddrPort
	p := testProxy(t, 1<<20, []string{"8.8.8.8"}, &dialed, 10)
	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET http://repo.example.com/ HTTP/1.1\r\nHost: repo.example.com\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusForbidden || len(dialed) != 0 {
		t.Fatalf("status %d, dialed %v", res.StatusCode, dialed)
	}
}

func TestProxyCutsTheDownloadAtTheLimit(t *testing.T) {
	var dialed []netip.AddrPort
	p := testProxy(t, 100_000, []string{"8.8.8.8"}, &dialed, 1_000_000)
	code, body := connect(t, p, "repo.example.com:443")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	n, _ := io.Copy(io.Discard, body)
	if n > 100_000 {
		t.Fatalf("received %d bytes", n)
	}
	if err := p.Err(); !errors.Is(err, ErrRules) || !strings.Contains(err.Error(), "下載量超過上限") {
		t.Fatalf("Err() = %v", err)
	}
}
