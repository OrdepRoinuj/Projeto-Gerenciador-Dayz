package bootdiag_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

func TestClassify(t *testing.T) {
	cases := map[string][]string{
		bootdiag.MissingAddon:  {"15:53:36.131 ENGINE : PBO Load", "15:53:37.000 Warning Message: Addon 'expansion_core' requires addon 'JM_CF_Scripts'"},
		bootdiag.ScriptCompile: {"16:14:14.000 SCRIPT    (E): Can't compile \"World\" script module!"},
		bootdiag.UnsignedPBO:   {"Player kicked: signature check failed, wrong .bisign for @Mod\\addons\\x.pbo"},
		bootdiag.EconomyLoad:   {"[CE][Hive] :: ERROR: types.xml unexpected token at line 42"},
		bootdiag.PortInUse:     {"NETWORK: bind failed, port 2302 already in use"},
		bootdiag.BattlEyeInit:  {"BattlEye Server: Failed to initialize"},
	}
	for want, lines := range cases {
		code, hint, matched := bootdiag.Classify(lines)
		assert.Equal(t, want, code, strings.Join(lines, " | "))
		assert.NotEmpty(t, hint, want)
		assert.NotEmpty(t, matched, want)
	}

	code, _, matched := bootdiag.Classify([]string{"tudo certo", "15:54:56.848  --- Termination successfully completed ---"})
	assert.Equal(t, bootdiag.Unknown, code)
	assert.Empty(t, matched)
}

func TestClassifyKeepsAtMostMaxLines(t *testing.T) {
	var lines []string
	for range 50 {
		lines = append(lines, "Missing addon 'x'")
	}
	_, _, matched := bootdiag.Classify(lines)
	assert.Len(t, matched, bootdiag.MaxLines)
}

func TestTailNewestAndGracefulEnd(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "DayZServer_x64_old.RPT")
	newer := filepath.Join(dir, "DayZServer_x64_new.RPT")
	require.NoError(t, os.WriteFile(old, []byte("antigo\n"), 0o600))
	require.NoError(t, os.WriteFile(newer, []byte("linha 1\nENGINE : Game destroyed.\n15:54:56.848  --- Termination successfully completed ---\n"), 0o600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(old, past, past))

	lines := bootdiag.TailNewest(dir, "*.RPT", 1<<20)
	require.Len(t, lines, 3)
	assert.True(t, bootdiag.GracefulEnd(dir))

	require.NoError(t, os.WriteFile(newer, []byte("crash no meio\n"), 0o600))
	assert.False(t, bootdiag.GracefulEnd(dir))
	assert.Nil(t, bootdiag.TailNewest(dir, "*.nada", 10))
}
