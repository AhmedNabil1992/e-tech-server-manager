//go:build !linux

package node

import "os"

func devOf(path string) (uint64, bool) {
	_, err := os.Lstat(path)
	return 0, err == nil
}

func statDev(os.FileInfo) (uint64, bool) { return 0, false }

func diskSize(fi os.FileInfo) int64 { return fi.Size() }
