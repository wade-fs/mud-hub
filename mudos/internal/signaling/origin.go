package signaling

import (
	"net/http"
	"net/url"
	"strings"
)

// OriginPolicy 回傳瀏覽器請求的來源檢查：只接受與 Host 相同的來源，或列於 extra 者
// （完整來源如 https://play.example，供反向代理改寫 Host 時使用）。
// 沒有 Origin 標頭的請求不是瀏覽器發出的跨站請求，予以接受。
func OriginPolicy(extra []string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return false
		}
		if strings.EqualFold(u.Host, r.Host) {
			return true
		}
		for _, allowed := range extra {
			if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(allowed), "/"), origin) {
				return true
			}
		}
		return false
	}
}
