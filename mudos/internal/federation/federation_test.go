package federation

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func newID(t *testing.T) *Identity {
	t.Helper()
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func keys(ids ...*Identity) KeyLookup {
	return func(nodeID string) (ed25519.PublicKey, bool) {
		for _, id := range ids {
			if id.NodeID() == nodeID {
				return id.Public(), true
			}
		}
		return nil, false
	}
}

func chat(t *testing.T, id *Identity, mutate func(*Envelope)) []byte {
	t.Helper()
	env, err := NewEnvelope(Address{WorldID: "alpha"}, Address{NodeID: Broadcast, WorldID: Broadcast}, TypeWorldChat, ChatPayload{Sender: "甲", Text: "哈囉"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&env)
	}
	raw, err := Seal(id, env)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSealAndOpen(t *testing.T) {
	a := newID(t)
	env, err := Open(chat(t, a, nil), keys(a), t0.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var p ChatPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil || p.Text != "哈囉" || env.From.NodeID != a.NodeID() {
		t.Fatalf("env=%+v payload=%+v err=%v", env, p, err)
	}
}

func TestOpenRejects(t *testing.T) {
	a, b := newID(t), newID(t)
	valid := chat(t, a, nil)

	tampered := func(edit func(*Frame)) []byte {
		var f Frame
		if err := json.Unmarshal(valid, &f); err != nil {
			t.Fatal(err)
		}
		edit(&f)
		out, _ := json.Marshal(f)
		return out
	}
	rewriteSender := tampered(func(f *Frame) {
		f.Envelope = []byte(strings.Replace(string(f.Envelope), a.NodeID(), b.NodeID(), 1))
	})

	cases := []struct {
		name string
		raw  []byte
		now  time.Time
		want error
	}{
		{"content changed", tampered(func(f *Frame) {
			f.Envelope = []byte(strings.Replace(string(f.Envelope), "alpha", "omega", 1))
		}), t0, ErrBadSignature},
		{"claims another node", rewriteSender, t0, ErrBadSignature},
		{"signature removed", tampered(func(f *Frame) { f.Signature = nil }), t0, ErrBadSignature},
		{"unknown sender", chat(t, newID(t), nil), t0, ErrUnknownNode},
		{"expired", valid, t0.Add(DefaultTTL), ErrExpired},
		{"from the future", valid, t0.Add(-MaxClockSkew - time.Second), ErrClockSkew},
		{"lifetime too long", chat(t, a, func(e *Envelope) { e.ExpiresAt = t0.Add(MaxTTL + time.Second) }), t0, ErrMalformed},
		{"version", chat(t, a, func(e *Envelope) { e.Version = 2 }), t0, ErrVersion},
		{"type", chat(t, a, func(e *Envelope) { e.Type = "world.exec" }), t0, ErrMalformed},
		{"world id", chat(t, a, func(e *Envelope) { e.To.WorldID = "../etc" }), t0, ErrMalformed},
		{"target", chat(t, a, func(e *Envelope) { e.To.NodeID = "someone" }), t0, ErrMalformed},
		{"message id", chat(t, a, func(e *Envelope) { e.MessageID = "x" }), t0, ErrMalformed},
		{"not json", []byte("nonsense"), t0, ErrMalformed},
		{"oversized", make([]byte, MaxFrameBytes+1), t0, ErrTooLarge},
	}
	for _, c := range cases {
		if _, err := Open(c.raw, keys(a, b), c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: err=%v want %v", c.name, err, c.want)
		}
	}

	// 查到的公鑰與宣稱的 ID 不符時拒絕
	lying := func(string) (ed25519.PublicKey, bool) { return b.Public(), true }
	if _, err := Open(valid, lying, t0); !errors.Is(err, ErrUnknownNode) {
		t.Errorf("mismatched key: %v", err)
	}
	if _, err := Seal(a, Envelope{Payload: json.RawMessage(`"` + strings.Repeat("a", MaxFrameBytes) + `"`)}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized seal: %v", err)
	}
}

func TestReplayCache(t *testing.T) {
	c := NewReplayCache(3, 2)
	env := func(sender, id string) Envelope {
		return Envelope{From: Address{NodeID: sender}, MessageID: id, ExpiresAt: t0.Add(time.Minute)}
	}
	check := func(e Envelope, now time.Time, want error) {
		t.Helper()
		if err := c.Accept(e, now); !errors.Is(err, want) {
			t.Fatalf("%s/%s: err=%v want %v", e.From.NodeID, e.MessageID, err, want)
		}
	}
	check(env("a", "1"), t0, nil)
	check(env("a", "1"), t0, ErrReplay)
	check(env("b", "1"), t0, nil) // 不同寄件者的相同 ID 互不影響
	check(env("a", "2"), t0, nil)
	check(env("c", "1"), t0, ErrReplayFull) // 總量上限
	check(env("a", "1"), t0, ErrReplay)     // 已滿時仍認得重播
	later := t0.Add(2 * time.Minute)
	e := env("c", "1")
	e.ExpiresAt = later.Add(time.Minute)
	check(e, later, nil) // 過期項目被清除後可再接受

	p := NewReplayCache(10, 1)
	if p.Accept(env("a", "1"), t0) != nil || !errors.Is(p.Accept(env("a", "2"), t0), ErrReplayFull) || p.Accept(env("b", "1"), t0) != nil {
		t.Fatal("per-sender limit must not affect other senders")
	}
}

func TestRateLimiter(t *testing.T) {
	r := NewRateLimiter(10, 3)
	for i := 0; i < 3; i++ {
		if !r.Allow(t0) {
			t.Fatalf("burst %d", i)
		}
	}
	if r.Allow(t0) {
		t.Fatal("burst exceeded")
	}
	if !r.Allow(t0.Add(100 * time.Millisecond)) {
		t.Fatal("one token should have refilled")
	}
	if r.Allow(t0) { // 時鐘倒退不得補充
		t.Fatal("clock rollback refilled tokens")
	}
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"哈囉 world":            "哈囉 world",
		"a\x1b[31mb\r\nc\x00": "a［31mbc",
		"__RAW__<img>":        "<img>",
		"__RA__RAW__W__x":     "x",
		"__RA\x00W__y":        "y",
		"__JSON_​MSG__z":      "z",
		"abc‮def g\xffh":      "abcdefgh",
		"__INPUT_HIDDEN__":    "",
		"[領獎|shutdown]":       "［領獎|shutdown］",
	} {
		if got := CleanText(in, 100); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := CleanText("一二三四五", 3); got != "一二三" {
		t.Errorf("truncate: %q", got)
	}
}

func TestHandshake(t *testing.T) {
	hub, node := newID(t), newID(t)
	c, err := NewChallenge(hub)
	if err != nil {
		t.Fatal(err)
	}
	h, err := Answer(node, c, "Hub.Example:443", "我的伺服器\x1b", hub.NodeID())
	if err != nil {
		t.Fatal(err)
	}
	pub, name, err := VerifyHello(h, c, "hub.example:443")
	if err != nil || NodeID(pub) != node.NodeID() || name != "我的伺服器" {
		t.Fatalf("pub=%x name=%q err=%v", pub, name, err)
	}

	// 轉送攻擊：節點連到惡意 Hub，惡意 Hub 轉送真 Hub 的挑戰
	relayed, _ := Answer(node, c, "evil.example", "n", "")
	if _, _, err := VerifyHello(relayed, c, "hub.example:443"); err == nil {
		t.Error("hello signed for another host accepted")
	}
	other, _ := NewChallenge(hub)
	if _, _, err := VerifyHello(h, other, "hub.example:443"); err == nil {
		t.Error("hello replayed against a new challenge accepted")
	}
	if _, err := Answer(node, c, "hub.example", "n", node.NodeID()); err == nil {
		t.Error("pinned hub id mismatch accepted")
	}
	bad := c
	bad.HubKey = node.Public()
	if _, err := Answer(node, bad, "hub.example", "n", ""); err == nil {
		t.Error("challenge without proof of the hub key accepted")
	}
	// 挑戰簽章不能當成 Envelope 簽章使用
	if verify(hub.Public(), "envelope", c.Nonce, c.Signature) {
		t.Error("signature purposes are not separated")
	}
}

func TestIdentityPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "node.key")
	first, err := LoadOrCreateIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info.Mode(), err)
	}
	second, err := LoadOrCreateIdentity(path)
	if err != nil || second.NodeID() != first.NodeID() {
		t.Fatalf("identity changed: %v", err)
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateIdentity(path); err == nil {
		t.Fatal("corrupt key accepted")
	}
	if raw, _ := os.ReadFile(path); string(raw) != "corrupt" {
		t.Fatal("existing key file was overwritten")
	}
}

func TestCheckKeyLocation(t *testing.T) {
	root := t.TempDir()
	world := filepath.Join(root, "data", "alpha")
	if err := os.MkdirAll(world, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(world, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	roots := []string{world, ""}
	for _, p := range []string{filepath.Join(world, "node.key"), filepath.Join(world, "a", "b.key"), filepath.Join(root, "link", "node.key")} {
		if CheckKeyLocation(p, roots) == nil {
			t.Errorf("%s accepted", p)
		}
	}
	for _, p := range []string{filepath.Join(root, "data", "node.key"), filepath.Join(root, "data", "alpha2", "node.key")} {
		if err := CheckKeyLocation(p, roots); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// 同時首次啟動的多個程序必須得到同一把金鑰，且都不失敗
func TestIdentityConcurrentCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.key")
	ids := make(chan string, 16)
	for i := 0; i < cap(ids); i++ {
		go func() {
			id, err := LoadOrCreateIdentity(path)
			if err != nil {
				ids <- err.Error()
				return
			}
			ids <- id.NodeID()
		}()
	}
	first := <-ids
	for i := 1; i < cap(ids); i++ {
		if got := <-ids; got != first {
			t.Errorf("got %s, first %s", got, first)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}
