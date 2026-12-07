//go:build !windows

package provision

import (
	"os"
	"path/filepath"
)

// replaceFile substitui o destino com rename atomico no mesmo volume seguido de fsync no diretorio.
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
