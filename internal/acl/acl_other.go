//go:build !windows

// Package acl restringe as pastas com segredos em texto puro (configs/ e battleye/, spec §3.6) e o
// arquivo da chave mestra.
package acl

import (
	"fmt"
	"os"
)

// Restrict deixa a pasta acessivel so ao dono (usuario ord) no Linux [F4].
func Restrict(dir string) error { return os.Chmod(dir, 0o700) } //nolint:gosec // pasta: o dono precisa de x para entrar

// RestrictKeyFile deixa o arquivo da chave legivel so pelo dono.
func RestrictKeyFile(path string) error { return os.Chmod(path, 0o600) }

// GrantService nao se aplica fora do Windows: no Linux a pasta de dados e do usuario ord.
func GrantService(string) error { return nil }

// OpenToUsers informa se a pasta da acesso a outros usuarios (bits de "outros").
func OpenToUsers(path string) (bool, []string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return false, nil, err
	}
	if st.Mode().Perm()&0o007 != 0 {
		return true, []string{"outros"}, nil
	}
	return false, nil, nil
}

// Describe devolve as permissoes atuais.
func Describe(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%o", st.Mode().Perm()), nil
}
