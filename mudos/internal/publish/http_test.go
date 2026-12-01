package publish

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type apiEnv struct {
	*env
	api    *API
	server *httptest.Server
}

func newAPI(t *testing.T, mode Mode) *apiEnv {
	t.Helper()
	e := newEnv(t)
	api := &API{
		Manager: e.manager, Mode: mode,
		Host: testHost,
		Authenticate: func(r *http.Request) (Account, bool) {
			switch r.Header.Get("X-Test-User") {
			case "alice":
				return alice, true
			case "admin":
				return Account{ID: "id-admin", Name: "admin", Admin: true}, true
			}
			return Account{}, false
		},
		CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") != "https://evil.example.com" },
	}
	mux := http.NewServeMux()
	api.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(func() { api.Wait(); server.Close() })
	return &apiEnv{env: e, api: api, server: server}
}

func (a *apiEnv) do(method, path, user, contentType, origin, body string) (int, map[string]any) {
	a.t.Helper()
	req, err := http.NewRequest(method, a.server.URL+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	for k, v := range map[string]string{"X-Test-User": user, "Content-Type": contentType, "Origin": origin} {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (a *apiEnv) post(user, body string) (int, map[string]any) {
	return a.do(http.MethodPost, "/api/worlds/publish", user, "application/json", "", body)
}

const publishBody = `{"url":"` + repoURL + `"}`

func TestAPIPublishRunsAsAJob(t *testing.T) {
	a := newAPI(t, ModeAll)
	a.fetch.publish(repoURL, world("gamma", "v1", 'a'))
	a.fetch.block, a.fetch.started = make(chan struct{}), make(chan struct{}, 4)
	if code, body := a.post("alice", publishBody); code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	<-a.fetch.started
	_, mine := a.do(http.MethodGet, "/api/worlds/publishing", "alice", "", "", "")
	if mine["job"].(map[string]any)["state"] != "running" || mine["host"] != testHost {
		t.Fatalf("%v", mine)
	}
	if code, _ := a.post("admin", publishBody); code != http.StatusConflict {
		t.Errorf("second job: %d", code)
	}
	close(a.fetch.block)
	a.api.Wait()
	_, mine = a.do(http.MethodGet, "/api/worlds/publishing", "alice", "", "", "")
	job, worlds := mine["job"].(map[string]any), mine["worlds"].([]any)
	if job["state"] != "done" || job["world_id"] != "gamma" || len(worlds) != 1 {
		t.Fatalf("%v", mine)
	}
	// 平台帳號名稱不給一般使用者
	if w := worlds[0].(map[string]any); w["author"] != "writer" || w["imported_by"] != nil || w["updated_by"] != nil || w["running"] != true {
		t.Errorf("%v", w)
	}
	// 任何登入者都能更新，因此看到同一份清單；工作狀態各自獨立
	_, other := a.do(http.MethodGet, "/api/worlds/publishing", "admin", "", "", "")
	if other["job"] != nil || len(other["worlds"].([]any)) != 1 {
		t.Errorf("another account sees: %v", other)
	}
	if code, _ := a.do(http.MethodGet, "/api/worlds/publishing", "", "", "", ""); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
}

func TestAPIRefusals(t *testing.T) {
	a := newAPI(t, ModeAll)
	for name, c := range map[string]struct {
		method, user, contentType, origin, body string
		want                                    int
	}{
		"anonymous":    {"POST", "", "application/json", "", publishBody, 401},
		"bad origin":   {"POST", "alice", "application/json", "https://evil.example.com", publishBody, 403},
		"form post":    {"POST", "alice", "application/x-www-form-urlencoded", "", publishBody, 415},
		"get":          {"GET", "alice", "", "", "", 405},
		"not json":     {"POST", "alice", "application/json", "", "{", 400},
		"nothing":      {"POST", "alice", "application/json", "", `{}`, 400},
		"huge request": {"POST", "alice", "application/json", "", `{"url":"` + strings.Repeat("x", 10_000) + `"}`, 400},
	} {
		if code, body := a.do(c.method, "/api/worlds/publish", c.user, c.contentType, c.origin, c.body); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, body, c.want)
		}
	}
	if code, _ := a.do(http.MethodGet, "/api/worlds/publishing", "", "", "", ""); code != 401 {
		t.Errorf("anonymous list: %d", code)
	}
}

func TestAPIModes(t *testing.T) {
	off := newAPI(t, ModeOff)
	for _, path := range []string{"/api/worlds/publishing", "/api/worlds/publish"} {
		if code, _ := off.post("admin", publishBody); code != 404 {
			t.Errorf("off %s: %d", path, code)
		}
	}
	admins := newAPI(t, ModeAdmins)
	if code, _ := admins.post("alice", publishBody); code != 403 {
		t.Errorf("admins mode, normal user: %d", code)
	}
	if _, mine := admins.do(http.MethodGet, "/api/worlds/publishing", "alice", "", "", ""); mine["can_publish"] != false {
		t.Errorf("%v", mine)
	}
	if code, _ := admins.post("admin", publishBody); code != 202 {
		t.Errorf("admins mode, admin: %d", code)
	}
}

func TestAPIFailureMessagesAndCooldown(t *testing.T) {
	a := newAPI(t, ModeAll)
	a.api.Cooldown = time.Minute
	if code, _ := a.post("alice", publishBody); code != 202 { // 假儲存庫沒有內容
		t.Fatal(code)
	}
	a.api.Wait()
	_, mine := a.do(http.MethodGet, "/api/worlds/publishing", "alice", "", "", "")
	job := mine["job"].(map[string]any)
	if job["state"] != "failed" || !strings.Contains(job["message"].(string), "找不到儲存庫") {
		t.Fatalf("%v", job)
	}
	if code, _ := a.post("alice", publishBody); code != 429 {
		t.Errorf("cooldown: %d", code)
	}
	if got := userMessage(alice, errors.New("open /app/data/secret: permission denied")); strings.Contains(got, "/app/data") {
		t.Errorf("internal detail shown: %s", got)
	}
}

func TestUploadSettings(t *testing.T) {
	if _, err := ParseMode("everyone"); err == nil {
		t.Error("unknown mode accepted")
	}
	if err := CheckSettings(ModeOff, "", "", false); err != nil {
		t.Error(err)
	}
	for name, err := range map[string]error{
		"no auth":  CheckSettings(ModeAll, "mud.example.com", "d", false),
		"no dir":   CheckSettings(ModeAll, "mud.example.com", "", true),
		"no host":  CheckSettings(ModeAdmins, "", "d", true),
		"url host": CheckSettings(ModeAll, "https://mud.example.com", "d", true),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := CheckSettings(ModeAll, "mud.example.com", "d", true); err != nil {
		t.Error(err)
	}
}
