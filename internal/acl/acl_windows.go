//go:build windows

// Package acl restringe as pastas com segredos em texto puro (configs/ e battleye/, spec §3.6) e o
// arquivo da chave mestra.
package acl

import (
	"fmt"
	"regexp"

	"golang.org/x/sys/windows"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
)

// restricted da controle total a Administrators (BA), SYSTEM (SY), ao dono (OW = OWNER RIGHTS) e a
// conta virtual do servico (NT SERVICE\ToxicLoopZDaemon). O dono e quem criou a pasta: o daemon,
// que tambem roda a instancia. A conta do servico entra explicitamente para o caso de a pasta ter
// sido criada antes de o daemon virar servico (ex.: ordd rodado no console pelo administrador).
// A heranca do pai e cortada (P), entao Users e Authenticated Users perdem o acesso. OICI propaga
// para arquivos e subpastas.
func restricted() string {
	return "D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;FA;;;OW)(A;OICI;FA;;;" + ServiceSID(service.Name) + ")"
}

// keyFile e a ACL do arquivo da chave mestra: Administrators, SYSTEM e o dono (quem rodou
// "ordd secrets init", que precisa trocar o arquivo na rotacao) com controle total, a conta do
// servico so lendo; ninguem mais (spec §3.6).
func keyFile() string {
	return "D:P(A;;FA;;;BA)(A;;FA;;;SY)(A;;FA;;;OW)(A;;FR;;;" + ServiceSID(service.Name) + ")"
}

func apply(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("acl: aplicando em %s: %w", path, err)
	}
	return nil
}

// Restrict aplica a ACL restrita na pasta (idempotente).
func Restrict(dir string) error { return apply(dir, restricted()) }

// RestrictKeyFile aplica a ACL do arquivo da chave mestra.
func RestrictKeyFile(path string) error { return apply(path, keyFile()) }

// GrantService da a conta virtual do servico controle total, herdavel, sobre a pasta (ORD_DATA_DIR),
// somando ao que ja existe. E o que "ordd service install" faz para o servico abrir o banco.
func GrantService(dir string) error {
	sid, err := windows.StringToSid(ServiceSID(service.Name))
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("acl: lendo %s: %w", dir, err)
	}
	current, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	merged, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, current)
	if err != nil {
		return fmt.Errorf("acl: montando a DACL de %s: %w", dir, err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil); err != nil {
		return fmt.Errorf("acl: aplicando em %s: %w", dir, err)
	}
	return nil
}

// openTrustees sao as contas "de todo mundo" numa DACL: Users, Authenticated Users, Everyone e
// Interactive. Qualquer ACE de permissao para elas deixa a pasta aberta a contas comuns.
var openTrustees = regexp.MustCompile(`\(A;[^;]*;[^;]*;;;(BU|AU|WD|IU|S-1-5-32-545|S-1-5-11|S-1-1-0|S-1-5-4)\)`)

// OpenToUsers informa se a pasta da acesso a contas comuns (e quais), o que expoe o ord.toml e
// deixa trocar o que o servico executa (spec 15.6).
func OpenToUsers(path string) (bool, []string, error) {
	sddl, err := Describe(path)
	if err != nil {
		return false, nil, err
	}
	seen := map[string]bool{}
	var who []string
	for _, m := range openTrustees.FindAllStringSubmatch(sddl, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			who = append(who, m[1])
		}
	}
	return len(who) > 0, who, nil
}

// Describe devolve a DACL atual em SDDL (diagnostico e testes).
func Describe(path string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	return sd.String(), nil
}
