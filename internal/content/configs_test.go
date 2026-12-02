package content

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

const sampleEffectAreaJSON = `{
    "Areas": [
        {
            "AreaName": "Rify",
            "Type": "ContaminatedArea_Static"
        }
    ]
}
`

const sampleEconomyXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<economy>
    <dynamic init="1" load="1" respawn="1" save="1"/>
</economy>
`

const sampleIgnoreListXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<ignore>
    <type name="Land_Wreck_S1023"/>
</ignore>
`

// TestT50MissionConfigsBlockingAndValidation e o criterio de aceitacao T-50 (CR-002 / §13.8):
//   - Bloqueia db/types.xml (e arquivos com editor estruturado proprio / fora de escopo) retornando
//     ConfigBlockedError com redirecionamento para o editor dedicado;
//   - Permite abrir e salvar cfgEffectArea.json, db/economy.xml e cfgignorelist.xml no rascunho
//     com validacao estrita de sintaxe JSON/XML e sem tocar no disco.
func TestT50MissionConfigsBlockingAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="mod_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"custom/mod_types.xml":        "<types/>\n",
		"cfgEffectArea.json":          sampleEffectAreaJSON,
		"cfgundergroundtriggers.json": "{\n    \"Triggers\": []\n}\n",
		"db/economy.xml":              sampleEconomyXML,
		"cfgignorelist.xml":           sampleIgnoreListXML,
		"cfgweather.xml":              "<weather reset=\"0\" enable=\"1\"/>\n",
		"mapgrouppos.xml":             "<map/>\n",
		"init.c":                      "void main() {}\n",
		"env/wolf_territories.xml":    "<territory-type/>\n",
	})

	// 1. Listagem inclui apenas secundarios permitidos (nunca db/types.xml, mod_types.xml, cfgweather.xml, mapgrouppos.xml, init.c)
	list, err := e.s.ListMissionConfigs(ctx, "chernarus_1")
	require.NoError(t, err)
	gotPaths := make([]string, 0, len(list.Files))
	for _, f := range list.Files {
		gotPaths = append(gotPaths, lower(f.Path))
	}
	assert.Contains(t, gotPaths, "cfgeffectarea.json")
	assert.Contains(t, gotPaths, "cfgundergroundtriggers.json")
	assert.Contains(t, gotPaths, "db/economy.xml")
	assert.Contains(t, gotPaths, "cfgignorelist.xml")
	for _, forbidden := range []string{"db/types.xml", "custom/mod_types.xml", "cfgweather.xml", "cfgeconomycore.xml", "mapgrouppos.xml", "init.c", "env/wolf_territories.xml"} {
		assert.NotContains(t, gotPaths, forbidden)
	}

	// 2. Bloqueio de db/types.xml e custom/mod_types.xml -> redireciona para loot
	for _, p := range []string{"db/types.xml", "custom/mod_types.xml"} {
		_, err := e.s.ReadMissionConfig(ctx, "chernarus_1", p)
		var blocked *ConfigBlockedError
		require.ErrorAs(t, err, &blocked, "deve bloquear %s", p)
		assert.Equal(t, "loot", blocked.Editor)
		assert.Equal(t, "/content/:slug/loot", blocked.RedirectPath)

		_, err = e.s.SaveMissionConfig(ctx, "chernarus_1", SaveMissionConfigRequest{Path: p, Content: "<types/>", DraftRev: 0}, "admin")
		require.ErrorAs(t, err, &blocked, "save tambem deve bloquear %s", p)
	}

	// Outros editores estruturados bloqueados com rota correta
	for p, wantEditor := range map[string]string{
		"cfgeconomycore.xml":       "economy-core",
		"cfgweather.xml":           "weather",
		"cfglimitsdefinition.xml":  "definitions",
		"cfggameplay.json":         "gameplay",
		"env/wolf_territories.xml": "territories",
	} {
		_, err := e.s.ReadMissionConfig(ctx, "chernarus_1", p)
		var blocked *ConfigBlockedError
		require.ErrorAs(t, err, &blocked, "deve bloquear %s", p)
		assert.Equal(t, wantEditor, blocked.Editor)
	}

	// Fora de escopo e path traversal recusados
	for _, badPath := range []string{"mapgrouppos.xml", "mapgroupproto.xml", "areaflags.map", "init.c", "../serverDZ.cfg", "profiles/x.json", "storage_1/x.xml"} {
		_, err := e.s.ReadMissionConfig(ctx, "chernarus_1", badPath)
		require.Error(t, err, "deve recusar %s", badPath)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
		var blocked *ConfigBlockedError
		assert.False(t, errors.As(err, &blocked))
	}

	// 3. cfgEffectArea.json: leitura + validacao estrita JSON + grava so no rascunho
	ef, err := e.s.ReadMissionConfig(ctx, "chernarus_1", "cfgEffectArea.json")
	require.NoError(t, err)
	assert.Equal(t, "json", ef.Format)
	assert.Equal(t, sampleEffectAreaJSON, ef.Content)

	for _, badJSON := range []string{"", "   ", `{"Areas": [}`, `{"Areas": []} trailing`} {
		_, err := e.s.SaveMissionConfig(ctx, "chernarus_1", SaveMissionConfigRequest{Path: "cfgEffectArea.json", Content: badJSON, DraftRev: 0}, "admin")
		require.Error(t, err, "deve rejeitar JSON invalido: %q", badJSON)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	newJSON := "{\n    \"Areas\": [\n        {\"AreaName\": \"Pavlovo\"}\n    ]\n}\n"
	saved, err := e.s.SaveMissionConfig(ctx, "chernarus_1", SaveMissionConfigRequest{Path: "cfgEffectArea.json", Content: newJSON, DraftRev: 0}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(1), saved.DraftRev)
	assert.Equal(t, "json", saved.Format)
	assert.Equal(t, sampleEffectAreaJSON, e.disk(t, "cfgEffectArea.json"), "disco intacto ate publicar")

	ef2, err := e.s.ReadMissionConfig(ctx, "chernarus_1", "cfgEffectArea.json")
	require.NoError(t, err)
	assert.True(t, ef2.InDraft)
	assert.Equal(t, newJSON, ef2.Content)

	// 4. db/economy.xml e cfgignorelist.xml: validacao estrita XML + grava so no rascunho
	for _, badXML := range []string{"", "<economy><dynamic>", "<economy><a name=\"x&y\"/></economy>", "<a/><b/>", "<!-- so comentario -->"} {
		_, err := e.s.SaveMissionConfig(ctx, "chernarus_1", SaveMissionConfigRequest{Path: "db/economy.xml", Content: badXML, DraftRev: saved.DraftRev}, "admin")
		require.Error(t, err, "deve rejeitar XML invalido: %q", badXML)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	newEcon := "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<economy>\n    <dynamic init=\"1\" load=\"1\" respawn=\"0\" save=\"1\"/>\n</economy>\n"
	savedXML, err := e.s.SaveMissionConfig(ctx, "chernarus_1", SaveMissionConfigRequest{Path: "db/economy.xml", Content: newEcon, DraftRev: saved.DraftRev}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(2), savedXML.DraftRev)
	assert.Equal(t, "xml", savedXML.Format)
	assert.Equal(t, sampleEconomyXML, e.disk(t, "db/economy.xml"), "disco intacto ate publicar")

	ig, err := e.s.ReadMissionConfig(ctx, "chernarus_1", "cfgignorelist.xml")
	require.NoError(t, err)
	assert.Equal(t, "xml", ig.Format)
	assert.Equal(t, sampleIgnoreListXML, ig.Content)
}
