package gateway

import (
	"encoding/json"
	"mudos/internal/confine"
	"net/http"
	"path"
	"path/filepath"
	"strings"
)

// RegisterHTTPHandlers 註冊 Gateway 的 API、主題資源與靜態網頁路由
func RegisterHTTPHandlers(mux *http.ServeMux, reg WorldRegistry, commonStaticDir string) {
	mux.HandleFunc("/api/worlds", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(reg.List())
	})

	// 動態提供各世界主題資源：/worlds/<world_id>/theme/<file>
	mux.HandleFunc("/worlds/", func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/worlds/")
		parts := strings.SplitN(trimmed, "/", 3)
		if len(parts) < 3 || parts[1] != "theme" {
			http.NotFound(w, r)
			return
		}
		worldID := parts[0]
		rt, ok := reg.Get(worldID)
		if !ok || rt.ThemeDir() == "" {
			http.NotFound(w, r)
			return
		}
		// 以世界目錄為界：主題目錄與其中的檔案都可能是世界夾帶的連結
		if strings.Trim(parts[2], "/") == "" || !confine.ServeFile(w, r, filepath.Dir(filepath.Dir(rt.ThemeDir())), themeSubdir, parts[2]) {
			http.NotFound(w, r)
		}
	})

	if commonStaticDir != "" {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			cleanReq := path.Clean("/" + r.URL.Path)
			relReq := strings.TrimPrefix(cleanReq, "/")
			if relReq == "" {
				relReq = "index.html"
			}
			if !confine.ServeFile(w, r, commonStaticDir, "", relReq) {
				http.NotFound(w, r)
			}
		})
	}
}
