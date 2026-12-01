package gateway

import (
	"encoding/json"
	"mudos/internal/confine"
	"net/http"
	"path"
	"path/filepath"
	"strings"
)

// themeContentTypes 是主題目錄中可以送出的檔案類型。HTML、SVG、XML 與腳本不在其中。
var themeContentTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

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
		// 主題檔案與平台同源，內容由世界作者決定：只送出不能執行腳本的類型。
		// 類型依副檔名指定，不讓瀏覽器猜測。
		contentType, allowed := themeContentTypes[strings.ToLower(path.Ext(parts[2]))]
		if !allowed {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		// 以世界目錄為界：主題目錄與其中的檔案都可能是世界夾帶的連結
		if !confine.ServeFile(w, r, filepath.Dir(filepath.Dir(rt.ThemeDir())), themeSubdir, parts[2]) {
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
