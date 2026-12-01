package publish

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mudos/internal/gateway"
)

var root = Account{ID: "id-root", Name: "root", Admin: true}

const otherURL = "https://example.com/other.git"

// offer 讓假儲存庫提供一個世界，回傳它的位址
func (e *env) offer(id, version string, c byte) string {
	url := "https://example.com/" + id + ".git"
	e.fetch.publish(url, "main", world(id, version, c))
	return url
}

func (e *env) refused(a Account, req Request, want string) {
	e.t.Helper()
	_, err := e.publish(a, req)
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), want) {
		e.t.Errorf("publish %+v by %s: err = %v, want rejection containing %q", req, a.Name, err, want)
	}
}

func (e *env) loaded(id string) bool {
	_, ok := e.reg.Get(id)
	return ok
}

func (e *env) restart() {
	e.t.Helper()
	e.server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.hub.Shutdown(ctx); err != nil {
		e.t.Fatal(err)
	}
	e.start()
}

// nothingLeft 確認被拒絕的新世界沒有留下任何東西
func (e *env) nothingLeft(id string) {
	e.t.Helper()
	if _, ok := e.entry(id); ok || e.loaded(id) {
		e.t.Errorf("%s was registered or loaded", id)
	}
	for _, dir := range []string{filepath.Join(e.cfg.UploadedDir, id), filepath.Join(e.cfg.DataDir, id)} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			e.t.Errorf("%s exists: %v", dir, err)
		}
	}
}

func TestWorldLimits(t *testing.T) {
	e := newEnv(t)
	if e.manager.cfg.Limits != (Limits{Total: DefaultMaxWorlds, PerAccount: DefaultMaxWorldsPerAccount}) {
		t.Errorf("default limits %+v", e.manager.cfg.Limits)
	}
	e.manager.cfg.Limits = Limits{Total: 4, PerAccount: 1}
	first := e.offer("one", "v1", 'a')
	e.mustPublish(alice, Request{URL: first, Ref: "main"})

	e.refused(alice, Request{URL: e.offer("two", "v1", 'b'), Ref: "main"}, "每個帳號最多 1 個")
	e.nothingLeft("two")

	// 更新不佔新名額
	e.fetch.publish(first, "main", world("one", "v2", 'c'))
	e.mustPublish(alice, Request{WorldID: "one", Ref: "main"})
	e.fetch.publish(first, "main", world("one", "v3", 'd'))
	e.mustPublish(alice, Request{URL: first, Ref: "main"})

	e.mustPublish(bob, Request{URL: e.offer("three", "v1", 'b'), Ref: "main"})
	// 管理者不受單一帳號上限限制
	e.mustPublish(root, Request{URL: e.offer("four", "v1", 'b'), Ref: "main"})
	e.mustPublish(root, Request{URL: e.offer("five", "v1", 'b'), Ref: "main"})
	usage, err := e.manager.Usage(alice)
	if err != nil || usage != (Usage{Total: 4, Used: 4, PerAccount: 1, Owned: 1}) {
		t.Errorf("usage %+v %v", usage, err)
	}
	if usage, _ := e.manager.Usage(root); usage.PerAccount != 0 || usage.Owned != 2 {
		t.Errorf("admin usage %+v", usage)
	}

	// 全伺服器上限對管理者同樣有效，停用的世界也佔名額
	e.refused(root, Request{URL: e.offer("six", "v1", 'b'), Ref: "main"}, "名額已滿")
	if err := e.manager.store.Disable("three", "test"); err != nil {
		t.Fatal(err)
	}
	e.refused(root, Request{URL: e.offer("six", "v1", 'b'), Ref: "main"}, "名額已滿")
	e.nothingLeft("six")

	// 上限調低後，既有世界仍可更新
	e.manager.cfg.Limits = Limits{Total: 1, PerAccount: 1}
	e.fetch.publish(first, "main", world("one", "v4", 'e'))
	e.mustPublish(alice, Request{WorldID: "one", Ref: "main"})
}

