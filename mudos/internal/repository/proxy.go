package repository

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// downloadProxy 是只給單次抓取使用、聽在迴路位址的 CONNECT 代理。
//
// 上傳者提供的位址由 git 連線，git 自己無法限制連到哪裡、下載多少。兩項限制因此放在這裡：
// 只連到指定埠號的公網位址（自行解析並直接連到檢查過的 IP，DNS 改指向內網也無效），
// 以及累計下載量超過上限就中斷。
type downloadProxy struct {
	rules    proxyRules
	received atomic.Int64
	listener net.Listener
	server   *http.Server

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	exceed  bool
	refused error
	closed  bool
}

type proxyRules struct {
	maxBytes int64
	port     uint16
	allowed  func(netip.Addr) bool
	resolve  func(ctx context.Context, host string) ([]netip.Addr, error)
	dial     func(ctx context.Context, address netip.AddrPort) (net.Conn, error)
}

var errBlockedAddress = errors.New("不允許連線到此位址")

// 下列範圍不屬於 netip 的私有、迴路或鏈路本地判斷，但同樣不是一般公網主機，
// 或能被用來間接連到內網（NAT64、6to4、Teredo）。
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
}

// publicAddress 回報 a 是否為可讓上傳者指定的公網位址
func publicAddress(a netip.Addr) bool {
	if !a.IsValid() || a.Is4In6() || a.Zone() != "" || !a.IsGlobalUnicast() ||
		a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func resolveHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func dialAddress(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", address.String())
}

func startProxy(rules proxyRules) (*downloadProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &downloadProxy{rules: rules, listener: listener, conns: map[net.Conn]struct{}{}}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.server.Serve(listener) }()
	return p, nil
}

func (p *downloadProxy) URL() string { return "http://" + p.listener.Addr().String() }

// Close 中斷所有連線
func (p *downloadProxy) Close() {
	_ = p.server.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.conns {
		_ = c.Close()
	}
}

// Err 回傳代理拒絕抓取的原因。git 的錯誤訊息只看得到連線失敗，因此以這裡為準。
func (p *downloadProxy) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exceed {
		return fmt.Errorf("%w: 下載量超過上限 %d 位元組", ErrRules, p.rules.maxBytes)
	}
	if p.refused != nil {
		return fmt.Errorf("%w: %w", ErrRules, p.refused)
	}
	return nil
}

func (p *downloadProxy) refuse(w http.ResponseWriter, err error) {
	p.mu.Lock()
	p.refused = err
	p.mu.Unlock()
	http.Error(w, "refused", http.StatusForbidden)
}

func (p *downloadProxy) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.conns[c] = struct{}{}
	return true
}

// target 解析並檢查位址。主機的任何一個位址不合格就整個拒絕。
func (p *downloadProxy) target(ctx context.Context, hostport string) (netip.AddrPort, error) {
	host, portText, err := net.SplitHostPort(hostport)
	if err != nil {
		return netip.AddrPort{}, errBlockedAddress
	}
	if portText != fmt.Sprint(p.rules.port) {
		return netip.AddrPort{}, fmt.Errorf("%w: 只允許埠號 %d", errBlockedAddress, p.rules.port)
	}
	addrs, err := p.rules.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return netip.AddrPort{}, fmt.Errorf("無法解析主機 %q", host)
	}
	for _, a := range addrs {
		if !p.rules.allowed(a) {
			return netip.AddrPort{}, fmt.Errorf("%w: %q 指向非公網位址", errBlockedAddress, host)
		}
	}
	return netip.AddrPortFrom(addrs[0], p.rules.port), nil
}

func (p *downloadProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		p.refuse(w, fmt.Errorf("%w: 只接受 https", errBlockedAddress))
		return
	}
	address, err := p.target(r.Context(), r.Host)
	if err != nil {
		p.refuse(w, err)
		return
	}
	upstream, err := p.rules.dial(r.Context(), address)
	if err != nil {
		p.refuse(w, fmt.Errorf("無法連線到儲存庫: %w", err))
		return
	}
	defer upstream.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "unsupported", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if !p.track(client) || !p.track(upstream) {
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(upstream, buffered)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(&budgetWriter{proxy: p, out: client}, upstream)
}

// budgetWriter 把下載量計入整次抓取共用的上限
type budgetWriter struct {
	proxy *downloadProxy
	out   io.Writer
}

func (b *budgetWriter) Write(data []byte) (int, error) {
	if b.proxy.received.Add(int64(len(data))) > b.proxy.rules.maxBytes {
		b.proxy.mu.Lock()
		b.proxy.exceed = true
		b.proxy.mu.Unlock()
		return 0, errors.New("download limit exceeded")
	}
	return b.out.Write(data)
}
