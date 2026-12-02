package content

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

const sampleCfgEnvironmentXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<env>
    <!-- Ambiente de teste -->
    <territories>
        <file path="env/zombie_territories.xml"/>
        <file path="env/wolf_territories.xml"/>
        <territory type="Ambient" name="Zombie" behavior="DZZombieBeh">
            <file usable="zombie_territories"/>
        </territory>
        <territory type="Herd" name="Wolf" behavior="DZGroupBeh">
            <file usable="wolf_territories"/>
        </territory>
    </territories>
</env>
`

const sampleZombieTerritoriesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<territory-type>
    <!-- Zonas urbanas de infectados -->
    <territory color="4294901760">
        <zone name="InfectedCity" smin="0" smax="0" dmin="3" dmax="5" x="6500" z="2500" r="90"/>
        <!-- Comentario preservado entre zonas -->
        <zone name="InfectedMilitary" smin="1" smax="2" dmin="4" dmax="8" x="4500.5" z="10200.25" r="150"/>
    </territory>
</territory-type>
`

const sampleWolfTerritoriesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<territory-type>
    <territory color="4294944000">
        <zone name="WolfWest" smin="0" smax="0" dmin="3" dmax="6" x="2200" z="8100" r="300"/>
    </territory>
</territory-type>
`

const sampleBearTerritoriesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<territory-type>
    <territory color="4288230143">
        <zone name="BearNorth" smin="0" smax="0" dmin="1" dmax="2" x="3100" z="13400" r="250"/>
    </territory>
</territory-type>
`

func TestTerritoriesReadAndWorldSize(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfgenvironment.xml":         sampleCfgEnvironmentXML,
		"env/zombie_territories.xml": sampleZombieTerritoriesXML,
		"env/wolf_territories.xml":   sampleWolfTerritoriesXML,
		"env/bear_territories.xml":   sampleBearTerritoriesXML, // nao registrado em cfgenvironment.xml
	})

	view, err := e.s.Territories(ctx, "chernarus_1")
	require.NoError(t, err)

	assert.Equal(t, "chernarusplus", view.World)
	assert.Equal(t, float64(15360), view.WorldSize)
	assert.Equal(t, "builtin", view.WorldSizeSource)
	assert.True(t, view.HasEnvConfig)
	assert.Len(t, view.Definitions, 2)
	require.Len(t, view.Files, 3)

	// Ordem preservada: registrados primeiro (zombie, wolf), depois descobertos em env/ (bear)
	assert.Equal(t, "env/zombie_territories.xml", view.Files[0].Path)
	assert.Equal(t, "Zombie", view.Files[0].Name)
	assert.Equal(t, "infected", view.Files[0].Category)
	assert.True(t, view.Files[0].Registered)
	assert.Equal(t, 2, view.Files[0].ZoneCount)
	assert.Equal(t, "#ff0000", view.Files[0].ColorHex)
	require.Len(t, view.Files[0].Groups, 1)
	assert.Equal(t, "4294901760", view.Files[0].Groups[0].ColorRaw)
	assert.Equal(t, "InfectedCity", view.Files[0].Groups[0].Zones[0].Name)
	assert.Equal(t, 6500.0, view.Files[0].Groups[0].Zones[0].X)
	assert.Equal(t, 2500.0, view.Files[0].Groups[0].Zones[0].Z)
	assert.Equal(t, 90.0, view.Files[0].Groups[0].Zones[0].R)
	assert.Equal(t, 4500.5, view.Files[0].Groups[0].Zones[1].X)
	assert.Equal(t, 10200.25, view.Files[0].Groups[0].Zones[1].Z)

	assert.Equal(t, "env/wolf_territories.xml", view.Files[1].Path)
	assert.Equal(t, "Wolf", view.Files[1].Name)
	assert.Equal(t, "wolves", view.Files[1].Category)
	assert.True(t, view.Files[1].Registered)
	assert.Equal(t, 1, view.Files[1].ZoneCount)

	assert.Equal(t, "env/bear_territories.xml", view.Files[2].Path)
	assert.Equal(t, "bears", view.Files[2].Category)
	assert.False(t, view.Files[2].Registered)
	assert.Equal(t, 1, view.Files[2].ZoneCount)
}

