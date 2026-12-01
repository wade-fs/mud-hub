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
	"mudos/internal/repository"
)

var root = Account{ID: "id-root", Name: "root", Admin: true}

const otherURL = "https://github.com/someone/other"

// offer 讓假儲存庫提供一個世界，回傳它的位址。每個世界預設屬於不同作者
func (e *env) offer(id, version string, c byte) string {
	return e.offerBy("author-"+id, id, version, c)
}

func (e *env) offerBy(author, id, version string, c byte) string {
	url := "https://github.com/" + author + "/" + id
	e.fetch.publish(url, world(id, version, c))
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
	if e.manager.cfg.Limits != (Limits{Total: DefaultMaxWorlds, PerAuthor: DefaultMaxWorldsPerAuthor}) {
		t.Errorf("default limits %+v", e.manager.cfg.Limits)
	}
	e.manager.cfg.Limits = Limits{Total: 4, PerAuthor: 1}
	first := e.offerBy("carol", "one", "v1", 'a')
	e.mustPublish(alice, Request{URL: first})

	// 名額算在儲存庫擁有者身上，換一個人來提交也一樣
	e.refused(alice, Request{URL: e.offerBy("carol", "two", "v1", 'b')}, "作者 carol 最多併入 1 個")
	e.refused(bob, Request{URL: e.offerBy("carol", "two", "v1", 'b')}, "作者 carol 最多併入 1 個")
	e.nothingLeft("two")
	// 同一個人可以併入不同作者的世界
	e.mustPublish(alice, Request{URL: e.offerBy("dave", "three", "v1", 'b')})

	// 更新不佔新名額
	e.fetch.publish(first, world("one", "v2", 'c'))
	e.mustPublish(alice, Request{WorldID: "one"})
	e.fetch.publish(first, world("one", "v3", 'd'))
	e.mustPublish(bob, Request{URL: first})

	// 管理者併入時不受單一作者上限限制
	e.mustPublish(root, Request{URL: e.offerBy("carol", "four", "v1", 'b')})
	e.mustPublish(root, Request{URL: e.offerBy("carol", "five", "v1", 'b')})
	usage, err := e.manager.Usage(alice)
	if err != nil || usage != (Usage{Total: 4, Used: 4, PerAuthor: 1}) {
		t.Errorf("usage %+v %v", usage, err)
	}
	if usage, _ := e.manager.Usage(root); usage.PerAuthor != 0 {
		t.Errorf("admin usage %+v", usage)
	}

	// 全伺服器上限對管理者同樣有效，停用的世界也佔名額
	e.refused(root, Request{URL: e.offer("six", "v1", 'b')}, "名額已滿")
	if err := e.manager.store.Disable("three", "test"); err != nil {
		t.Fatal(err)
	}
	e.refused(root, Request{URL: e.offer("six", "v1", 'b')}, "名額已滿")
	e.nothingLeft("six")

	// 上限調低後，既有世界仍可更新
	e.manager.cfg.Limits = Limits{Total: 1, PerAuthor: 1}
	e.fetch.publish(first, world("one", "v4", 'e'))
	e.mustPublish(alice, Request{WorldID: "one"})
}

