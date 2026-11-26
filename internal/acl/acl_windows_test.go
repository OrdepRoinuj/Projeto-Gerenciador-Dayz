//go:build windows

package acl_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
)

func TestRestrict(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "configs")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, acl.Restrict(dir))
	require.NoError(t, acl.Restrict(dir), "idempotente")

	sddl, err := acl.Describe(dir)
	require.NoError(t, err)
	t.Logf("DACL: %s", sddl)
	assert.Contains(t, sddl, "D:P", "heranca cortada")
	for _, sid := range []string{";;;BU)", ";;;AU)", ";;;WD)"} {
		assert.NotContains(t, sddl, sid, "Users, Authenticated Users e Everyone sem acesso")
	}
	assert.True(t, strings.Contains(sddl, ";;;BA)") && strings.Contains(sddl, ";;;SY)"))
	assert.Contains(t, sddl, acl.ServiceSID("ToxicLoopZDaemon"), "a conta do servico entra mesmo se a pasta foi criada por outra conta")

	// o dono (este processo) continua lendo e escrevendo, inclusive arquivos novos
	f := filepath.Join(dir, "serverDZ.cfg")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	assert.Equal(t, "x", string(b))
}

func TestRestrictKeyFileAndGrantService(t *testing.T) {
	f := filepath.Join(t.TempDir(), "master.key.dpapi")
	require.NoError(t, os.WriteFile(f, []byte("blob"), 0o600))
	require.NoError(t, acl.RestrictKeyFile(f))
	sddl, err := acl.Describe(f)
	require.NoError(t, err)
	t.Logf("chave: %s", sddl)
	assert.Contains(t, sddl, "D:P")
	assert.Contains(t, sddl, ";;;"+acl.ServiceSID("ToxicLoopZDaemon")+")")
	for _, sid := range []string{";;;BU)", ";;;AU)", ";;;WD)"} {
		assert.NotContains(t, sddl, sid)
	}

	dir := filepath.Join(t.TempDir(), "data")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, acl.GrantService(dir))
	first, err := acl.Describe(dir)
	require.NoError(t, err)
	t.Logf("dados: %s", first)
	assert.Contains(t, first, acl.ServiceSID("ToxicLoopZDaemon"))
	// o Windows divide GENERIC_ALL herdavel em duas ACEs (a pasta e as herdeiras); repetir nao soma
	require.NoError(t, acl.GrantService(dir))
	second, err := acl.Describe(dir)
	require.NoError(t, err)
	assert.Equal(t, strings.Count(first, acl.ServiceSID("ToxicLoopZDaemon")), strings.Count(second, acl.ServiceSID("ToxicLoopZDaemon")), "idempotente")
}

// Validacao real (spec 15.6): a pasta de dados herdava "Usuarios autenticados: Modificar" da raiz.
func TestOpenToUsersAndRestrictClosesIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ToxicLoopZ")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	out, err := exec.Command("icacls", dir, "/grant", "*S-1-5-11:(OI)(CI)M", "*S-1-5-32-545:(OI)(CI)RX").CombinedOutput()
	require.NoError(t, err, string(out))

	open, who, err := acl.OpenToUsers(dir)
	require.NoError(t, err)
	assert.True(t, open)
	assert.Subset(t, who, []string{"AU", "BU"})

	require.NoError(t, acl.Restrict(dir))
	open, who, err = acl.OpenToUsers(dir)
	require.NoError(t, err)
	assert.False(t, open, "depois do Restrict so administradores, SYSTEM, dono e o servico: %v", who)
}
