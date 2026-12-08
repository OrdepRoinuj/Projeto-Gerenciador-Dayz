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

func TestPublishForceReplacesSafely(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "cache", "1559212036")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "cf.pbo"), []byte("corrompido"), 0o640))
	depotDir := filepath.Join(d, "depot")

	first, err := depot.Publish(depotDir, "1559212036", "1731004800", src)
	require.NoError(t, err)

	// Atualiza o cache com arquivo integro e re-publica via PublishForce.
	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "cf.pbo"), []byte("integro-reparado"), 0o640))
	repaired, err := depot.PublishForce(depotDir, "1559212036", "1731004800", src)
	require.NoError(t, err)
	assert.False(t, repaired.Existed)
	assert.NotEqual(t, first.ContentHash, repaired.ContentHash)
	assert.NoDirExists(t, repaired.Path+".repair.tmp")
	assert.NoDirExists(t, repaired.Path+".repair.old")
	b, err := os.ReadFile(filepath.Join(repaired.Path, "addons", "cf.pbo"))
	require.NoError(t, err)
	assert.Equal(t, "integro-reparado", string(b))

	_, err = depot.PublishForce(depotDir, "..", "1", src)
	require.Error(t, err)
}

func TestPublishAndLocalVersionRejectJunctionsAndInvalidSources(t *testing.T) {
	d := t.TempDir()
	depotDir := filepath.Join(d, "depot")
	outside := filepath.Join(d, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("nope"), 0o640))

	// 1. Raiz de origem e uma junction.
	rootJunc := filepath.Join(d, "root_junc")
	require.NoError(t, depot.CreateJunction(rootJunc, outside))

	_, err := depot.LocalVersion(rootJunc)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)
	_, err = depot.Publish(depotDir, "local_junc", "sha256-0000000000000000", rootJunc)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)
	_, err = depot.PublishForce(depotDir, "local_junc", "sha256-0000000000000000", rootJunc)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)

	// 2. Junction aninhada dentro da arvore copiada.
	src := filepath.Join(d, "mod_with_junc")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "ok.pbo"), []byte("ok"), 0o640))
	require.NoError(t, depot.CreateJunction(filepath.Join(src, "escape"), outside))

	_, err = depot.LocalVersion(src)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)
	_, err = depot.Publish(depotDir, "local_nested", "sha256-1111111111111111", src)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)
	assert.NoDirExists(t, depot.VersionDir(depotDir, "local_nested", "sha256-1111111111111111"))
	assert.NoDirExists(t, depot.VersionDir(depotDir, "local_nested", "sha256-1111111111111111")+".tmp")

	// 3. Origem que e arquivo comum (nao diretorio).
	fileSrc := filepath.Join(d, "not_a_dir.txt")
	require.NoError(t, os.WriteFile(fileSrc, []byte("x"), 0o640))
	_, err = depot.Publish(depotDir, "local_file", "sha256-2222222222222222", fileSrc)
	require.ErrorIs(t, err, depot.ErrInvalidModSource)

	// 4. Symlink de arquivo dentro da arvore (quando permitido pelo SO).
	symSrc := filepath.Join(d, "mod_with_sym")
	require.NoError(t, os.MkdirAll(symSrc, 0o750))
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(symSrc, "leak.txt")); err == nil {
		_, err = depot.LocalVersion(symSrc)
		require.ErrorIs(t, err, depot.ErrInvalidModSource)
		_, err = depot.Publish(depotDir, "local_sym", "sha256-3333333333333333", symSrc)
		require.ErrorIs(t, err, depot.ErrInvalidModSource)
	}
}
