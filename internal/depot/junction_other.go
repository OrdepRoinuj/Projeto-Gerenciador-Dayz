//go:build !windows

package depot

import (
	"fmt"
	"os"
	"path/filepath"
)

// No Linux (F4) os links sao symlinks absolutos (spec §4.1).

func CreateJunction(link, target string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("depot: alvo precisa ser absoluto: %s", target)
	}
	return os.Symlink(target, link)
}

func ReadJunction(link string) (string, error) {
	if !IsJunction(link) {
		return "", ErrNotJunction
	}
	return os.Readlink(link)
}

func IsJunction(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func RemoveJunction(link string) error {
	if !IsJunction(link) {
		return fmt.Errorf("%w: %s", ErrNotJunction, link)
	}
	return os.Remove(link)
}
