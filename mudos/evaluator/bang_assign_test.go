package evaluator

import (
	"testing"

	"mudos/lexer"
	"mudos/object"
	"mudos/parser"
)

// 舊式 LPC 慣用寫法 `if( !arg || !ob = present(arg) )`：
// 賦值只作用在最右邊的變數，左邊的 || 照常短路。
// 解析成 (!arg || !ob) = ... 時，每次執行都會報「賦值的左側必須是變數」，
// 舊世界有上百處這種寫法，用到的指令全部當掉。
func TestAssignInsideLogicalChain(t *testing.T) {
	run := func(source string, arg int64) (object.Object, object.Environment) {
		env := object.NewEnvironment()
		env.Set("arg", &object.Integer{Value: arg})
		env.Set("ob", &object.Integer{Value: 0})
		env.Set("hits", &object.Integer{Value: 0})
		p := parser.New(lexer.New(source))
		expr := p.ParseExpression(parser.LOWEST)
		if len(p.Errors()) > 0 {
			t.Fatalf("%s: %v", source, p.Errors())
		}
		return Eval(expr, env), env
	}
	intOf := func(env object.Environment, name string) int64 {
		v, _ := env.Get(name)
		if i, ok := v.(*object.Integer); ok {
			return i.Value
		}
		return -999
	}
	truth := func(o object.Object) bool {
		switch v := o.(type) {
		case *object.Integer:
			return v.Value != 0
		case *object.Boolean:
			return v.Value
		}
		return false
	}

	// 左邊成立：短路，右邊的賦值不能執行
	res, env := run(`!arg || !ob = 7`, 0)
	if !truth(res) || intOf(env, "ob") != 0 {
		t.Errorf("短路失敗: res=%v ob=%d", res.Inspect(), intOf(env, "ob"))
	}
	// 左邊不成立：賦值執行，整個式子等於 !7
	res, env = run(`!arg || !ob = 7`, 1)
	if truth(res) || intOf(env, "ob") != 7 {
		t.Errorf("賦值失敗: res=%v ob=%d", res.Inspect(), intOf(env, "ob"))
	}
	// 賦值的右邊有副作用時，短路要連它一起略過
	res, env = run(`!arg || !ob = hits += 1`, 0)
	if intOf(env, "hits") != 0 {
		t.Errorf("被短路的賦值右邊仍被執行了: hits=%d", intOf(env, "hits"))
	}
	// 單純的 !ob = ... 與一般賦值不受影響
	res, env = run(`!ob = 5`, 1)
	if truth(res) || intOf(env, "ob") != 5 {
		t.Errorf("!ob = 5: res=%v ob=%d", res.Inspect(), intOf(env, "ob"))
	}
	if _, env = run(`ob = 3`, 1); intOf(env, "ob") != 3 {
		t.Errorf("ob = 3 失敗")
	}
	// 左邊沒有變數可賦值時仍然是錯誤
	if res, _ = run(`(arg + 1) = 3`, 1); !isError(res) {
		t.Errorf("(arg + 1) = 3 應該報錯，得到 %v", res)
	}
}
