package depot_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
)

func mkVersion(t *testing.T, depotDir, id, ver string) string {
	t.Helper()
	d := depot.VersionDir(depotDir, id, ver)
	require.NoError(t, os.MkdirAll(filepath.Join(d, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(d, "addons", "x.pbo"), []byte(id+ver), 0o640))
	return d
}

func actions(ch []depot.Change) map[string]string {
	out := map[string]string{}
	for _, c := range ch {
		out[filepath.Base(c.Link)] = c.Action
	}
	return out
}

func TestJunctionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "alvo")
	require.NoError(t, os.MkdirAll(target, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(target, "a.txt"), []byte("ok"), 0o640))
	link := filepath.Join(dir, "@1559212036")

	require.NoError(t, depot.CreateJunction(link, target))
	assert.True(t, depot.IsJunction(link))
	got, err := depot.ReadJunction(link)
	require.NoError(t, err)
	assert.Equal(t, target, got)
	b, err := os.ReadFile(filepath.Join(link, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "ok", string(b), "o conteudo e acessivel pelo link")

	require.NoError(t, depot.RemoveJunction(link))
	_, err = os.Stat(filepath.Join(target, "a.txt"))
	require.NoError(t, err, "remover o link nao apaga o alvo")

	require.Error(t, depot.CreateJunction(link, "relativo"))
	require.ErrorIs(t, depot.RemoveJunction(target), depot.ErrNotJunction, "pasta comum nao e removida")
}

func TestRelink(t *testing.T) {
	dir := t.TempDir()
	depotDir := filepath.Join(dir, "depot")
	server := filepath.Join(dir, "server")
	require.NoError(t, os.MkdirAll(server, 0o750))
	mkVersion(t, depotDir, "1559212036", "1731004800")
	v2 := mkVersion(t, depotDir, "1559212036", "1732400000")
	mkVersion(t, depotDir, "1564026768", "1730120000")
	mkVersion(t, depotDir, "local_tweaks", "sha256-abc")

	// 1) cria do zero
	ch, err := depot.Relink(server, depotDir, []depot.ModLink{
		{WorkshopID: "1559212036", ActiveVersion: "1731004800"},
		{WorkshopID: "1564026768", ActiveVersion: "1730120000"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"@1559212036": "created", "@1564026768": "created"}, actions(ch))

	// pasta manual sem relacao com o banco fica intacta
	require.NoError(t, os.MkdirAll(filepath.Join(server, "@ManualMod"), 0o750))

	// 2) CF atualizado, COT removido, mod local adicionado
	ch, err = depot.Relink(server, depotDir, []depot.ModLink{
		{WorkshopID: "1559212036", ActiveVersion: "1732400000"},
		{WorkshopID: "local_tweaks", ActiveVersion: "sha256-abc"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"@1559212036": "retargeted", "@1564026768": "removed", "@local_tweaks": "created"}, actions(ch))
	got, _ := depot.ReadJunction(filepath.Join(server, "@1559212036"))
	assert.Equal(t, v2, got)
	_, err = os.Stat(filepath.Join(server, "@ManualMod"))
	require.NoError(t, err)
	_, err = os.Stat(depot.VersionDir(depotDir, "1564026768", "1730120000"))
	require.NoError(t, err, "remover a junction nao apaga a versao do deposito")

	// 3) idempotente
	ch, err = depot.Relink(server, depotDir, []depot.ModLink{
		{WorkshopID: "1559212036", ActiveVersion: "1732400000"},
		{WorkshopID: "local_tweaks", ActiveVersion: "sha256-abc"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"@1559212036": "kept", "@local_tweaks": "kept"}, actions(ch))
}

func TestRelinkErrors(t *testing.T) {
	dir := t.TempDir()
	depotDir := filepath.Join(dir, "depot")
	server := filepath.Join(dir, "server")
	require.NoError(t, os.MkdirAll(server, 0o750))
	mkVersion(t, depotDir, "1", "10")

	_, err := depot.Relink(server, depotDir, []depot.ModLink{{WorkshopID: "1"}})
	require.Error(t, err, "sem versao baixada")
	_, err = depot.Relink(server, depotDir, []depot.ModLink{{WorkshopID: "1", ActiveVersion: "99"}})
	require.Error(t, err, "versao ausente no deposito")

	require.NoError(t, os.MkdirAll(filepath.Join(server, "@1"), 0o750)) // copia manual colidindo
	_, err = depot.Relink(server, depotDir, []depot.ModLink{{WorkshopID: "1", ActiveVersion: "10"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pasta comum")
}
