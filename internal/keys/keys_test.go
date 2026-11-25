package keys_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/keys"
)

func write(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o640))
	return path
}

func list(t *testing.T, dir string) []string {
	t.Helper()
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestSync(t *testing.T) {
	d := t.TempDir()
	keysDir := filepath.Join(d, "server", "keys")
	write(t, filepath.Join(keysDir, "dayz.bikey"), "oficial")
	write(t, filepath.Join(keysDir, "antiga.bikey"), "de um mod removido")
	cf := write(t, filepath.Join(d, "cf", "keys", "cf.bikey"), "CF")
	cfDup := write(t, filepath.Join(d, "outro", "Key", "cf.bikey"), "CF") // mesmo nome e conteudo: ok
	write(t, filepath.Join(d, "extra", "manual.bikey"), "admin")
	write(t, filepath.Join(d, "extra", "leia.txt"), "ignorado")

	got, err := keys.Sync(keysDir, []keys.Source{
		{Origin: "mod 1559212036", Path: cf, File: "cf.bikey"},
		{Origin: "mod 9", Path: cfDup, File: "cf.bikey"},
	}, filepath.Join(d, "extra"))
	require.NoError(t, err)
	assert.Equal(t, []string{"cf.bikey", "manual.bikey"}, got)
	assert.ElementsMatch(t, []string{"cf.bikey", "dayz.bikey", "manual.bikey"}, list(t, keysDir))
	b, _ := os.ReadFile(filepath.Join(keysDir, "dayz.bikey"))
	assert.Equal(t, "oficial", string(b), "dayz.bikey nunca e tocada")
}

func TestRejectsTraversalNames(t *testing.T) {
	d := t.TempDir()
	src := write(t, filepath.Join(d, "m", "keys", "x.bikey"), "x")
	_, err := keys.Sync(filepath.Join(d, "keys"), []keys.Source{{Origin: "mod mau", Path: src, File: `..\..\evil.bikey`}}, "")
	require.Error(t, err)
	_, err = os.Stat(filepath.Join(d, "evil.bikey"))
	require.True(t, os.IsNotExist(err))
}

func TestConflictAbortsWithoutChanges(t *testing.T) { // T-7
	d := t.TempDir()
	keysDir := filepath.Join(d, "keys")
	write(t, filepath.Join(keysDir, "antiga.bikey"), "x")
	a := write(t, filepath.Join(d, "a", "keys", "same.bikey"), "A")
	b := write(t, filepath.Join(d, "b", "keys", "same.bikey"), "B")

	_, err := keys.Sync(keysDir, []keys.Source{{Origin: "mod A", Path: a, File: "same.bikey"}, {Origin: "mod B", Path: b, File: "same.bikey"}}, "")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	var ce *keys.ConflictError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, []string{"mod A", "mod B"}, ce.Origins)
	assert.Equal(t, []string{"antiga.bikey"}, list(t, keysDir), "nada muda quando ha conflito")
}
