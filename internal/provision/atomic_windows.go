//go:build windows

package provision

import "golang.org/x/sys/windows"

// replaceFile substitui o destino pelo temporario no mesmo volume com MoveFileExW
// (REPLACE_EXISTING | WRITE_THROUGH).
func replaceFile(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
