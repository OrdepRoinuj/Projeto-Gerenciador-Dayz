//go:build windows

package proc

import "golang.org/x/sys/windows"

// SetOpenProcessForTest substitui windows.OpenProcess temporariamente em testes unitarios (C9).
func SetOpenProcessForTest(fn func(desiredAccess uint32, inheritHandle bool, processId uint32) (windows.Handle, error)) func() {
	prev := openProcessFn
	if fn != nil {
		openProcessFn = fn
	}
	return func() { openProcessFn = prev }
}
