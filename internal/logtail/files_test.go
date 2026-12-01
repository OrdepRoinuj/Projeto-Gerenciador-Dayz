package logtail_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/logtail"
)

func TestListFilesAndSafeFilePathAllowlist(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "DayZServer_x64.RPT"), []byte("rpt\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "script_2026.log"), []byte("script\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "DayZServer_x64.ADM"), []byte("adm\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mod_config.json"), []byte(`{"secret":1}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "server.cfg"), []byte("password=123"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "subdir"), 0o750))

	files, err := logtail.ListFiles(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name)
	}
	assert.ElementsMatch(t, []string{"DayZServer_x64.RPT", "script_2026.log", "DayZServer_x64.ADM"}, names)

	// Permitidos.
	p, err := logtail.SafeFilePath(dir, "DayZServer_x64.RPT")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "DayZServer_x64.RPT"), p)

	// Bloqueados: JSON, cfg, traversal, separadores, ADS, subpasta.
	for _, bad := range []string{
		"mod_config.json",
		"server.cfg",
		"../secret.log",
		`..\secret.log`,
		"subdir/a.log",
		"DayZServer_x64.RPT:ads",
		"subdir",
		"",
		"..",
	} {
		_, err := logtail.SafeFilePath(dir, bad)
		assert.Error(t, err, "esperava bloqueio para %q", bad)
	}
}

func TestTailLimitRespectsLinesAndBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.RPT")
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "linha-%04d %s\n", i, strings.Repeat("x", 100))
	}
	require.NoError(t, os.WriteFile(path, []byte(sb.String()), 0o600))

	data, off, err := logtail.TailLimit(path, 300, 64*1024)
	require.NoError(t, err)
	assert.Equal(t, int64(sb.Len()), off)
	assert.LessOrEqual(t, len(data), 64*1024)
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	assert.LessOrEqual(t, len(lines), 300)
	assert.Contains(t, lines[len(lines)-1], "linha-0999")
}
