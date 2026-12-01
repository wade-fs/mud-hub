package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 主題檔案與平台同源，內容由世界作者決定
func TestThemeServesOnlyInertFileTypes(t *testing.T) {
	s := newUploadedSetup(t)
	const script = "<script>alert(1)</script>"
	files := map[string]string{
		"web/theme/theme.css":          "body{color:red}",
		"web/theme/manifest.json":      `{"title":"T"}`,
		"web/theme/bg.PNG":             script,
		"web/theme/evil.html":          script,
		"web/theme/evil.HTM":           script,
		"web/theme/evil.svg":           script,
		"web/theme/evil.xml":           script,
		"web/theme/evil.xhtml":         script,
		"web/theme/evil.js":            script,
		"web/theme/noext":              script,
		"web/theme/index.html":         script,
		"web/theme/sub/index.html":     script,
		"web/theme/dir.css/index.html": script,
	}
	s.save(t, s.install(t, "themed", files))
	mux := http.NewServeMux()
	RegisterHTTPHandlers(mux, s.load(t), "")

	get := func(name string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/worlds/themed/theme/"+name, nil))
		return rec
	}
	for name, contentType := range map[string]string{
		"theme.css": "text/css", "manifest.json": "application/json", "bg.PNG": "image/png",
		// 名稱像樣式表的目錄：即使送出其中的檔案，類型仍依要求的副檔名
		"dir.css": "text/css",
	} {
		rec := get(name)
		h := rec.Header()
		if rec.Code != 200 || !strings.HasPrefix(h.Get("Content-Type"), contentType) ||
			h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%s: %d %v", name, rec.Code, h)
		}
	}
	for _, name := range []string{"", "evil.html", "evil.HTM", "evil.svg", "evil.xml", "evil.xhtml", "evil.js", "noext", "index.html", "sub", "sub/", "theme.css/", "missing.css"} {
		rec := get(name)
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "<script") {
			t.Errorf("%q served: %d %q %s", name, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
	}
}

func TestTakenDownWorldIsNotLoaded(t *testing.T) {
	s := newUploadedSetup(t)
	down := s.install(t, "down", nil)
	down.TakenDown, down.TakedownReason = true, "test"
	s.save(t, down, s.install(t, "up", nil))
	reg := s.load(t)
	if _, ok := reg.Get("down"); ok {
		t.Error("loaded a taken down world")
	}
	if rt, ok := reg.Get("up"); !ok || !rt.Info().Uploaded {
		t.Error("other uploaded world missing or unlabelled")
	}
	if !s.entry(t, "down").TakenDown {
		t.Error("takedown cleared at boot")
	}
}

// 換 ID 反覆發佈失敗不可累積佔滿磁碟
func TestOnlyOneFailedDataDirectoryIsKept(t *testing.T) {
	s := newUploadedSetup(t)
	for _, id := range []string{"first", "second", "third"} {
		writeFile(t, filepath.Join(s.cfg.DataDir, id, "system.o"), id)
		if err := SetAsideFailedData(s.cfg, id); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.cfg.UploadedDir, ".failed"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "third" {
		t.Errorf("%v %v", entries, err)
	}
}
