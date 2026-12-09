//go:build windows

package api

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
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
	if vol := filepath.VolumeName(path); vol != "" {
		return vol + `\`
	}
	return cur
}

func diskFreeBytes(path string) (uint64, error) {
	target := resolveExistingVolumePath(path)
	p, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return 0, err
	}
	var avail, tot, totFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &tot, &totFree); err != nil {
		return 0, err
	}
	return avail, nil
}
