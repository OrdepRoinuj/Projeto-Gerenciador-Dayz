//go:build windows

package acl_test

import (
	"os"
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

	// o dono (este processo) continua lendo e escrevendo, inclusive arquivos novos
	f := filepath.Join(dir, "serverDZ.cfg")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	assert.Equal(t, "x", string(b))
}