func TestTakedownRemovesPlayersAndBlocksTheOwner(t *testing.T) {
	e := newEnv(t)
	e.manager.cfg.Limits = Limits{Total: 3, PerAccount: 1}
	url := e.offer("gamma", "v1", 'a')
	e.mustPublish(alice, Request{URL: url, Ref: "main"})
	inside := e.connect()
	inside.enter("gamma", "LOGON:v1")
	inside.cmd("set treasure", "v1:treasure")
	builtin := e.connect()
	builtin.enter("alpha", "LOGON:builtin")

	if _, err := e.manager.TakeDown(alice, "gamma", "x"); !errors.Is(err, ErrRejected) {
		t.Fatalf("owner could use the admin action: %v", err)
	}
	for _, id := range []string{"alpha", "nothing"} {
		if _, err := e.manager.TakeDown(root, id, "x"); !errors.Is(err, ErrRejected) {
			t.Errorf("takedown of %s: %v", id, err)
		}
	}

	message, err := e.manager.TakeDown(root, "gamma", "違反\n規定")
	if err != nil || !strings.Contains(message, "回到大廳") {
		t.Fatalf("takedown: %q %v", message, err)
	}
	inside.expect("world_left")
	inside.expect("這個世界已被管理者下架")
	builtin.cmd("undisturbed", "builtin:undisturbed")
	if e.loaded("gamma") {
		t.Error("still loaded")
	}
	inside.send(map[string]string{"type": "select_world", "world_id": "gamma"})
	inside.expect("world_error")

	entry, _ := e.entry("gamma")
	if !entry.TakenDown || entry.TakedownReason != "違反 規定" || entry.TakedownBy != "root" ||
		entry.OwnerName != "alice" || entry.Commit != commit('a') || entry.Disabled {
		t.Errorf("entry %+v", entry)
	}

	// 擁有者無法用任何方式清除下架
	e.refused(alice, Request{WorldID: "gamma", Ref: "main"}, "下架")
	e.refused(alice, Request{URL: url, Ref: "main"}, "下架")
	e.fetch.publish(url, "main", world("gamma", "v2", 'b'))
	e.refused(alice, Request{WorldID: "gamma", Ref: "main"}, "下架")
	e.refused(alice, Request{URL: url, Ref: "main"}, "下架")
	// 同一儲存庫改個 world_id 也不行，換帳號亦同
	e.fetch.publish(url, "main", world("gamma2", "v2", 'c'))
	e.refused(alice, Request{URL: url, Ref: "main"}, "下架")
	e.refused(bob, Request{URL: url, Ref: "main"}, "下架")
	e.nothingLeft("gamma2")
	// 下架的世界仍佔名額與 ID
	e.refused(alice, Request{URL: e.offer("delta", "v1", 'd'), Ref: "main"}, "每個帳號最多")
	e.fetch.publish(otherURL, "main", world("gamma", "copy", 'e'))
	e.refused(bob, Request{URL: otherURL, Ref: "main"}, "已被使用")
	if entry, _ := e.entry("gamma"); !entry.TakenDown || entry.Commit != commit('a') {
		t.Fatalf("takedown lost: %+v", entry)
	}
	if got := e.versions("gamma"); got != "a" {
		t.Errorf("versions = %s", got)
	}

	e.restart()
	if e.loaded("gamma") || !e.loaded("alpha") {
		t.Fatal("restart must keep the takedown")
	}

	if _, err := e.manager.Restore(alice, "gamma"); !errors.Is(err, ErrRejected) {
		t.Fatalf("owner could restore: %v", err)
	}
	lobby := e.connect()
	lobby.expect("lobby")
	if message, err := e.manager.Restore(root, "gamma"); err != nil || message != "已恢復上架" {
		t.Fatalf("restore: %q %v", message, err)
	}
	lobby.expect(`"gamma"`)
	lobby.enter("gamma", "LOGON:v1")
	lobby.cmd("look", "v1:treasure") // 存檔保留
	if entry, _ := e.entry("gamma"); entry.TakenDown || entry.TakedownReason != "" || entry.TakedownBy != "" {
		t.Errorf("entry %+v", entry)
	}
	if _, err := e.manager.Restore(root, "gamma"); !errors.Is(err, ErrRejected) {
		t.Errorf("second restore: %v", err)
	}
	// 解除下架後擁有者可以照常更新
	e.fetch.publish(url, "main", world("gamma", "v2", 'b'))
	e.mustPublish(alice, Request{WorldID: "gamma", Ref: "main"})
	e.connect().enter("gamma", "LOGON:v2")
}

