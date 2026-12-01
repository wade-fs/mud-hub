package evaluator

import (
	"testing"

	"mudos/lexer"
	"mudos/object"
	"mudos/parser"
)

// 字串可以比大小（依位元組順序，UTF-8 下即碼位順序）。
// 缺少時，排序用的比較函式會一直回傳錯誤，清單照 mapping 的隨機順序顯示。
func TestStringOrdering(t *testing.T) {
	for source, want := range map[string]int64{
		`"a" < "b"`: 1, `"b" < "a"`: 0, `"b" > "a"`: 1, `"a" > "b"`: 0,
		`"a" <= "a"`: 1, `"a" >= "a"`: 1, `"ab" <= "a"`: 0, `"a" >= "ab"`: 0,
		`"elf" < "human"`: 1, `"中" > "z"`: 1, `"" < "a"`: 1,
	} {
		p := parser.New(lexer.New(source))
		expr := p.ParseExpression(parser.LOWEST)
		if len(p.Errors()) > 0 {
			t.Fatalf("%s: %v", source, p.Errors())
		}
		result := Eval(expr, object.NewEnvironment())
		got := int64(-1)
		switch v := result.(type) {
		case *object.Integer:
			got = v.Value
		case *object.Boolean:
			got = 0
			if v.Value {
				got = 1
			}
		}
		if got != want {
			t.Errorf("%s = %v", source, result.Inspect())
		}
	}
}
