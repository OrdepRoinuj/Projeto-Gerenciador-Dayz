package content

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveCEChainOriginsOverridesAndDuplicates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile: `<types>
    <type name="AKM">
        <nominal>10</nominal>
        <min>5</min>
    </type>
    <type name="Apple">
        <nominal>30</nominal>
    </type>
    <type name="akm">
        <nominal>2</nominal>
    </type>
</types>
`,
		"db/events.xml": "<events/>\n",
		"cfgeconomycore.xml": `<economycore>
    <ce folder="db">
        <file name="types.xml" type="types"/>
    </ce>
    <ce folder="custom/mod_a">
        <file name="mod_a_types.xml" type="types"/>
        <file name="mod_a_events.xml" type="events"/>
    </ce>
    <ce folder="custom/empty_ce">
        <file name="only_globals.xml" type="globals"/>
    </ce>
    <ce folder="custom\mod_b">
        <file name="mod_b_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"custom/mod_a/mod_a_types.xml": `<types>
    <type name="AKM">
        <nominal>15</nominal>
    </type>
    <type name="ModGun">
        <nominal>4</nominal>
    </type>
</types>
`,
		"custom/mod_a/mod_a_events.xml":    "<events/>\n",
		"custom/empty_ce/only_globals.xml": "<variables/>\n",
		"custom/mod_b/mod_b_types.xml": `<types>
    <type name="ModGun">
        <nominal>8</nominal>
    </type>
    <type name="ModGun">
        <nominal>9</nominal>
    </type>
    <type name="AKM">
        <nominal>25</nominal>
    </type>
</types>
`,
	})

	chain, err := e.s.ResolveCE(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.True(t, chain.HasEconomyCore)

	// Ordem dos arquivos de tipos: db/types.xml primeiro (sem duplicar por estar no <ce folder="db">), depois mod_a e mod_b
	typeFiles := chain.FilesOfType("types")
	require.Len(t, typeFiles, 3)
	assert.Equal(t, "db/types.xml", typeFiles[0].Path)
	assert.Equal(t, "base", typeFiles[0].Source)
	assert.Equal(t, "custom/mod_a/mod_a_types.xml", typeFiles[1].Path)
	assert.Equal(t, "ce", typeFiles[1].Source)
	assert.Equal(t, "custom/mod_b/mod_b_types.xml", typeFiles[2].Path)
	assert.Equal(t, "ce", typeFiles[2].Source)

	// Outros tipos CE tambem resolvidos na ordem
	eventFiles := chain.FilesOfType("events")
	require.Len(t, eventFiles, 2)
	assert.Equal(t, "db/events.xml", eventFiles[0].Path)
	assert.Equal(t, "custom/mod_a/mod_a_events.xml", eventFiles[1].Path)
	assert.Len(t, chain.FilesOfType("globals"), 1)

	// Origem efetiva (last-wins)
	akm, ok := chain.LookupType("akm")
	require.True(t, ok)
	assert.Equal(t, "custom/mod_b/mod_b_types.xml", akm.File)
	assert.Equal(t, "ce", akm.Source)
	require.NotNil(t, akm.Row.Numbers["nominal"])
	assert.Equal(t, 25, *akm.Row.Numbers["nominal"])

	apple, ok := chain.LookupType("Apple")
	require.True(t, ok)
	assert.Equal(t, "db/types.xml", apple.File)
	assert.Equal(t, "base", apple.Source)

	modGun, ok := chain.LookupType("MODGUN")
	require.True(t, ok)
	assert.Equal(t, "custom/mod_b/mod_b_types.xml", modGun.File)
	require.NotNil(t, modGun.Row.Numbers["nominal"])
	assert.Equal(t, 8, *modGun.Row.Numbers["nominal"], "mantem primeira definicao no arquivo e registra duplicata do mesmo arquivo")

	// Duplicatas dentro do mesmo arquivo
	require.Len(t, chain.Duplicates, 2)
	assert.Equal(t, TypeDuplicate{Name: "akm", File: "db/types.xml", FirstLine: 2, Line: 9}, chain.Duplicates[0])
	assert.Equal(t, TypeDuplicate{Name: "ModGun", File: "custom/mod_b/mod_b_types.xml", FirstLine: 2, Line: 5}, chain.Duplicates[1])

	// Overrides entre arquivos (db/ -> mod_a, mod_a -> mod_b)
	require.Len(t, chain.Overrides, 3)
	assert.Equal(t, TypeOverride{
		Name: "AKM", PreviousFile: "db/types.xml", PreviousLine: 2,
		File: "custom/mod_a/mod_a_types.xml", Line: 2,
	}, chain.Overrides[0])
	assert.Equal(t, TypeOverride{
		Name: "ModGun", PreviousFile: "custom/mod_a/mod_a_types.xml", PreviousLine: 5,
		File: "custom/mod_b/mod_b_types.xml", Line: 2,
	}, chain.Overrides[1])
	assert.Equal(t, TypeOverride{
		Name: "AKM", PreviousFile: "custom/mod_a/mod_a_types.xml", PreviousLine: 2,
		File: "custom/mod_b/mod_b_types.xml", Line: 8,
	}, chain.Overrides[2])

	// Rascunho sobrescreve disco na resolucao CE
	e.save(t, "custom/mod_b/mod_b_types.xml", "<types>\n    <type name=\"AKM\"><nominal>99</nominal></type>\n</types>\n")
	chain2, err := e.s.ResolveCE(ctx, "chernarus_1")
	require.NoError(t, err)
	akm2, ok := chain2.LookupType("AKM")
	require.True(t, ok)
	require.NotNil(t, akm2.Row.Numbers["nominal"])
	assert.Equal(t, 99, *akm2.Row.Numbers["nominal"])
}

func TestResolveCEGracefulMissingEconomyCoreAndEmptyCE(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// 1. cfgeconomycore.xml ausente
	require.NoError(t, os.Remove(filepath.Join(e.mission, "cfgeconomycore.xml")))
	chain, err := e.s.ResolveCE(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, chain.HasEconomyCore)
	require.Len(t, chain.FilesOfType("types"), 1)
	assert.Equal(t, "db/types.xml", chain.FilesOfType("types")[0].Path)
	akm, ok := chain.LookupType("AKM")
	require.True(t, ok)
	assert.Equal(t, "db/types.xml", akm.File)
	assert.Empty(t, chain.Duplicates)
	assert.Empty(t, chain.Overrides)

	// 2. cfgeconomycore.xml com pastas <ce> sem arquivos de types
	writeMission(t, e.mission, map[string]string{
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom/vazio"/>
    <ce folder="custom/so_events">
        <file name="ev.xml" type="events"/>
    </ce>
</economycore>
`,
		"custom/so_events/ev.xml": "<events/>\n",
	})
	chain, err = e.s.ResolveCE(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.True(t, chain.HasEconomyCore)
	require.Len(t, chain.FilesOfType("types"), 1)
	require.Len(t, chain.FilesOfType("events"), 1)
	assert.Equal(t, "custom/so_events/ev.xml", chain.FilesOfType("events")[0].Path)
}