// 下架不必等別人下載完，下載完成的版本也不能蓋掉下架
func TestTakedownDuringAPublishIsNotOverwritten(t *testing.T) {
	for name, byURL := range map[string]bool{"by world id": false, "by url": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			url := e.offer("gamma", "v1", 'a')
			e.mustPublish(alice, Request{URL: url, Ref: "main"})
			e.fetch.publish(url, "main", world("gamma", "v2", 'b'))
			e.fetch.block, e.fetch.started = make(chan struct{}), make(chan struct{}, 1)
			req := Request{WorldID: "gamma", Ref: "main"}
			if byURL {
				req = Request{URL: url, Ref: "main"}
			}
			result := make(chan error, 1)
			go func() {
				_, err := e.publish(alice, req)
				result <- err
			}()
			<-e.fetch.started

			done := make(chan error, 1)
			go func() {
				_, err := e.manager.TakeDown(root, "gamma", "now")
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("takedown waited for the download")
			}
			close(e.fetch.block)
			if err := <-result; !errors.Is(err, ErrRejected) {
				t.Fatalf("publish = %v", err)
			}
			if entry, _ := e.entry("gamma"); !entry.TakenDown || entry.Commit != commit('a') {
				t.Errorf("entry %+v", entry)
			}
			if e.loaded("gamma") || e.versions("gamma") != "a" {
				t.Errorf("loaded=%v versions=%s", e.loaded("gamma"), e.versions("gamma"))
			}
		})
	}
}

func TestRestoreWhenTheWorldCannotStart(t *testing.T) {
	e := newEnv(t)
	url := e.offer("gamma", "v1", 'a')
	e.mustPublish(alice, Request{URL: url, Ref: "main"})
	if _, err := e.manager.TakeDown(root, "gamma", ""); err != nil {
		t.Fatal(err)
	}
	if entry, _ := e.entry("gamma"); entry.TakedownReason != "未說明原因" {
		t.Errorf("reason %q", entry.TakedownReason)
	}
	writeFiles(t, filepath.Join(e.cfg.UploadedDir, "gamma", commit('a')), broken("gamma", 'a').files)
	message, err := e.manager.Restore(root, "gamma")
	if err != nil || !strings.Contains(message, "無法啟動") {
		t.Fatalf("restore: %q %v", message, err)
	}
	if strings.Contains(message, e.cfg.UploadedDir) {
		t.Errorf("server path leaked: %q", message)
	}
	entry, _ := e.entry("gamma")
	if entry.TakenDown || !entry.Disabled || e.loaded("gamma") {
		t.Fatalf("entry %+v", entry)
	}

	// 停用中的世界下架後再恢復，不會因此啟動
	if _, err := e.manager.TakeDown(root, "gamma", "again"); err != nil {
		t.Fatal(err)
	}
	if message, err := e.manager.Restore(root, "gamma"); err != nil || !strings.Contains(message, "重新發佈") {
		t.Errorf("restore: %q %v", message, err)
	}
	if entry, _ := e.entry("gamma"); !entry.Disabled {
		t.Errorf("restore cleared the automatic disable: %+v", entry)
	}
	e.fetch.publish(url, "main", world("gamma", "fixed", 'b'))
	e.mustPublish(alice, Request{WorldID: "gamma", Ref: "main"})
	e.connect().enter("gamma", "LOGON:fixed")
}

func TestUploadedWorldsAreLabelled(t *testing.T) {
	e := newEnv(t)
	r := world("gamma", "v1", 'a')
	r.files["manifest.json"] = `{"manifest_version":1,"world_id":"gamma","version":"1.0.0","name":"Alpha","uploaded":false,"publisher":"root@mud.example.com"}`
	e.fetch.publish(repoURL, "main", r)
	e.mustPublish(alice, Request{URL: repoURL, Ref: "main"})
	check := func() {
		t.Helper()
		got := map[string]gateway.WorldInfo{}
		for _, w := range e.reg.List() {
			got[w.WorldID] = w
		}
		if w := got["gamma"]; !w.Uploaded || w.Publisher != "alice" {
			t.Errorf("uploaded world: uploaded=%v publisher=%q", w.Uploaded, w.Publisher)
		}
		if w := got["alpha"]; w.Uploaded || w.Publisher != "" {
			t.Errorf("built-in world: %+v", w)
		}
	}
	check()
	e.restart()
	check()
}

