//go:build !windows

package content

import "os"

// replaceFile troca o destino pelo temporario (rename atomico no mesmo diretorio).
func replaceFile(from, to string) error { return os.Rename(from, to) }
