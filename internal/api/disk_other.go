//go:build !windows

package api

import (
	"os"
	"path/filepath"
	"syscall"
)

func resolveExistingVolumePath(path string) string {
	cur := filepath.Clean(path)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "/"
}

func diskFreeBytes(path string) (uint64, error) {
	target := resolveExistingVolumePath(path)
	var s syscall.Statfs_t
	if err := syscall.Statfs(target, &s); err != nil {
		return 0, err
	}
	return s.Bavail * uint64(s.Bsize), nil
}
