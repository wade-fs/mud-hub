//go:build !unix

package repository

import (
	"context"
	"os/exec"
)

// limitedGit 在這個平台無法限制記憶體
func limitedGit(ctx context.Context, _ int64, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, "git", args...)
}
