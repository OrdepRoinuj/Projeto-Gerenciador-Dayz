//go:build dayz && windows

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Garante que removeRoot apaga so a junction, nunca o conteudo do alvo (que no teste real e a
// instalacao do DayZServer).
func TestRemoveRootKeepsJunctionTargets(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "alvo")
	require.NoError(t, os.MkdirAll(filepath.Join(target, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(target, "sub", "importante.pbo"), []byte("x"), 0o640))

	root := filepath.Join(base, "raiz")
	server := filepath.Join(root, "server")
	require.NoError(t, os.MkdirAll(filepath.Join(server, "mpmissions"), 0o750))
	out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(server, "dta"), target).CombinedOutput()
	require.NoError(t, err, string(out))
	require.True(t, isJunction(filepath.Join(server, "dta")))

	require.NoError(t, removeRoot(root))
	_, err = os.Stat(root)
	require.True(t, os.IsNotExist(err), "raiz removida")
	_, err = os.Stat(filepath.Join(target, "sub", "importante.pbo"))
	require.NoError(t, err, "o alvo da junction precisa continuar intacto")
}