func TestWorldSizeTableAndCaseInsensitiveLookup(t *testing.T) {
	assert.GreaterOrEqual(t, len(WorldSize), 35, "tabela expandida para ~35-40 mapas")

	// Oficiais + comunidade + case-insensitive + nome de missao
	cases := []struct {
		query string
		want  float64
	}{
		{"chernarusplus", 15360},
		{"ChernarusPlus", 15360},
		{"dayzOffline.chernarusplus", 15360},
		{"enoch", 12800},
		{"sakhal", 15360},
		{"Banov", 15360},
		{"BANOV", 15360},
		{"Esseker", 12800},
		{"TakistanPlus", 12800},
		{"ord.TakistanPlus", 12800},
		{"Bitterroot", 12288},
		{"dayzOffline.Bitterroot", 12288},
		{"Alteria", 8192},
		{"PNW", 10240},
		{"Deadfall", 10240},
		{"Pripyat", 20480},
		{"DeerIsle", 16384},
		{"Namalsk", 12800},
		{"Chiemsee", 10240},
		{"Rostow", 14336},
		{"Iztek", 8192},
		{"Valning", 10240},
		{"Melkart", 20480},
		{"StuartIsland", 5120},
		{"Hashima", 5120},
		{"Avalon", 12288},
		{"Vela", 10240},
		{"Yiprit", 20480},
		{"Anastara", 10240},
		{"Barrington", 10240},
		{"Lux", 15360},
		{"Arsteinen", 15360},
		{"NYHEIM", 5120},
		{"Gryfen", 10240},
		{"vis_island", 20480},
		{"VIS_ISLAND", 20480},
	}
	for _, tc := range cases {
		size, ok := LookupWorldSize(tc.query)
		assert.True(t, ok, "mapa esperado na tabela: %s", tc.query)
		assert.InDelta(t, tc.want, size, 0, "tamanho de %s", tc.query)
	}

	// Fallback para mapas desconhecidos ou vazios
	for _, miss := range []string{"", "   ", "mapa_desconhecido_xyz", "dayzOffline.mapa_desconhecido"} {
		size, ok := LookupWorldSize(miss)
		assert.False(t, ok, "nao deve encontrar %q", miss)
		assert.Zero(t, size)
	}

	// Integracao com Service.Map e fallback configurado
	e := newEnv(t)
	ctx := context.Background()
	info, err := e.s.Map(ctx, "banov")
	require.NoError(t, err)
	assert.Equal(t, MapInfo{Map: "banov", WorldSize: 15360, Source: "builtin"}, info)

	unk, err := e.s.Map(ctx, "mapa_custom_novo")
	require.NoError(t, err)
	assert.Equal(t, MapInfo{Map: "mapa_custom_novo", WorldSize: 0, Source: "unknown"}, unk)
}
