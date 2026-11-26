//go:build windows

package content

import "golang.org/x/sys/windows"

// replaceFile troca o destino pelo arquivo temporario com MoveFileExW REPLACE_EXISTING |
// WRITE_THROUGH: a troca so retorna depois de gravada no disco (spec 13.3, passo 4.3).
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
