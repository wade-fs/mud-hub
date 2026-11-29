package evaluator

import "mudos/object"

// 執行上限：避免單一 LPC 程式拖垮整個程序（同一程序內可能同時執行多個世界）。
const (
	// MaxCallDepth 單一 Driver 進入點內，LPC 函式呼叫的最大巢狀深度。
	// Go 的 stack overflow 是無法 recover 的致命錯誤，必須在此之前攔下。
	MaxCallDepth = 500
	// MaxLoopIterations 單一迴圈敘述一次執行的最大迭代次數
	MaxLoopIterations = 1000000
)

const callDepthKey = "__call_depth"

func callDepth(env object.Environment) int64 {
	if v, ok := env.Get(callDepthKey); ok {
		if i, ok := v.(*object.Integer); ok {
			return i.Value
		}
	}
	return 0
}

func loopLimitError() *object.Error {
	return newError("迴圈超過最大迭代次數 (%d)，已中止", MaxLoopIterations)
}
