package driver

import (
	"html"
	"regexp"
)

var (
	htmlLineBreaks = regexp.MustCompile(`(?i)<br\s*/?>|</(div|p|li|tr|h[1-6])\s*>`)
	htmlTags       = regexp.MustCompile(`</?[A-Za-z!][^<>]*>`)
)

// htmlToText 讓 HTML 排版的內容仍可閱讀。這不是安全過濾：結果照一般文字輸出，由網頁跳脫。
func htmlToText(s string) string {
	s = htmlLineBreaks.ReplaceAllString(s, "\n")
	return html.UnescapeString(htmlTags.ReplaceAllString(s, ""))
}
