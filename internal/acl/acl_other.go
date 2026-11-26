//go:build !windows

// Package acl restringe as pastas com segredos em texto puro (configs/ e battleye/, spec §3.6).
package acl

import (
	"fmt"
	"os"
)

// Restrict deixa a pasta acessivel so ao dono (usuario ord) no Linux [F4].
func Restrict(dir string) error { return os.Chmod(dir, 0o700) } //nolint:gosec // pasta: o dono precisa de x para entrar

// Describe devolve as permissoes atuais.
func Describe(dir string) (string, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%o", st.Mode().Perm()), nil
}
