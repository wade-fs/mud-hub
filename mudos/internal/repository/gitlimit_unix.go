//go:build unix

package repository

import (
	"context"
	"os/exec"
	"strconv"
)

// limitedGit 啟動 git，限制它與子程序「每一個」能配置的資料記憶體（RLIMIT_DATA）。
// memory 為 0 表示不限制。以 sh 設定上限再 exec：子程序一開始就受限，沒有空窗。
// 設不了上限時不執行 git。
func limitedGit(ctx context.Context, memory int64, args []string) *exec.Cmd {
	if memory <= 0 {
		return exec.CommandContext(ctx, "git", args...)
	}
	script := `ulimit -d "$1" || exit 125; shift; exec git "$@"`
	return exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", script, "sh", strconv.FormatInt(memory>>10, 10)}, args...)...)
}