func TestTakedownRemovesPlayersAndBlocksUpdates(t *testing.T) {
	e := newEnv(t)
	e.manager.cfg.Limits = Limits{Total: 3, PerAuthor: 1}
	url := e.offerBy("carol", "gamma", "v1", 'a')
	e.mustPublish(alice, Request{URL: url})
	inside := e.connect()
	inside.enter("gamma", "LOGON:v1")
	inside.cmd("set treasure", "v1:treasure")
	builtin := e.connect()
	builtin.enter("alpha", "LOGON:builtin")

	if _, err := e.manager.TakeDown(alice, "gamma", "x"); !errors.Is(err, ErrRejected) {
		t.Fatalf("non-admin could use the admin action: %v", err)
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
		entry.Author != "carol" || entry.ImportedBy != "alice" || entry.Commit != commit('a') || entry.Disabled {
		t.Errorf("entry %+v", entry)
	}

	// 更新無法用任何方式清除下架
	e.refused(alice, Request{WorldID: "gamma"}, "下架")
	e.refused(alice, Request{URL: url}, "下架")
	e.fetch.publish(url, world("gamma", "v2", 'b'))
	e.refused(alice, Request{WorldID: "gamma"}, "下架")
	e.refused(alice, Request{URL: url}, "下架")
	// 同一儲存庫改個 world_id 也不行，換人提交亦同
	e.fetch.publish(url, world("gamma2", "v2", 'c'))
	e.refused(alice, Request{URL: url}, "下架")
	e.refused(bob, Request{URL: url}, "下架")
	e.nothingLeft("gamma2")
	// 下架的世界仍佔名額與 ID
	e.refused(alice, Request{URL: e.offerBy("carol", "delta", "v1", 'd')}, "最多併入")
	e.fetch.publish(otherURL, world("gamma", "copy", 'e'))
	e.refused(bob, Request{URL: otherURL}, "已被使用")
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
		t.Fatalf("non-admin could restore: %v", err)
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
	// 解除下架後照常更新
	e.fetch.publish(url, world("gamma", "v2", 'b'))
	e.mustPublish(alice, Request{WorldID: "gamma"})
	e.connect().enter("gamma", "LOGON:v2")
}

// 下架不必等別人下載完，下載完成的版本也不能蓋掉下架
func TestTakedownDuringAPublishIsNotOverwritten(t *testing.T) {
	for name, byURL := range map[string]bool{"by world id": false, "by url": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			url := e.offer("gamma", "v1", 'a')
			e.mustPublish(alice, Request{URL: url})
			e.fetch.publish(url, world("gamma", "v2", 'b'))
			e.fetch.block, e.fetch.started = make(chan struct{}), make(chan struct{}, 1)
			req := Request{WorldID: "gamma"}
			if byURL {
				req = Request{URL: url}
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
	e.mustPublish(alice, Request{URL: url})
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
	if message, err := e.manager.Restore(root, "gamma"); err != nil || !strings.Contains(message, "更新後才會啟動") {
		t.Errorf("restore: %q %v", message, err)
	}
	if entry, _ := e.entry("gamma"); !entry.Disabled {
		t.Errorf("restore cleared the automatic disable: %+v", entry)
	}
	e.fetch.publish(url, world("gamma", "fixed", 'b'))
	e.mustPublish(alice, Request{WorldID: "gamma"})
	e.connect().enter("gamma", "LOGON:fixed")
}

func TestUploadedWorldsAreLabelled(t *testing.T) {
	e := newEnv(t)
	r := world("gamma", "v1", 'a')
	r.files["manifest.json"] = `{"manifest_version":1,"world_id":"gamma","version":"1.0.0","name":"Alpha","uploaded":false,"author":"root","publish":"mud.example.com"}`
	e.fetch.publish(repoURL, r)
	e.mustPublish(alice, Request{URL: repoURL})
	check := func() {
		t.Helper()
		got := map[string]gateway.WorldInfo{}
		for _, w := range e.reg.List() {
			got[w.WorldID] = w
		}
		// 作者是儲存庫擁有者，不是提交者，manifest 也無法指定
		if w := got["gamma"]; !w.Uploaded || w.Author != "writer" {
			t.Errorf("uploaded world: uploaded=%v author=%q", w.Uploaded, w.Author)
		}
		if w := got["alpha"]; w.Uploaded || w.Author != "" {
			t.Errorf("built-in world: %+v", w)
		}
	}
	check()
	e.restart()
	check()
}

func TestAPIManagement(t *testing.T) {
	a := newAPI(t, ModeAll)
	a.mustPublish(alice, Request{URL: a.offer("gamma", "v1", 'a')})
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
	if s := fmt.Sprint(list); !strings.Contains(s, "taken_down:true") || !strings.Contains(s, "author:author-gamma") || !strings.Contains(s, "imported_by:alice") || strings.Contains(s, "id-alice") {
		t.Errorf("admin list: %s", s)
	}
	_, mine := a.do(http.MethodGet, "/api/worlds/publishing", "alice", "", "", "")
	if s := fmt.Sprint(mine); !strings.Contains(s, "takedown_reason:spam") || strings.Contains(s, "takedown_by") ||
		strings.Contains(s, "imported_by") || !strings.Contains(s, "per_author:1") {
		t.Errorf("owner view: %s", s)
	}
	if code, out := a.do("POST", restore, "admin", "application/json", "", body); code != 200 || !a.loaded("gamma") {
		t.Fatalf("restore: %d %v", code, out)
	}
}

// 關閉上傳是緊急措施之一，管理者此時仍要能下架
func TestAPIManagementStaysWhenUploadsAreOff(t *testing.T) {
	a := newAPI(t, ModeOff)
	a.mustPublish(alice, Request{URL: a.offer("gamma", "v1", 'a')})
	if code, _ := a.do("POST", "/api/worlds/takedown", "admin", "application/json", "", `{"world_id":"gamma"}`); code != 200 || a.loaded("gamma") {
		t.Errorf("takedown with uploads off: %d", code)
	}
	if code, _ := a.do(http.MethodGet, "/api/worlds/uploaded", "admin", "", "", ""); code != 200 {
		t.Errorf("list with uploads off: %d", code)
	}
}

// 誰提交不代表任何身分：任何登入者都能更新，結果只取決於儲存庫
func TestAnyoneCanUpdateFromTheRepository(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL})
	e.fetch.publish(repoURL, world("gamma", "v2", 'b'))
	e.mustPublish(bob, Request{WorldID: "gamma"})
	entry, _ := e.entry("gamma")
	if entry.Author != "writer" || entry.ImportedBy != "alice" || entry.UpdatedBy != "bob" || entry.Commit != commit('b') {
		t.Errorf("entry %+v", entry)
	}
	e.connect().enter("gamma", "LOGON:v2")

	// 同一儲存庫改了 world_id 不會變成第二個世界
	e.fetch.publish(repoURL, world("renamed", "v3", 'c'))
	e.refused(bob, Request{URL: repoURL}, "world_id 不能改")
	e.nothingLeft("renamed")
}

func TestRemovingTheConsentMarkStopsTheWorld(t *testing.T) {
	for name, req := range map[string]Request{"by world id": {WorldID: "gamma"}, "by url": {URL: repoURL}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			original := world("gamma", "v1", 'a')
			e.fetch.publish(repoURL, original)
			e.mustPublish(alice, Request{URL: repoURL})
			inside := e.connect()
			inside.enter("gamma", "LOGON:v1")
			inside.cmd("set treasure", "v1:treasure")
			builtin := e.connect()
			builtin.enter("alpha", "LOGON:builtin")

			withdrawn := world("gamma", "v2", 'b')
			withdrawn.files["manifest.json"] = `{"manifest_version":1,"world_id":"gamma","version":"1.0.0","name":"gamma"}`
			e.fetch.publish(repoURL, withdrawn)
			e.refused(bob, req, "已停用")
			inside.expect("world_left")
			inside.expect("作者已撤回上架")
			builtin.cmd("undisturbed", "builtin:undisturbed")
			entry, _ := e.entry("gamma")
			if e.loaded("gamma") || !entry.Disabled || entry.DisabledReason != withdrawnReason || entry.Commit != commit('a') {
				t.Fatalf("loaded=%v entry %+v", e.loaded("gamma"), entry)
			}
			e.restart()
			if e.loaded("gamma") {
				t.Fatal("restart reloaded a withdrawn world")
			}
			// 仍佔著名額與 ID，缺標記時不會啟動
			e.refused(bob, req, "已停用")

			// 儲存庫恢復同意（即使退回原本的提交），任何人更新即可恢復，存檔保留
			e.fetch.publish(repoURL, original)
			e.mustPublish(bob, req)
			p := e.connect()
			p.enter("gamma", "LOGON:v1")
			p.cmd("look", "v1:treasure")
		})
	}
}

