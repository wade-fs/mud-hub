//go:build !unix

package repository

// freeSpace 在不支援的平台回報未知，略過空間檢查。正式部署使用 Linux。
func freeSpace(string) (free int64, known bool, err error) { return 0, false, nil }