func TestTerritoriesPatchPreservesBytesAndLeavesDiskUntouched(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfgenvironment.xml":         sampleCfgEnvironmentXML,
		"env/zombie_territories.xml": sampleZombieTerritoriesXML,
	})

	// 1. Add nova zona no rascunho
	addRes, err := e.s.SaveTerritoryZone(ctx, "chernarus_1", SaveTerritoryZoneRequest{
		Action:     "add",
		File:       "env/zombie_territories.xml",
		GroupIndex: 0,
		Name:       "InfectedAirfield",
		SMin:       0,
		SMax:       2,
		DMin:       5,
		DMax:       10,
		X:          4700,
		Z:          10100,
		R:          200,
		DraftRev:   0,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(1), addRes.DraftRev)
	assert.Equal(t, 2, addRes.ZoneIndex)

	f, err := e.s.Read(ctx, "chernarus_1", "env/zombie_territories.xml")
	require.NoError(t, err)
	assert.True(t, f.InDraft)
	got := string(f.Content)
	assert.Contains(t, got, "<!-- Zonas urbanas de infectados -->")
	assert.Contains(t, got, "<!-- Comentario preservado entre zonas -->")
	assert.Contains(t, got, `<zone name="InfectedCity" smin="0" smax="0" dmin="3" dmax="5" x="6500" z="2500" r="90"/>`)
	assert.Contains(t, got, `<zone name="InfectedAirfield" smin="0" smax="2" dmin="5" dmax="10" x="4700" z="10100" r="200"/>`)

	// 2. Update na primeira zona: preserva comentario e demais zonas intactas
	updRes, err := e.s.SaveTerritoryZone(ctx, "chernarus_1", SaveTerritoryZoneRequest{
		Action:     "update",
		File:       "env/zombie_territories.xml",
		GroupIndex: 0,
		ZoneIndex:  0,
		Name:       "InfectedCityUpdated",
		SMin:       1,
		SMax:       3,
		DMin:       4,
		DMax:       6,
		X:          6600.5,
		Z:          2600,
		R:          110,
		DraftRev:   addRes.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(2), updRes.DraftRev)

	f, err = e.s.Read(ctx, "chernarus_1", "env/zombie_territories.xml")
	require.NoError(t, err)
	got = string(f.Content)
	assert.Contains(t, got, "<!-- Comentario preservado entre zonas -->")
	assert.Contains(t, got, `<zone name="InfectedCityUpdated" smin="1" smax="3" dmin="4" dmax="6" x="6600.5" z="2600" r="110"/>`)
	assert.Contains(t, got, `<zone name="InfectedMilitary" smin="1" smax="2" dmin="4" dmax="8" x="4500.5" z="10200.25" r="150"/>`)

	// 3. Delete na segunda zona (InfectedMilitary)
	delRes, err := e.s.SaveTerritoryZone(ctx, "chernarus_1", SaveTerritoryZoneRequest{
		Action:     "delete",
		File:       "env/zombie_territories.xml",
		GroupIndex: 0,
		ZoneIndex:  1,
		DraftRev:   updRes.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(3), delRes.DraftRev)

	f, err = e.s.Read(ctx, "chernarus_1", "env/zombie_territories.xml")
	require.NoError(t, err)
	got = string(f.Content)
	assert.Contains(t, got, "<!-- Zonas urbanas de infectados -->")
	assert.Contains(t, got, "<!-- Comentario preservado entre zonas -->")
	assert.Contains(t, got, `InfectedCityUpdated`)
	assert.Contains(t, got, `InfectedAirfield`)
	assert.NotContains(t, got, `InfectedMilitary`)

	// Disco permanece 100% intocado byte a byte
	diskBytes, err := os.ReadFile(filepath.Join(e.mission, "env", "zombie_territories.xml"))
	require.NoError(t, err)
	assert.Equal(t, sampleZombieTerritoriesXML, string(diskBytes))

	// Leitura efetiva reflete estado do rascunho
	view, err := e.s.Territories(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, view.Files, 2)
	assert.Equal(t, "env/zombie_territories.xml", view.Files[0].Path)
	assert.True(t, view.Files[0].InDraft)
	assert.Equal(t, 2, view.Files[0].ZoneCount)
	assert.Equal(t, "env/wolf_territories.xml", view.Files[1].Path)
	assert.NotEmpty(t, view.Files[1].Warnings)
}

func TestTerritoriesValidationAndPathSecurity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfgenvironment.xml":         sampleCfgEnvironmentXML,
		"env/zombie_territories.xml": sampleZombieTerritoriesXML,
		"db/types.xml":               "<types/>\n",
	})

	cases := []struct {
		name string
		req  SaveTerritoryZoneRequest
	}{
		{
			name: "raio zero",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: 100, Z: 100, R: 0, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "raio negativo",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: 100, Z: 100, R: -10, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "coordenada negativa",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: -1, Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "coordenada NaN",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: math.NaN(), Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "smin maior que smax",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: 100, Z: 100, R: 50, SMin: 5, SMax: 2, DMin: 1, DMax: 2},
		},
		{
			name: "dmin maior que dmax",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/zombie_territories.xml", Name: "Z", X: 100, Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 8, DMax: 4},
		},
		{
			name: "path traversal ../db/types.xml",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "../db/types.xml", Name: "Z", X: 100, Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "path traversal env/../db/types.xml",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "env/../db/types.xml", Name: "Z", X: 100, Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "fora de env/",
			req:  SaveTerritoryZoneRequest{Action: "add", File: "db/types.xml", Name: "Z", X: 100, Z: 100, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2},
		},
		{
			name: "acao invalida",
			req:  SaveTerritoryZoneRequest{Action: "truncate", File: "env/zombie_territories.xml", Name: "Z", X: 100, Z: 100, R: 50},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.s.SaveTerritoryZone(ctx, "chernarus_1", tc.req, "admin")
			require.Error(t, err)
			assert.Equal(t, cli.ExitUsage, cli.Code(err), err.Error())
		})
	}
}

func TestTerritoriesGracefulWhenEnvMissing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Missao sem cfgenvironment.xml e sem pasta env/
	writeMission(t, e.mission, map[string]string{
		"db/types.xml": "<types/>\n",
	})

	view, err := e.s.Territories(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, view.HasEnvConfig)
	assert.Empty(t, view.Files)
	assert.NotEmpty(t, view.Warnings)
	assert.Equal(t, float64(15360), view.WorldSize)
}
