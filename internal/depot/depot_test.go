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

	// path traversal e segmentos invalidos
	for _, bad := range []depot.ModLink{
		{WorkshopID: "..", ActiveVersion: "10"},
		{WorkshopID: "a..b", ActiveVersion: "10"},
		{WorkshopID: "1", ActiveVersion: ".."},
		{WorkshopID: "1/2", ActiveVersion: "10"},
		{WorkshopID: "1\x00", ActiveVersion: "10"},
	} {
		_, err = depot.RelinkPartial(server, depotDir, []depot.ModLink{bad})
		require.Error(t, err, "deve recusar %+v", bad)
	}
}

func TestRelinkPartialWithPendingAndEscape(t *testing.T) {
	dir := t.TempDir()
	depotDir := filepath.Join(dir, "depot")
	server := filepath.Join(dir, "server")
	require.NoError(t, os.MkdirAll(server, 0o750))
	mkVersion(t, depotDir, "100", "1")
	mkVersion(t, depotDir, "200", "2")

	// Cria um link antigo para um mod que sera removido
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@200"), depot.VersionDir(depotDir, "200", "2")))

	res, err := depot.RelinkPartial(server, depotDir, []depot.ModLink{
		{WorkshopID: "100", ActiveVersion: "1"},
		{WorkshopID: "300", ActiveVersion: ""},       // nao baixado
		{WorkshopID: "400", ActiveVersion: "999999"}, // ausente no deposito
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"@100": "created", "@200": "removed"}, actions(res.Changes))
	assert.Equal(t, depot.RelinkSummary{Created: 1, Removed: 1, Pending: 2}, res.Summary)
	require.Len(t, res.Pending, 2)
	assert.Equal(t, depot.PendingMod{WorkshopID: "300", Reason: "not_downloaded"}, res.Pending[0])
	assert.Equal(t, depot.PendingMod{WorkshopID: "400", Version: "999999", Reason: "missing_in_depot"}, res.Pending[1])

	// Junction dentro do deposito apontando para fora deve ser rejeitada
	outside := filepath.Join(dir, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o750))
	escapedDir := depot.VersionDir(depotDir, "500", "1")
	require.NoError(t, os.MkdirAll(filepath.Dir(escapedDir), 0o750))
	require.NoError(t, depot.CreateJunction(escapedDir, outside))
	_, err = depot.RelinkPartial(server, depotDir, []depot.ModLink{{WorkshopID: "500", ActiveVersion: "1"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapa do deposito")
}

func TestResolveLinkNamesSanitizationAndCollisions(t *testing.T) {
	// Sanitizacao: prefixo @, acentos, espacos -> _, proibidos Windows/CLI, reservados, limite 64, fallback.
	assert.Equal(t, "CF", depot.SanitizeModFolderName("@CF", "1559212036"))
	assert.Equal(t, "Community_Online_Tools", depot.SanitizeModFolderName("Community Online Tools", "1564026768"))
	assert.Equal(t, "Acao_Caca", depot.SanitizeModFolderName("Ação & Caça; =<>:\"/\\|?*", "10"))
	assert.Equal(t, "Trim_Dots", depot.SanitizeModFolderName("...Trim..Dots. ", "11"))
	assert.Equal(t, "12", depot.SanitizeModFolderName("!!!", "12"))
	assert.Equal(t, "CON_13", depot.SanitizeModFolderName("CON", "13"))
	assert.Equal(t, "nul.txt_14", depot.SanitizeModFolderName("nul.txt", "14"))
	longName := depot.SanitizeModFolderName("SuperLongModName_"+string(make([]byte, 0))+"1234567890_1234567890_1234567890_1234567890_1234567890", "15")
	assert.LessOrEqual(t, len(longName), 64)

	// Colisao case-insensitive (incluindo mod pendente) e determinismo independente da ordem.
	modsA := []depot.ModLink{
		{WorkshopID: "100", Name: "Custom Pack", ActiveVersion: "1"},
		{WorkshopID: "200", Name: "custom pack", ActiveVersion: ""}, // pendente
		{WorkshopID: "300", Name: "VPPAdminTools", ActiveVersion: "1"},
	}
	modsB := []depot.ModLink{modsA[2], modsA[1], modsA[0]}

	resA := depot.ResolveLinkNames(modsA)
	resB := depot.ResolveLinkNames(modsB)
	assert.Equal(t, resA, resB)
	assert.Equal(t, "@Custom_Pack_100", resA["100"])
	assert.Equal(t, "@custom_pack_200", resA["200"])
	assert.Equal(t, "@VPPAdminTools", resA["300"])
}

func TestRelinkMigratesLegacyIDAndPreservesExternalJunction(t *testing.T) {
	dir := t.TempDir()
	depotDir := filepath.Join(dir, "depot")
	server := filepath.Join(dir, "server")
	extDir := filepath.Join(dir, "external_mod")
	require.NoError(t, os.MkdirAll(server, 0o750))
	require.NoError(t, os.MkdirAll(extDir, 0o750))
	v1 := mkVersion(t, depotDir, "1559212036", "1731004800")

	// Junction legada @<ID> apontando para o deposito + junction manual externa fora do deposito.
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@1559212036"), v1))
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@ManualExternal"), extDir))

	ch, err := depot.Relink(server, depotDir, []depot.ModLink{
		{WorkshopID: "1559212036", Name: "Community Online Tools", ActiveVersion: "1731004800"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"@1559212036":             "removed",
		"@Community_Online_Tools": "created",
	}, actions(ch))

	got, err := depot.ReadJunction(filepath.Join(server, "@Community_Online_Tools"))
	require.NoError(t, err)
	assert.Equal(t, v1, got)
	assert.False(t, depot.IsJunction(filepath.Join(server, "@1559212036")))

	// Junction manual externa permanece intacta.
	extGot, err := depot.ReadJunction(filepath.Join(server, "@ManualExternal"))
	require.NoError(t, err)
	assert.Equal(t, extDir, extGot)
}

func TestRemoveModJunctionsSafetyAndPreservation(t *testing.T) {
	dir := t.TempDir()
	depotDir := filepath.Join(dir, "depot")
	server := filepath.Join(dir, "server")
	missionDir := filepath.Join(server, "mpmissions", "dayzOffline.chernarusplus")
	extDir := filepath.Join(dir, "external_mod")
	require.NoError(t, os.MkdirAll(missionDir, 0o750))
	require.NoError(t, os.MkdirAll(extDir, 0o750))
	missionFile := filepath.Join(missionDir, "init.c")
	require.NoError(t, os.WriteFile(missionFile, []byte("// keep"), 0o640))

	v1 := mkVersion(t, depotDir, "1559212036", "1731004800")
	vOther := mkVersion(t, depotDir, "1564026768", "1730120000")

	// Junction canonica (@Community_Framework), junction legada residual (@1559212036),
	// junction de outro mod (@COT), junction externa (@ManualExternal) e pasta comum (@RegularDir).
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@Community_Framework"), v1))
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@1559212036"), v1))
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@COT"), vOther))
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@ManualExternal"), extDir))
	require.NoError(t, os.MkdirAll(filepath.Join(server, "@RegularDir"), 0o750))

	removed, err := depot.RemoveModJunctions(server, depotDir, "1559212036", []depot.ModLink{
		{WorkshopID: "1559212036", Name: "Community Framework", ActiveVersion: "1731004800"},
		{WorkshopID: "1564026768", Name: "COT", ActiveVersion: "1730120000"},
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"@Community_Framework", "@1559212036"}, removed)

	assert.False(t, depot.IsJunction(filepath.Join(server, "@Community_Framework")))
	assert.False(t, depot.IsJunction(filepath.Join(server, "@1559212036")))
	assert.True(t, depot.IsJunction(filepath.Join(server, "@COT")), "junction de outro mod preservada")
	assert.True(t, depot.IsJunction(filepath.Join(server, "@ManualExternal")), "junction externa preservada")
	assert.DirExists(t, filepath.Join(server, "@RegularDir"), "pasta comum preservada")
	assert.DirExists(t, v1, "remover junctions nao apaga o alvo no deposito")

	missionBytes, err := os.ReadFile(missionFile)
	require.NoError(t, err)
	assert.Equal(t, "// keep", string(missionBytes), "mpmissions nunca e tocado")
}
