//go:build windows

// Package acl restringe as pastas com segredos em texto puro (configs/ e battleye/, spec §3.6).
package acl

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// restricted da controle total a Administrators (BA), SYSTEM (SY) e ao dono (OW = OWNER RIGHTS):
// o dono e a conta do daemon, que tambem roda a instancia. A heranca do pai e cortada (P), entao
// Users e Authenticated Users perdem o acesso. OICI propaga para arquivos e subpastas.
const restricted = "D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;FA;;;OW)"

// Restrict aplica a ACL restrita na pasta (idempotente).
func Restrict(dir string) error {
	sd, err := windows.SecurityDescriptorFromString(restricted)
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("acl: aplicando em %s: %w", dir, err)
	}
	return nil
}

// Describe devolve a DACL atual em SDDL (diagnostico e testes).
func Describe(dir string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	return sd.String(), nil
}
