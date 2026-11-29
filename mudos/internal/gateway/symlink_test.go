package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 主題與靜態路由不需登入即可存取：世界夾帶的連結不得讓它們提供目錄以外的檔案
func TestStaticRoutesDoNotFollowLinksOutOfTheWorld(t *testing.T) {
	const secret = "OUTSIDE-SECRET"
	root := t.TempDir()
	worlds, static := filepath.Join(root, "worlds"), filepath.Join(root, "web")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "outside", "secret.txt"), secret)
	write(filepath.Join(root, "outside", "index.html"), secret)
	for _, id := range []string{"alpha", "beta"} {
		write(filepath.Join(worlds, id, "master.c"), "")
		write(filepath.Join(worlds, id, "manifest.json"), `{"world_id":"`+id+`"}`)
	}
	// alpha：主題目錄是真的，裡面夾帶連結
	write(filepath.Join(worlds, "alpha", "web", "theme", "theme.css"), "body{}")
	link("../../../../outside/secret.txt", filepath.Join(worlds, "alpha", "web", "theme", "leak.css"))
	link("../../../../outside", filepath.Join(worlds, "alpha", "web", "theme", "dir"))
	link("theme.css", filepath.Join(worlds, "alpha", "web", "theme", "alias.css"))
	// beta：主題目錄本身就是指向外部的連結
	link("../../../outside", filepath.Join(worlds, "beta", "web", "theme"))
	write(filepath.Join(static, "index.html"), "lobby")
	link("../outside", filepath.Join(static, "esc"))

	reg, err := LoadWorlds(Config{WorldsDir: worlds, DataDir: filepath.Join(root, "data")})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll()
	mux := http.NewServeMux()
	RegisterHTTPHandlers(mux, reg, static)
	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	for _, path := range []string{
		"/worlds/alpha/theme/leak.css", "/worlds/alpha/theme/dir/secret.txt", "/worlds/alpha/theme/dir/", "/worlds/alpha/theme/dir",
		"/worlds/beta/theme/secret.txt", "/worlds/beta/theme/index.html", "/esc/secret.txt", "/esc/",
	} {
		if code, body := get(path); code == http.StatusOK || strings.Contains(body, secret) {
			t.Errorf("GET %s = %d %q", path, code, body)
		}
	}
	for path, want := range map[string]string{"/worlds/alpha/theme/theme.css": "body{}", "/worlds/alpha/theme/alias.css": "body{}", "/": "lobby", "/index.html": "lobby"} {
		if code, body := get(path); code != http.StatusOK || body != want {
			t.Errorf("GET %s = %d %q", path, code, body)
		}
	}
}
