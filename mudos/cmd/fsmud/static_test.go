package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 單一世界模式的主題與網頁層同樣不得經由連結提供世界以外的檔案
func TestStaticServerDoesNotFollowLinksOutOfTheWorld(t *testing.T) {
	const secret = "OUTSIDE-SECRET"
	root := t.TempDir()
	world := filepath.Join(root, "world")
	for path, content := range map[string]string{
		"outside/secret.txt": secret, "world/web/theme/theme.css": "body{}", "world/web/static/page.txt": "PAGE",
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, target := range map[string]string{
		"world/web/theme/leak.css":   "../../../outside/secret.txt",
		"world/web/theme/dir":        "../../../outside",
		"world/web/static/leak.html": "../../../outside/secret.txt",
		"world/web/static/dir":       "../../../outside",
	} {
		if err := os.Symlink(target, filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	setupStaticServer(mux, world, "")
	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	for _, path := range []string{"/theme/leak.css", "/theme/dir/secret.txt", "/theme/dir/", "/leak.html", "/dir/secret.txt"} {
		if code, body := get(path); strings.Contains(body, secret) || strings.Contains(body, "secret.txt") {
			t.Errorf("GET %s = %d %q", path, code, body)
		}
	}
	for path, want := range map[string]string{"/theme/theme.css": "body{}", "/page.txt": "PAGE"} {
		if code, body := get(path); code != http.StatusOK || body != want {
			t.Errorf("GET %s = %d %q", path, code, body)
		}
	}
}
