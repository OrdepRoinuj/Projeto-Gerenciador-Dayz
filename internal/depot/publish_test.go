package depot_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
)

func TestPublishIsAtomicImmutableAndIndexesKeys(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "cache", "1559212036")
	for rel, content := range map[string]string{
		"addons/cf.pbo":           "pbo",
		"addons/cf.pbo.cf.bisign": "sig",
		"Keys/CF.bikey":           "chave",
		"mod.cpp":                 "name = \"CF\";",
		"extras/naokey.bikey":     "fora de keys/",
	} {
		p := filepath.Join(src, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o640))
	}
	depotDir := filepath.Join(d, "depot")

	p, err := depot.Publish(depotDir, "1559212036", "1731004800", src)
	require.NoError(t, err)
	assert.False(t, p.Existed)
	assert.Equal(t, depot.VersionDir(depotDir, "1559212036", "1731004800"), p.Path)
	assert.NoDirExists(t, p.Path+".tmp")
	require.Len(t, p.BiKeys, 1, "so .bikey dentro de keys/ ou key/")
	assert.Equal(t, "CF.bikey", p.BiKeys[0].File)
	assert.Equal(t, "Keys/CF.bikey", p.BiKeys[0].Rel)
	assert.Positive(t, p.SizeBytes)
	assert.Len(t, p.ContentHash, 64)

	// O cache muda (novo download), mas a versao publicada e imutavel.
	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "cf.pbo"), []byte("pbo novo"), 0o640))
	again, err := depot.Publish(depotDir, "1559212036", "1731004800", src)
	require.NoError(t, err)
	assert.True(t, again.Existed)
	assert.Equal(t, p.ContentHash, again.ContentHash)
	b, _ := os.ReadFile(filepath.Join(p.Path, "addons", "cf.pbo"))
	assert.Equal(t, "pbo", string(b), "a copia nao e um hardlink do cache (S-5)")

	v1, err := depot.LocalVersion(src)
	require.NoError(t, err)
	assert.Regexp(t, `^sha256-[0-9a-f]{16}$`, v1)

	_, err = depot.Publish(depotDir, "../x", "1", src)
	require.Error(t, err)
}
