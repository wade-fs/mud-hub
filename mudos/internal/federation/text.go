package federation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxChatRunes   = 1000
	MaxSenderRunes = 64
	MaxNameRunes   = 64
)

// CleanText 清理即將顯示給玩家的遠端字串。開放加入時任何人都能送文字進來，
// 這是唯一的內容信任邊界：移除控制與格式字元（含 ANSI ESC、換行、雙向覆寫）、
// 移除 Driver 與網頁使用的控制標記、限制長度。
// 方括號改為全形，因為網頁把 [標籤|指令] 顯示成點擊即以玩家身分送出指令的連結。
// 呼叫端另須保證結果不會出現在輸出的開頭（以固定前綴開始）。
func CleanText(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return -1
		}
		return r
	}, s)
	// 移除後可能拼出新的標記，重複到穩定為止
	for {
		before := s
		for _, marker := range []string{"__RAW__", "__JSON_MSG__", "__INPUT_HIDDEN__"} {
			s = strings.ReplaceAll(s, marker, "")
		}
		if s == before {
			break
		}
	}
	s = strings.NewReplacer("[", "［", "]", "］").Replace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		s = string([]rune(s)[:maxRunes])
	}
	return s
}