// 打錯字也會停用，因此訊息必須讓作者看出目前寫了什麼
func TestAWrongMarkShowsItsValue(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL})
	inside := e.connect()
	inside.enter("gamma", "LOGON:v1")
	typo := world("gamma", "v2", 'b')
	typo.files["manifest.json"] = `{"manifest_version":1,"world_id":"gamma","version":"1.0.0","name":"gamma","publish":"#mud.example.com"}`
	e.fetch.publish(repoURL, typo)
	_, err := e.publish(bob, Request{WorldID: "gamma"})
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), `上架標記不符（目前是 "#mud.example.com"）`) ||
		!strings.Contains(err.Error(), `"publish": "mud.example.com"`) || strings.Contains(err.Error(), "已移除") {
		t.Fatalf("err = %v", err)
	}
	inside.expect("world_left")
	inside.expect(mismatchedNotice)
	if entry, _ := e.entry("gamma"); !entry.Disabled || entry.DisabledReason != `上架標記不符（目前是 "#mud.example.com"）` {
		t.Errorf("entry %+v", entry)
	}
}

func TestMissingMarkOnImportAndOnTakenDownWorlds(t *testing.T) {
	e := newEnv(t)
	plain := world("gamma", "v1", 'a')
	plain.files["manifest.json"] = `{"manifest_version":1,"world_id":"gamma","version":"1.0.0","name":"gamma"}`
	e.fetch.publish(repoURL, plain)
	_, err := e.publish(alice, Request{URL: repoURL})
	if !errors.Is(err, repository.ErrNoConsent) || !strings.Contains(userMessage(alice, err), "沒有同意併入") {
		t.Fatalf("err = %v", err)
	}
	e.nothingLeft("gamma")

	e.fetch.publish(repoURL, world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL})
	if _, err := e.manager.TakeDown(root, "gamma", "x"); err != nil {
		t.Fatal(err)
	}
	e.fetch.publish(repoURL, plain)
	if _, err := e.publish(alice, Request{URL: repoURL}); err == nil {
		t.Fatal("accepted")
	}
	if entry, _ := e.entry("gamma"); !entry.TakenDown || entry.Disabled {
		t.Errorf("takedown entry changed: %+v", entry)
	}
}

