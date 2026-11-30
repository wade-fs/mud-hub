//go:build unix

package repository

import "syscall"

// freeSpace 回傳 dir 所在檔案系統中一般使用者可用的位元組數
func freeSpace(dir string) (free int64, known bool, err error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, false, err
	}
	return int64(s.Bavail) * int64(s.Bsize), true, nil
}
