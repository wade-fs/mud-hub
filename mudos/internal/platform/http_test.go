package platform

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPAPI(t *testing.T) {
	s, _ := newService(t, nil)
	mux := http.NewServeMux()
	revoked := 0
	s.RegisterHTTP(mux, HTTPOptions{
		CookieName: "mud_session",
		CheckOrigin: func(r *http.Request) bool {
			o := r.Header.Get("Origin")
			return o == "" || strings.HasSuffix(o, r.Host)
		},
		SessionsChanged: func() { revoked++ },
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	call := func(method, path, body string, headers map[string]string, want int) (map[string]any, *http.Response) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, raw, want)
		}
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return out, resp
	}
	creds := `{"name":"alice","password":"correct-horse-1"}`

	if out, _ := call("GET", "/api/auth/me", "", nil, 401); out["registration"] != true {
		t.Fatalf("%v", out)
	}
	call("POST", "/api/auth/register", creds, map[string]string{"Origin": "http://evil.example"}, 403)
	call("POST", "/api/auth/register", creds, map[string]string{"Content-Type": "text/plain"}, 415)
	call("GET", "/api/auth/register", "", nil, 405)
	call("POST", "/api/auth/register", `{"name":"`+strings.Repeat("a", 8000)+`"}`, nil, 400)

	_, resp := call("POST", "/api/auth/register", creds, nil, 200)
	cookie := resp.Header.Get("Set-Cookie")
	for _, want := range []string{"mud_session=", "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q lacks %s", cookie, want)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Error("Secure set on plain HTTP: the browser would drop the cookie")
	}
	if out, _ := call("GET", "/api/auth/me", "", nil, 200); out["name"] != "alice" {
		t.Fatalf("%v", out)
	}
	if _, r := call("POST", "/api/auth/login", creds, map[string]string{"X-Forwarded-Proto": "https"}, 200); !strings.Contains(r.Header.Get("Set-Cookie"), "Secure") {
		t.Error("Secure missing behind TLS proxy")
	}
	call("POST", "/api/auth/login", creds, nil, 200)
	call("POST", "/api/auth/login", `{"name":"alice","password":"nope-nope-nope"}`, nil, 401)
	call("POST", "/api/auth/register", creds, nil, 409)
	call("POST", "/api/auth/password", `{"old_password":"correct-horse-1","new_password":"new-password-22"}`, nil, 200)
	call("GET", "/api/auth/me", "", nil, 200)
	before := revoked
	call("POST", "/api/auth/logout", `{}`, nil, 200)
	if revoked != before+1 {
		t.Error("revocation not signalled")
	}
	call("GET", "/api/auth/me", "", nil, 401)
}