func TestAPIManagement(t *testing.T) {
	a := newAPI(t, ModeAll)
	a.mustPublish(alice, Request{URL: a.offer("gamma", "v1", 'a'), Ref: "main"})
	const takedown, restore = "/api/worlds/takedown", "/api/worlds/restore"
	const body = `{"world_id":"gamma","reason":"spam"}`

	if code, _ := a.do(http.MethodGet, "/api/worlds/uploaded", "", "", "", ""); code != 401 {
		t.Errorf("anonymous list: %d", code)
	}
	if code, out := a.do(http.MethodGet, "/api/worlds/uploaded", "alice", "", "", ""); code != 403 || out["worlds"] != nil {
		t.Errorf("user list: %d %v", code, out)
	}
	for name, c := range map[string]struct {
		method, user, contentType, origin, body string
		want                                    int
	}{
		"anonymous":    {"POST", "", "application/json", "", body, 401},
		"not admin":    {"POST", "alice", "application/json", "", body, 403},
		"cross origin": {"POST", "admin", "application/json", "https://evil.example.com", body, 403},
		"form post":    {"POST", "admin", "text/plain", "", body, 415},
		"GET":          {"GET", "admin", "application/json", "", "", 405},
		"too large":    {"POST", "admin", "application/json", "", `{"reason":"` + strings.Repeat("a", 5000) + `"}`, 400},
		"no world id":  {"POST", "admin", "application/json", "", `{}`, 400},
		"builtin":      {"POST", "admin", "application/json", "", `{"world_id":"alpha"}`, 400},
		"long reason":  {"POST", "admin", "application/json", "", fmt.Sprintf(`{"world_id":"gamma","reason":%q}`, strings.Repeat("字", 201)), 400},
	} {
		for _, path := range []string{takedown, restore} {
			if path == restore && name == "long reason" {
				continue
			}
			if code, out := a.do(c.method, path, c.user, c.contentType, c.origin, c.body); code != c.want {
				t.Errorf("%s %s: %d %v", name, path, code, out)
			}
		}
	}
	if entry, _ := a.entry("gamma"); entry.TakenDown || !a.loaded("gamma") {
		t.Fatal("a refused request changed the world")
	}

	if code, out := a.do("POST", takedown, "admin", "application/json", "", body); code != 200 || out["message"] == "" {
		t.Fatalf("takedown: %d %v", code, out)
	}
	_, list := a.do(http.MethodGet, "/api/worlds/uploaded", "admin", "", "", "")
	if s := fmt.Sprint(list); !strings.Contains(s, "taken_down:true") || !strings.Contains(s, "owner_name:alice") || strings.Contains(s, "id-alice") {
		t.Errorf("admin list: %s", s)
	}
	_, mine := a.do(http.MethodGet, "/api/worlds/mine", "alice", "", "", "")
	if s := fmt.Sprint(mine); !strings.Contains(s, "takedown_reason:spam") || strings.Contains(s, "takedown_by") ||
		!strings.Contains(s, "per_account:1") {
		t.Errorf("owner view: %s", s)
	}
	if code, out := a.do("POST", restore, "admin", "application/json", "", body); code != 200 || !a.loaded("gamma") {
		t.Fatalf("restore: %d %v", code, out)
	}
}

// 關閉上傳是緊急措施之一，管理者此時仍要能下架
func TestAPIManagementStaysWhenUploadsAreOff(t *testing.T) {
	a := newAPI(t, ModeOff)
	a.mustPublish(alice, Request{URL: a.offer("gamma", "v1", 'a'), Ref: "main"})
	if code, _ := a.do("POST", "/api/worlds/takedown", "admin", "application/json", "", `{"world_id":"gamma"}`); code != 200 || a.loaded("gamma") {
		t.Errorf("takedown with uploads off: %d", code)
	}
	if code, _ := a.do(http.MethodGet, "/api/worlds/uploaded", "admin", "", "", ""); code != 200 {
		t.Errorf("list with uploads off: %d", code)
	}
}