// 任何登入者都能要求更新，同一個啟動不了的版本不可一再重試（每次都會中斷世界內的玩家）
func TestAFailedVersionCannotBeRetriedByAnyone(t *testing.T) {
	e := newEnv(t)
	e.fetch.publish(repoURL, world("gamma", "v1", 'a'))
	e.mustPublish(alice, Request{URL: repoURL})
	e.fetch.publish(repoURL, broken("gamma", 'b'))
	if _, err := e.publish(bob, Request{WorldID: "gamma"}); !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "已退回上一版") {
		t.Fatalf("err = %v", err)
	}
	if entry, _ := e.entry("gamma"); entry.FailedCommit != commit('b') || entry.Commit != commit('a') {
		t.Fatalf("entry %+v", entry)
	}
	inside := e.connect()
	inside.enter("gamma", "LOGON:v1")
	wired := len(e.wired)
	for _, req := range []Request{{WorldID: "gamma"}, {URL: repoURL}} {
		e.refused(bob, req, "先前無法啟動")
		e.refused(alice, req, "先前無法啟動")
	}
	inside.cmd("still here", "v1:") // 沒有被踢出
	if len(e.wired) != wired {
		t.Error("the world was restarted")
	}
	// 管理者可以重試（例如失敗原因在伺服器）
	if _, err := e.publish(root, Request{WorldID: "gamma"}); err == nil || strings.Contains(err.Error(), "先前無法啟動") {
		t.Errorf("admin retry: %v", err)
	}
	// 推送新的提交就能更新，並清除紀錄
	e.fetch.publish(repoURL, world("gamma", "fixed", 'c'))
	e.mustPublish(bob, Request{WorldID: "gamma"})
	if entry, _ := e.entry("gamma"); entry.FailedCommit != "" || entry.Commit != commit('c') {
		t.Errorf("entry %+v", entry)
	}

	// 啟動時當機而停用的版本也一樣
	store := e.manager.store
	if err := errors.Join(store.MarkFailed("gamma", commit('c')), store.Disable("gamma", "crash")); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.refused(bob, Request{WorldID: "gamma"}, "先前無法啟動")
	if e.loaded("gamma") {
		t.Error("loaded")
	}
}
