//go:build !windows

package content

import (
	"os"
	"path/filepath"
)

// replaceFile troca o destino pelo temporario com rename atomico no mesmo diretorio e depois faz
// fsync da pasta: sem isso o rename pode se perder numa queda de energia mesmo com o arquivo ja
// gravado (equivalente ao MOVEFILE_WRITE_THROUGH do Windows, spec 13.3 passo 4.3).
func replaceFile(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
