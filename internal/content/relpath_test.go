package content

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
)

// TestCleanRelPath e o T-35 (spec §13.3).
func TestCleanRelPath(t *testing.T) {
	for _, bad := range []string{
		"db/CON.xml", "db/types.xml.", "db/TYPES~1.XML", "con", "lpt9.txt", "db/nul", "db/com1.json",
		"../x.xml", "db/../../x", `db\types.xml`, "/db/types.xml", "C:/x.xml", "db/types.xml:ads",
		"db//types.xml", "./db/types.xml", "db/tipo .xml ", "db/a|b.xml", "db/a?.xml", "db/\x01.xml", "",
		"storage_1/players.db", "STORAGE_1/players.db", "storage_custom/data/types.xml", "storage_",
		"profiles/DayZServer.RPT", "PROFILES/cfggameplay.json", "profiles",
	} {
		_, err := cleanRelPath(bad, true)
		require.Error(t, err, "%q", bad)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), bad)
	}
	a, err := cleanRelPath("db/Types.xml", true)
	require.NoError(t, err)
	b, err := cleanRelPath("db/types.xml", true)
	require.NoError(t, err)
	assert.Equal(t, a, b, "no Windows Types.xml e types.xml sao a mesma chave")
	c, _ := cleanRelPath("db/Types.xml", false)
	assert.Equal(t, "db/Types.xml", c, "fora do Windows a grafia vale")
	for _, ok := range []string{"cfgeconomycore.xml", "db/types.xml", "custom/my_types.xml", "env/zombie_territories.xml", "loadouts/a-b.c.json"} {
		_, err := cleanRelPath(ok, true)
		assert.NoError(t, err, ok)
	}
}

func TestResolveStaysInside(t *testing.T) {
	dir := t.TempDir()
	mission := filepath.Join(dir, "mpmissions", "ord.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types/>"), 0o640))
	outside := filepath.Join(dir, "fora")
	require.NoError(t, os.MkdirAll(outside, 0o750))

	p, err := Resolve(mission, "db/types.xml")
	require.NoError(t, err)
	assert.FileExists(t, p)
	p, err = Resolve(mission, "custom/novo/types.xml")
	require.NoError(t, err, "arquivo novo em pasta nova")
	assert.Contains(t, p, filepath.Join("ord.chernarusplus", "custom", "novo"))

	// junction dentro da missao apontando para fora: recusada
	require.NoError(t, depot.CreateJunction(filepath.Join(mission, "link"), outside))
	_, err = Resolve(mission, "link/x.xml")
	require.Error(t, err, "junction que sai da missao")
	_, err = Resolve(mission, "../fora/x.xml")
	require.Error(t, err)
}
