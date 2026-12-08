package content

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/missions"
)

const limitsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories>
        <category name="weapons"/>
    </categories>
    <tags>
        <tag name="floor"/>
    </tags>
    <usageflags>
        <usage name="Military"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
    </valueflags>
</lists>
`

const badTypes = `<types>
    <type name="AKM">
        <nominal>5</nominal>
        <min>8</min>
        <category name="weapons"/>
        <usage name="Militar"/>
        <value name="Tier1"/>
    </type>
    <type name="Apple">
        <nominal>3</nominal>
        <min>1</min>
    </type>
    <type name="akm">
        <nominal>1</nominal>
    </type>
</types>
`

func writeMission(t *testing.T, mission string, files map[string]string) {
	t.Helper()
	for rel, data := range files {
		p := filepath.Join(mission, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o640))
	}
}

func rules(ps []Problem) map[string]int {
	out := map[string]int{}
	for _, p := range ps {
		out[p.Rule]++
	}
	return out
}

func fixIDs(ps []Problem) []string {
	var out []string
	for _, p := range ps {
		if p.Fix != nil {
			out = append(out, p.Fix.ID)
		}
	}
	sort.Strings(out)
	return out
}

// TestValidatorRulesAndFixes e o T-29 mais as demais regras da spec §13.5.
func TestValidatorRulesAndFixes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile:         badTypes,
		"cfglimitsdefinition.xml": limitsXML,
		"cfgeconomycore.xml":      "<economycore>\n    <ce folder=\"custom\">\n        <file name=\"sumiu.xml\" type=\"types\"/>\n    </ce>\n</economycore>\n",
		"custom/extra_types.xml":  "<types>\n    <type name=\"Rifle2\">\n        <nominal>1</nominal>\n    </type>\n</types>\n",
		"cfgspawnabletypes.xml":   "<spawnabletypes>\n    <type name=\"AKM\"/>\n    <type name=\"Fantasma\"/>\n</spawnabletypes>\n",
		"db/events.xml":           "<events>\n    <event name=\"StaticHeliCrash\">\n        <nominal>3</nominal>\n        <position>fixed</position>\n        <active>1</active>\n    </event>\n    <event name=\"AnimalBear\">\n        <nominal>2</nominal>\n        <position>fixed</position>\n        <active>1</active>\n    </event>\n</events>\n",
		"cfgeventspawns.xml":      "<eventposdef>\n    <event name=\"VehicleTransitBus\">\n        <pos x=\"10\" z=\"10\" a=\"0\"/>\n    </event>\n    <event name=\"Outro\">\n        <pos x=\"99999\" z=\"10\" a=\"0\"/>\n    </event>\n</eventposdef>\n",
	})

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	got := rules(ps)
	assert.Equal(t, 1, got[RuleMinNominal], "AKM min 8 > nominal 5")
	assert.Equal(t, 1, got[RuleLimits], "usage Militar desconhecido")
	assert.Equal(t, 1, got[RuleDuplicate], "akm duplica AKM (sem diferenciar maiusculas)")
	assert.Equal(t, 1, got[RuleMissingFile], "custom/sumiu.xml registrado e inexistente")
	assert.Equal(t, 1, got[RuleUnregistered], "custom/extra_types.xml nao registrado")
	assert.Equal(t, 1, got[RuleUnknownClass], "Fantasma fora dos tipos")
	assert.Equal(t, 1, got[RuleEventNoSpawn], "StaticHeliCrash sem pontos (AnimalBear usa territorio)")
	assert.Equal(t, 2, got[RuleOrphanSpawn], "VehicleTransitBus e Outro sem evento")
	assert.Equal(t, 1, got[RuleOutOfWorld], "x=99999 fora de chernarusplus")
	assert.Equal(t, "error", ps[0].Severity, "erros primeiro")

	// publicacao bloqueada
	e.save(t, "db/types.xml", badTypes+"<!-- toque -->\n")
	_, err = e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.ErrorIs(t, err, ErrInvalid)

	// correcoes: so o rascunho muda (T-29)
	st, _ := e.s.Status(ctx, "chernarus_1")
	ids := fixIDs(ps)
	require.Len(t, ids, 7, "min, limite, duplicado, registro ausente, nao registrado, 2 orfaos")
	_, changed, err := e.s.ApplyFixes(ctx, "chernarus_1", ids, st.DraftRev, "dono")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "cfgeventspawns.xml", "cfglimitsdefinition.xml", "db/types.xml"}, changed)
	assert.Equal(t, badTypes, e.disk(t, "db/"+typesFile), "a correcao nunca escreve em disco")
	assert.Equal(t, limitsXML, e.disk(t, "cfglimitsdefinition.xml"))

	f, _ := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	assert.Contains(t, string(f.Content), "<min>5</min>")
	assert.NotContains(t, string(f.Content), `name="akm"`)
	assert.Contains(t, string(f.Content), "<!-- toque -->", "a correcao parte do rascunho, nao do disco")
	l, _ := e.s.Read(ctx, "chernarus_1", "cfglimitsdefinition.xml")
	assert.Contains(t, string(l.Content), "        <usage name=\"Military\"/>\n        <usage name=\"Militar\"/>\n", "mesmo recuo dos irmaos")
	ec, _ := e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	assert.NotContains(t, string(ec.Content), "sumiu.xml")
	assert.Contains(t, string(ec.Content), `<file name="extra_types.xml" type="types"/>`)

	ps, err = e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	left := rules(ps)
	for _, r := range []string{RuleMinNominal, RuleLimits, RuleDuplicate, RuleMissingFile, RuleUnregistered, RuleOrphanSpawn} {
		assert.Zero(t, left[r], "corrigido: %s", r)
	}
	assert.Zero(t, left[RuleOutOfWorld], "o ponto fora do mapa era do evento orfao removido")
	assert.Equal(t, 1, left[RuleUnknownClass], "sem correcao automatica: continua")
	assert.Equal(t, 1, left[RuleEventNoSpawn], "sem correcao automatica: continua")

	_, _, err = e.s.ApplyFixes(ctx, "chernarus_1", []string{"min_gt_nominal:db/types.xml:akm"}, 999, "dono")
	assert.Error(t, err, "correcao que nao se aplica mais")
}

func TestCatalogAndModItems(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"cfglimitsdefinition.xml": limitsXML})
	modDir := filepath.Join(t.TempDir(), "depot", "mods", "1559212036", "1")
	writeMission(t, modDir, map[string]string{
		"Extras/CF_types.xml": "<types>\n    <type name=\"AKM\"><nominal>1</nominal></type>\n    <type name=\"CF_Radio\"><nominal>2</nominal><category name=\"weapons\"/></type>\n</types>\n",
		"addons/x.pbo":        "binario",
	})
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('1559212036','Community Framework','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('1559212036','1',?,1,'h',1)`, modDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','1559212036','mod',1,1,'1')`)
	require.NoError(t, err)

	items, err := e.s.Catalog(ctx, "chernarus_1", "")
	require.NoError(t, err)
	byName := map[string]Item{}
	for _, it := range items {
		byName[it.Source+":"+it.Name] = it
	}
	assert.True(t, byName["mission:AKM"].InMission)
	assert.True(t, byName["mod:AKM"].InMission, "o AKM do mod ja existe na missao")
	radio := byName["mod:CF_Radio"]
	assert.False(t, radio.InMission)
	assert.Equal(t, "Community Framework", radio.ModName)
	assert.Equal(t, "weapons", radio.Category)
	found, _ := e.s.Catalog(ctx, "chernarus_1", "radio")
	require.Len(t, found, 1)

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	var mod *Problem
	for i := range ps {
		if ps[i].Rule == RuleModNoEconomy {
			mod = &ps[i]
		}
	}
	require.NotNil(t, mod)
	assert.Contains(t, mod.Message, "1 item(ns) do mod Community Framework")
	st, _ := e.s.Status(ctx, "chernarus_1")
	_, changed, err := e.s.ApplyFixes(ctx, "chernarus_1", []string{mod.Fix.ID}, st.DraftRev, "dono")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/community_framework.xml"}, changed)
	ps, _ = e.s.Validate(ctx, "chernarus_1")
	assert.Zero(t, rules(ps)[RuleModNoEconomy], "importado e registrado (no rascunho)")
}

// TestVanillaMissionsHaveNoErrors valida as missoes vanilla reais: o validador nao pode acusar
// erro onde o jogo funciona (avisos sao permitidos e listados no log).
func TestVanillaMissionsHaveNoErrors(t *testing.T) {
	files := missions.Files(t, ".xml")
	roots := map[string]bool{}
	for _, f := range files {
		if strings.EqualFold(filepath.Base(f), "cfgeconomycore.xml") && strings.Contains(strings.ToLower(filepath.Dir(f)), "dayzoffline.") {
			roots[filepath.Dir(f)] = true
		}
	}
	if len(roots) == 0 {
		t.Skip("nenhuma missao vanilla (dayzOffline.*) nas pastas de ORD_TEST_MISSIONS")
	}
	ctx := context.Background()
	for root := range roots {
		t.Run(filepath.Base(root), func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
			require.NoError(t, err)
			defer func() { _ = st.Close() }()
			_, err = st.Migrate(ctx)
			require.NoError(t, err)
			instRoot := filepath.Join(dir, "inst")
			folder := "ord." + strings.TrimPrefix(strings.ToLower(filepath.Base(root)), "dayzoffline.")
			require.NoError(t, copyTree(root, filepath.Join(instRoot, "server", "mpmissions", folder)))
			require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "v", Name: "v", RootPath: instRoot,
				MissionTemplate: filepath.Base(root), MissionFolder: folder, GamePort: 2302, QueryPort: 27016, RconPort: 2310,
				RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
			s := &Service{Cfg: &config.Config{ContentMaxFileMB: 50, ContentHistoryMax: 50}, Store: st}
			ps, err := s.Validate(ctx, "v")
			require.NoError(t, err)
			eco, _ := os.ReadFile(filepath.Join(root, "cfgeconomycore.xml"))
			if strings.Contains(string(eco), "<ce ") { // missao de servidor (com arquivos proprios): so registra
				for _, p := range ps {
					t.Logf("[%s] %s:%d %s", p.Severity, p.Path, p.Line, p.Message)
				}
				return
			}
			for _, p := range ps {
				if p.Severity != "error" {
					continue
				}
				// erro de dados real do vanilla (Sakhal 1.28+): a regra acerta, e a correcao e um clique
				if p.Rule == RuleMinNominal && strings.HasPrefix(p.Message, "BatteryCharger:") {
					t.Logf("erro conhecido do vanilla: %s", p.Message)
					continue
				}
				t.Errorf("erro em missao vanilla: %s:%d [%s] %s", p.Path, p.Line, p.Rule, p.Message)
			}
			t.Logf("%s: %d aviso(s): %v", filepath.Base(root), len(ps), rules(ps))
		})
	}
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if !strings.HasSuffix(strings.ToLower(p), ".xml") && !strings.HasSuffix(strings.ToLower(p), ".json") {
			return nil // .map e outros binarios grandes nao interessam ao validador
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o640)
	})
}

// TestT49CraftedAutofixAndEventGroups e o criterio de aceitacao T-49 (CR-002 / §13.5):
//   - item crafted="1" com nominal="5" (e min="2") gera Aviso com autofix via xmlpatch preservando o XML;
//   - referencia quebrada cfgeventspawns.xml -> cfgeventgroups.xml gera Aviso sem falsos positivos
//     em ZmbM*, ZmbF* e Animal*.
func TestT49CraftedAutofixAndEventGroups(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	craftedXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- item craftado com spawn indevido -->
    <type name="ImprovisedExplosive">
        <nominal>5</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>2</min>
        <quantmin>-1</quantmin>
        <quantmax>-1</quantmax>
        <cost>100</cost>
        <flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="1" deloot="0"/>
    </type>
    <!-- item craftado ja zerado: nao deve acusar -->
    <type name="Fireplace">
        <nominal>0</nominal>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <min>0</min>
        <quantmin>-1</quantmin>
        <quantmax>-1</quantmax>
        <cost>100</cost>
        <flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="1" deloot="0"/>
    </type>
</types>
`
	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile: craftedXML,
		"db/events.xml": `<events>
    <event name="StaticPoliceCar">
        <nominal>3</nominal>
        <position>fixed</position>
        <active>1</active>
    </event>
    <event name="StaticBrokenEvent">
        <nominal>2</nominal>
        <position>fixed</position>
        <active>1</active>
    </event>
    <event name="ZmbM_Patrol">
        <nominal>5</nominal>
        <position>fixed</position>
        <active>1</active>
    </event>
    <event name="AnimalBear">
        <nominal>2</nominal>
        <position>fixed</position>
        <active>1</active>
    </event>
</events>
`,
		"cfgeventspawns.xml": `<eventposdef>
    <event name="StaticPoliceCar">
        <pos x="1000" z="2000" a="0" group="PoliceCar"/>
        <pos x="1010" z="2010" a="0" group="ZmbM_PolicemanFat"/>
        <pos x="1020" z="2020" a="0" group="ZmbF_NurseFat"/>
        <pos x="1030" z="2030" a="0" group="Animal_CanisLupus_Grey"/>
    </event>
    <event name="StaticBrokenEvent">
        <pos x="3000" z="4000" a="90" group="GrupoInexistente"/>
        <pos x="3010" z="4010" a="90" group="GrupoInexistente"/>
    </event>
</eventposdef>
`,
		"cfgeventgroups.xml": `<eventgroupdef>
    <group name="PoliceCar">
        <child type="Land_Wreck_sed01_aban1_police" x="0" z="0" a="0"/>
    </group>
</eventgroupdef>
`,
	})

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)

	var craftedProbs, groupProbs []Problem
	for _, p := range ps {
		assert.NotEqual(t, "error", p.Severity, "T-49 deve reportar avisos, nao erros: %+v", p)
		switch p.Rule {
		case RuleCraftedSpawn:
			craftedProbs = append(craftedProbs, p)
		case RuleEventGroupMissing:
			groupProbs = append(groupProbs, p)
		case RuleEventNoSpawn:
			t.Errorf("falso positivo de evento sem spawn (ZmbM*/Animal*): %+v", p)
		}
	}

	// 1. crafted="1" com nominal="5" e min="2" -> exatamente 1 Aviso com autofix
	require.Len(t, craftedProbs, 1)
	assert.Equal(t, "warning", craftedProbs[0].Severity)
	assert.Equal(t, "db/types.xml", craftedProbs[0].Path)
	require.NotNil(t, craftedProbs[0].Fix)

	// 2. referencia quebrada em cfgeventspawns.xml -> cfgeventgroups.xml sem falsos positivos em ZmbM*/ZmbF*/Animal*
	require.Len(t, groupProbs, 1)
	assert.Equal(t, "warning", groupProbs[0].Severity)
	assert.Equal(t, "cfgeventspawns.xml", groupProbs[0].Path)
	assert.Contains(t, groupProbs[0].Message, "GrupoInexistente")
	assert.Nil(t, groupProbs[0].Fix)

	// 3. autofix zera nominal e min preservando o restante do XML byte a byte via xmlpatch (sem tocar disco)
	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	_, changed, err := e.s.ApplyFixes(ctx, "chernarus_1", []string{craftedProbs[0].Fix.ID}, st.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, []string{"db/types.xml"}, changed)
	assert.Equal(t, craftedXML, e.disk(t, "db/"+typesFile), "autofix nunca escreve em disco")

	f, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	want := strings.NewReplacer(
		"<nominal>5</nominal>", "<nominal>0</nominal>",
		"<min>2</min>", "<min>0</min>",
	).Replace(craftedXML)
	assert.Equal(t, want, string(f.Content), "xmlpatch preserva comentarios, recuo e demais itens byte a byte")

	// Apos aplicar o autofix, o aviso de crafted="1" some
	ps2, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Zero(t, rules(ps2)[RuleCraftedSpawn])
	assert.Equal(t, 1, rules(ps2)[RuleEventGroupMissing])
}

func TestWeatherValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	validWeather := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<weather reset="0" enable="1">
    <overcast>
        <current actual="0.45" time="120" duration="240"/>
        <limits min="0.0" max="1.0"/>
        <timelimits min="900" max="1800"/>
        <changelimits min="0.0" max="1.0"/>
    </overcast>
    <fog>
        <current actual="0.05" time="0" duration="32768"/>
        <limits min="0.0" max="1.0"/>
        <timelimits min="900" max="1800"/>
        <changelimits min="0.0" max="1.0"/>
    </fog>
    <rain>
        <current actual="0.0" time="0" duration="32768"/>
        <limits min="0.0" max="1.0"/>
        <timelimits min="60" max="120"/>
        <changelimits min="0.0" max="1.0"/>
        <thresholds min="0.5" max="1.0" end="120"/>
    </rain>
    <snowfall>
        <current actual="0.0" time="0" duration="32768"/>
        <limits min="0.0" max="1.0"/>
        <timelimits min="60" max="300"/>
        <changelimits min="0.0" max="1.0"/>
        <thresholds min="0.5" max="1.0" end="120"/>
    </snowfall>
    <windMagnitude>
        <current actual="8.0" time="120" duration="240"/>
        <limits min="0.0" max="20.0"/>
        <timelimits min="120" max="240"/>
        <changelimits min="0.0" max="20.0"/>
    </windMagnitude>
    <windDirection>
        <current actual="0.0" time="120" duration="240"/>
        <limits min="-3.14" max="3.14"/>
        <timelimits min="60" max="120"/>
        <changelimits min="-1.0" max="1.0"/>
    </windDirection>
    <storm density="1.0" threshold="0.9" timeout="45"/>
</weather>
`
	writeMission(t, e.mission, map[string]string{"cfgweather.xml": validWeather})
	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Zero(t, rules(ps)[RuleWeatherInvalid], "clima vanilla/Sakhal valido nao gera erro")

	invalidWeather := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<weather reset="0" enable="1">
    <overcast>
        <limits min="0.8" max="0.2"/>
        <timelimits min="-10" max="100"/>
        <changelimits min="0.0" max="1.5"/>
    </overcast>
    <fog>
        <limits min="-0.1" max="1.2"/>
        <timelimits min="600" max="300"/>
    </fog>
    <rain>
        <changelimits min="0.7" max="0.2"/>
        <thresholds min="0.9" max="0.4" end="-5"/>
    </rain>
    <snowfall>
        <limits min="0.0" max="1.3"/>
        <thresholds min="-0.2" max="1.5"/>
    </snowfall>
    <windMagnitude>
        <limits min="-2.0" max="10.0"/>
        <changelimits min="15.0" max="5.0"/>
    </windMagnitude>
    <windDirection>
        <limits min="-4.0" max="4.0"/>
        <changelimits min="2.0" max="-1.0"/>
    </windDirection>
    <storm density="1.5" threshold="-0.1" timeout="-10"/>
</weather>
`
	e.save(t, "cfgweather.xml", invalidWeather)
	ps, err = e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)

	var wErrs []Problem
	for _, p := range ps {
		if p.Rule == RuleWeatherInvalid {
			assert.Equal(t, "error", p.Severity)
			assert.Equal(t, "cfgweather.xml", p.Path)
			wErrs = append(wErrs, p)
		}
	}
	assert.GreaterOrEqual(t, len(wErrs), 14, "todos os limites/limiares invalidos devem gerar Erro")
}

func TestTypesAndLimitsInvariants(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	limitsUserXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<user_lists>
    <usageflags>
        <user name="MilGroup">
            <usage name="Military"/>
        </user>
        <user name="BrokenGroup">
            <usage name="FlagInexistente"/>
        </user>
    </usageflags>
    <valueflags>
        <user name="LowTier">
            <value name="Tier1"/>
        </user>
    </valueflags>
</user_lists>
`
	validTypes := `<types>
    <type name="GoodItem">
        <nominal>10</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>5</min>
        <quantmin>-1</quantmin>
        <quantmax>-1</quantmax>
        <cost>100</cost>
        <flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <tag name="floor"/>
        <usage user="MilGroup"/>
        <value user="LowTier"/>
    </type>
    <type name="GoodQuant">
        <nominal>4</nominal>
        <lifetime>3600</lifetime>
        <restock>1800</restock>
        <min>2</min>
        <quantmin>10</quantmin>
        <quantmax>80</quantmax>
        <cost>50</cost>
        <flags count_in_cargo="1" count_in_map="1"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier1"/>
    </type>
</types>
`
	ceBadTypes := `<types>
    <type name="BadFields">
        <nominal>-1</nominal>
        <lifetime>0</lifetime>
        <restock>-5</restock>
        <min>-2</min>
        <quantmin>-1</quantmin>
        <quantmax>50</quantmax>
        <cost>150</cost>
        <flags count_in_cargo="2" count_in_map="1"/>
        <category name="desconhecida"/>
        <tag name="tag_invalida"/>
        <usage user="GrupoUserInexistente"/>
        <value name="Tier99"/>
    </type>
    <type name="BadQuantOrder">
        <nominal>5</nominal>
        <lifetime>-10</lifetime>
        <restock>0</restock>
        <min>8</min>
        <quantmin>80</quantmin>
        <quantmax>20</quantmax>
        <cost>-1</cost>
    </type>
    <type name="BadQuantRange">
        <nominal>2</nominal>
        <lifetime>600</lifetime>
        <min>1</min>
        <quantmin>0</quantmin>
        <quantmax>101</quantmax>
        <cost>100</cost>
    </type>
</types>
`
	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml":     limitsXML,
		"cfglimitsdefinitionuser.xml": limitsUserXML,
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="ce_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"db/" + typesFile:     validTypes,
		"custom/ce_types.xml": ceBadTypes,
	})

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)

	var invMsgs, limMsgs []string
	for _, p := range ps {
		switch p.Rule {
		case RuleTypeInvalid:
			assert.Equal(t, "error", p.Severity)
			assert.Equal(t, "custom/ce_types.xml", p.Path, "GoodItem/GoodQuant nao devem gerar erro")
			invMsgs = append(invMsgs, p.Message)
		case RuleLimits:
			assert.Equal(t, "error", p.Severity)
			limMsgs = append(limMsgs, p.Message)
		}
	}

	assert.Equal(t, 1, rules(ps)[RuleMinNominal], "BadQuantOrder min 8 > nominal 5")

	// Verifica todas as invariantes de types.xml
	allInv := strings.Join(invMsgs, "\n")
	assert.Contains(t, allInv, "nominal -1 negativo")
	assert.Contains(t, allInv, "min -2 negativo")
	assert.Contains(t, allInv, `lifetime invalido "0"`)
	assert.Contains(t, allInv, `lifetime invalido "-10"`)
	assert.Contains(t, allInv, `restock invalido "-5"`)
	assert.Contains(t, allInv, "devem ser ambos -1 ou ambos entre 0 e 100")
	assert.Contains(t, allInv, "quantmin (80) maior que quantmax (20)")
	assert.Contains(t, allInv, "fora da faixa 0..100")
	assert.Contains(t, allInv, `cost invalido "150"`)
	assert.Contains(t, allInv, `cost invalido "-1"`)
	assert.Contains(t, allInv, `flag count_in_cargo="2" invalida`)

	// Verifica referencias cruzadas em cfglimitsdefinition.xml e cfglimitsdefinitionuser.xml sobre arquivos CE
	allLim := strings.Join(limMsgs, "\n")
	assert.Contains(t, allLim, `category "desconhecida"`)
	assert.Contains(t, allLim, `tag "tag_invalida"`)
	assert.Contains(t, allLim, `usage "GrupoUserInexistente"`)
	assert.Contains(t, allLim, `value "Tier99"`)
	assert.Contains(t, allLim, `usage "FlagInexistente"`)
}

func TestValidatorDeepLinksRemovalsAndSafeFixes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	typesXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- item valido -->
    <type name="AKM">
        <nominal>5</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>2</min>
        <quantmin>-1</quantmin>
        <quantmax>-1</quantmax>
        <cost>100</cost>
    </type>
    <!-- duplicata em minusculas -->
    <type name="akm">
        <nominal>1</nominal>
    </type>
    <!-- item craftado com min > nominal: ambos os fixes nao podem dar overlap -->
    <type name="CraftedBoth">
        <nominal>3</nominal>
        <min>6</min>
        <flags crafted="1"/>
    </type>
    <!-- item com campos invalidos elegiveis a correcao segura -->
    <type name="BrokenFields">
        <nominal>-4</nominal>
        <min>-1</min>
        <restock>-5</restock>
        <quantmin>-1</quantmin>
        <quantmax>50</quantmax>
        <cost>180</cost>
    </type>
</types>
`
	spawnableXML := `<spawnabletypes>
    <type name="AKM">
        <attachments chance="1.0">
            <item name="GhostOptic" chance="0.5"/>
        </attachments>
    </type>
    <type name="GhostType"/>
</spawnabletypes>
`
	presetsXML := `<randompresets>
    <cargo chance="0.5" name="FoodPreset">
        <item name="GhostCan" chance="0.5"/>
    </cargo>
</randompresets>
`
	weatherXML := `<weather reset="0" enable="1">
    <rain>
        <limits min="0.8" max="0.2"/>
    </rain>
</weather>
`
	eventSpawnsXML := `<eventposdef>
    <event name="StaticHeli">
        <pos x="99999" z="100" a="0"/>
    </event>
</eventposdef>
`
	eventsXML := `<events>
    <event name="StaticHeli">
        <nominal>2</nominal>
        <position>fixed</position>
        <active>1</active>
    </event>
</events>
`
	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile:       typesXML,
		"cfgspawnabletypes.xml": spawnableXML,
		"cfgrandompresets.xml":  presetsXML,
		"cfgweather.xml":        weatherXML,
		"db/events.xml":         eventsXML,
		"cfgeventspawns.xml":    eventSpawnsXML,
	})
	// Simula storage_1/data/types.bin existente: validador e remocoes nunca devem toca-lo
	typesBinPath := filepath.Join(e.mission, "storage_1", "data", "types.bin")
	require.NoError(t, os.MkdirAll(filepath.Dir(typesBinPath), 0o750))
	require.NoError(t, os.WriteFile(typesBinPath, []byte("BIN_INTACT"), 0o640))

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)

	var dupProb, craftedProb, minNomProb, ghostOpticProb, ghostTypeProb, ghostCanProb, weatherProb, coordProb *Problem
	var brokenFixIDs []string
	var brokenRemoveIDs []string
	for i := range ps {
		p := &ps[i]
		require.NotNil(t, p.Target, "todo achado deve ter Target para deep-link: %+v", p)
		switch {
		case p.Rule == RuleDuplicate:
			dupProb = p
		case p.Rule == RuleCraftedSpawn:
			craftedProb = p
		case p.Rule == RuleMinNominal:
			minNomProb = p
		case p.Rule == RuleTypeInvalid && strings.HasPrefix(p.Message, "BrokenFields:"):
			if p.Fix != nil {
				brokenFixIDs = append(brokenFixIDs, p.Fix.ID)
			}
			if p.Remove != nil {
				brokenRemoveIDs = append(brokenRemoveIDs, p.Remove.ID)
			}
		case p.Rule == RuleUnknownClass && strings.Contains(p.Message, "GhostOptic"):
			ghostOpticProb = p
		case p.Rule == RuleUnknownClass && strings.Contains(p.Message, "GhostType"):
			ghostTypeProb = p
		case p.Rule == RuleUnknownClass && strings.Contains(p.Message, "GhostCan"):
			ghostCanProb = p
		case p.Rule == RuleWeatherInvalid:
			weatherProb = p
		case p.Rule == RuleOutOfWorld:
			coordProb = p
		}
	}

	// 1. Deep-links estruturados por regra
	require.NotNil(t, dupProb)
	assert.Equal(t, "types", dupProb.Target.Screen)
	assert.Equal(t, "akm", dupProb.Target.Params["q"])
	assert.Equal(t, "db/types.xml", dupProb.Target.Params["file"])
	assert.NotEmpty(t, dupProb.Target.Params["line"])
	require.NotNil(t, dupProb.Remove)

	require.NotNil(t, craftedProb)
	require.NotNil(t, minNomProb)
	assert.Equal(t, "types", craftedProb.Target.Screen)
	assert.Equal(t, "CraftedBoth", craftedProb.Target.Params["q"])

	require.NotNil(t, ghostOpticProb)
	assert.Equal(t, "attachments", ghostOpticProb.Target.Screen)
	assert.Equal(t, "AKM", ghostOpticProb.Target.Params["q"])
	assert.Equal(t, "GhostOptic", ghostOpticProb.Target.Params["item"])
	require.NotNil(t, ghostOpticProb.Remove)

	require.NotNil(t, ghostTypeProb)
	assert.Equal(t, "attachments", ghostTypeProb.Target.Screen)
	assert.Equal(t, "GhostType", ghostTypeProb.Target.Params["q"])
	require.NotNil(t, ghostTypeProb.Remove)

	require.NotNil(t, ghostCanProb)
	assert.Equal(t, "presets", ghostCanProb.Target.Screen)
	assert.Equal(t, "FoodPreset", ghostCanProb.Target.Params["q"])
	assert.Equal(t, "GhostCan", ghostCanProb.Target.Params["item"])
	require.NotNil(t, ghostCanProb.Remove)

	require.NotNil(t, weatherProb)
	assert.Equal(t, "weather", weatherProb.Target.Screen)
	assert.Equal(t, "rain", weatherProb.Target.Params["channel"])
	assert.Equal(t, "limits", weatherProb.Target.Params["field"])

	require.NotNil(t, coordProb)
	assert.Equal(t, "map", coordProb.Target.Screen)
	assert.Equal(t, "event", coordProb.Target.Params["layer"])
	assert.Equal(t, "StaticHeli", coordProb.Target.Params["event"])
	require.NotNil(t, coordProb.Remove)

	// Todos os achados do mesmo <type> compartilham o mesmo Remove.ID
	require.GreaterOrEqual(t, len(brokenRemoveIDs), 5)
	for _, rid := range brokenRemoveIDs {
		assert.Equal(t, brokenRemoveIDs[0], rid)
	}
	require.Len(t, brokenFixIDs, 5, "nominal, min, restock, quant_reset e cost possuem correcao segura")

	// 2. Aplicacao combinada de fixes sobrepostos no mesmo no (min_gt_nominal + crafted_with_spawn) + fixes de BrokenFields
	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	batchFixes := append([]string{minNomProb.Fix.ID, craftedProb.Fix.ID}, brokenFixIDs...)
	rev, changed, err := e.s.ApplyFixes(ctx, "chernarus_1", batchFixes, st.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, []string{"db/types.xml"}, changed)
	assert.Equal(t, st.DraftRev+1, rev, "lote atomico incrementa draft_rev uma vez")

	f, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	content := string(f.Content)
	assert.Contains(t, content, "<!-- item valido -->", "comentarios preservados via xmlpatch")
	assert.Contains(t, content, "<type name=\"CraftedBoth\">\n        <nominal>0</nominal>\n        <min>0</min>")
	assert.Contains(t, content, "<type name=\"BrokenFields\">\n        <nominal>0</nominal>\n        <min>0</min>\n        <restock>0</restock>\n        <quantmin>-1</quantmin>\n        <quantmax>-1</quantmax>\n        <cost>100</cost>")

	// 3. Remocao em lote (duplicata exata, classes orfas em spawnabletypes/presets, coordenada fora do mapa e IDs repetidos)
	ps2, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	var removeIDs []string
	for _, p := range ps2 {
		if p.Remove != nil && (p.Rule == RuleDuplicate || p.Rule == RuleUnknownClass || p.Rule == RuleOutOfWorld) {
			removeIDs = append(removeIDs, p.Remove.ID)
		}
	}
	require.Len(t, removeIDs, 5, "duplicata + GhostOptic + GhostType + GhostCan + pos fora do mapa")
	// Repete o primeiro ID para provar deduplicacao segura
	removeIDs = append(removeIDs, removeIDs[0])

	rev2, changed2, err := e.s.ApplyFixes(ctx, "chernarus_1", removeIDs, rev, "dono")
	require.NoError(t, err)
	assert.Equal(t, rev+1, rev2)
	assert.ElementsMatch(t, []string{"cfgeventspawns.xml", "cfgrandompresets.xml", "cfgspawnabletypes.xml", "db/types.xml"}, changed2)

	// A duplicata <type name="akm"> foi removida, mantendo o original <type name="AKM"> intacto
	fTypes, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	assert.Contains(t, string(fTypes.Content), `<type name="AKM">`)
	assert.NotContains(t, string(fTypes.Content), `<type name="akm">`)

	fSpawn, err := e.s.Read(ctx, "chernarus_1", "cfgspawnabletypes.xml")
	require.NoError(t, err)
	assert.NotContains(t, string(fSpawn.Content), "GhostOptic")
	assert.NotContains(t, string(fSpawn.Content), "GhostType")
	assert.Contains(t, string(fSpawn.Content), `<type name="AKM">`)

	fPresets, err := e.s.Read(ctx, "chernarus_1", "cfgrandompresets.xml")
	require.NoError(t, err)
	assert.NotContains(t, string(fPresets.Content), "GhostCan")

	fEvSpawns, err := e.s.Read(ctx, "chernarus_1", "cfgeventspawns.xml")
	require.NoError(t, err)
	assert.NotContains(t, string(fEvSpawns.Content), "99999")

	// Disco em mpmissions/ e storage_1/data/types.bin permanecem 100% intactos antes da publicacao
	assert.Equal(t, typesXML, e.disk(t, "db/"+typesFile))
	assert.Equal(t, spawnableXML, e.disk(t, "cfgspawnabletypes.xml"))
	binAfter, err := os.ReadFile(typesBinPath)
	require.NoError(t, err)
	assert.Equal(t, "BIN_INTACT", string(binAfter), "storage_1/data/types.bin nunca deve ser apagado ou alterado")

	// 4. Semantica estrita de conflito (ExitConflict -> HTTP 409) para IDs obsoletos e draft_rev defasado
	_, _, err = e.s.ApplyFixes(ctx, "chernarus_1", []string{"remove:type:db/types.xml:9999"}, rev2, "dono")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "ID obsoleto deve retornar ExitConflict (409)")
}

func TestLifetimeSuggestedFixAndBatchGroup(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	baseXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- comentario preservado -->
    <type name="BadZero">
        <nominal>5</nominal>
        <lifetime>0</lifetime>
        <min>2</min>
    </type>
    <type name="BadNeg">
        <nominal>3</nominal>
        <lifetime>-120</lifetime>
        <min>1</min>
    </type>
</types>
`
	ceXML := `<types>
    <type name="BadText">
        <nominal>1</nominal>
        <lifetime>invalido</lifetime>
        <min>1</min>
    </type>
</types>
`
	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile: baseXML,
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="mod_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"custom/mod_types.xml": ceXML,
	})

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, ps, 3)

	for _, p := range ps {
		assert.Equal(t, RuleTypeInvalid, p.Rule)
		assert.Equal(t, "error", p.Severity)
		require.NotNil(t, p.Fix, "lifetime invalido deve propor correcao")
		assert.Equal(t, defaultSafeLifetime, p.Fix.SuggestedValue)
		assert.Contains(t, p.Fix.Description, defaultSafeLifetime)
		assert.Equal(t, RuleTypeInvalid+":lifetime", p.Fix.FixGroup)
		assert.NotEmpty(t, p.Fingerprint)
	}

	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	rev, changed, err := e.s.ApplyFixGroup(ctx, "chernarus_1", RuleTypeInvalid+":lifetime", st.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, st.DraftRev+1, rev, "lote atomico incrementa draft_rev uma unica vez")
	assert.ElementsMatch(t, []string{"custom/mod_types.xml", "db/types.xml"}, changed)

	// Disco permanece intacto antes da publicacao
	assert.Equal(t, baseXML, e.disk(t, "db/"+typesFile))
	assert.Equal(t, ceXML, e.disk(t, "custom/mod_types.xml"))

	fBase, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	assert.Contains(t, string(fBase.Content), "<!-- comentario preservado -->")
	assert.Equal(t, 2, strings.Count(string(fBase.Content), "<lifetime>3888000</lifetime>"))

	fCE, err := e.s.Read(ctx, "chernarus_1", "custom/mod_types.xml")
	require.NoError(t, err)
	assert.Contains(t, string(fCE.Content), "<lifetime>3888000</lifetime>")

	ps2, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Empty(t, ps2)

	// Grupo sem correcoes disponiveis devolve conflito (409)
	_, _, err = e.s.ApplyFixGroup(ctx, "chernarus_1", RuleTypeInvalid+":lifetime", rev, "dono")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
}

func TestModItemsRegisteredXMLAutofixAndBatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// XML do mod ja declarado em cfgeconomycore.xml (incluindo tag vazia <types/> para testar
	// insercao em lote sem xmlpatch.ErrOverlap).
	ecoRegistered := `<economycore>
    <ce folder="custom">
        <file name="1559212036_cf_types.xml" type="types"/>
    </ce>
</economycore>
`
	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml":        limitsXML,
		"cfgeconomycore.xml":             ecoRegistered,
		"custom/1559212036_cf_types.xml": "<types/>\n",
	})
	typesBinPath := filepath.Join(e.mission, "storage_1", "data", "types.bin")
	require.NoError(t, os.MkdirAll(filepath.Dir(typesBinPath), 0o750))
	require.NoError(t, os.WriteFile(typesBinPath, []byte("BIN_OK"), 0o640))

	modDir := filepath.Join(t.TempDir(), "depot", "mods", "1559212036", "1")
	writeMission(t, modDir, map[string]string{
		"Extras/CF_types.xml": `<types>
    <type name="AKM"><nominal>1</nominal></type>
    <type name="CF_Radio"><nominal>2</nominal><category name="desconhecida"/></type>
    <type name="CF_Battery"><nominal>5</nominal><lifetime>0</lifetime></type>
</types>
`,
	})
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('1559212036','Community Framework','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('1559212036','1',?,1,'h',1)`, modDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','1559212036','mod',1,1,'1')`)
	require.NoError(t, err)

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	var modProbs []Problem
	for _, p := range ps {
		if p.Rule == RuleModNoEconomy {
			modProbs = append(modProbs, p)
		}
	}
	require.Len(t, modProbs, 2, "um achado por item ausente no XML ja registrado do mod")
	wantGroup := RuleModNoEconomy + ":insert:custom/1559212036_cf_types.xml"
	for _, p := range modProbs {
		assert.Equal(t, "custom/1559212036_cf_types.xml", p.Path)
		assert.Equal(t, "warning", p.Severity)
		require.NotNil(t, p.Target)
		assert.Equal(t, "types", p.Target.Screen)
		assert.Equal(t, "custom/1559212036_cf_types.xml", p.Target.Params["file"])
		assert.Equal(t, p.ItemKey, p.Target.Params["q"])
		require.NotNil(t, p.Fix)
		assert.Equal(t, wantGroup, p.Fix.FixGroup)
		assert.NotContains(t, p.Fix.Description, "cfgeconomycore.xml")
	}

	// Aplicacao em lote no XML vazio <types/> sem xmlpatch.ErrOverlap e sem tocar cfgeconomycore.xml
	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	rev, changed, err := e.s.ApplyFixGroup(ctx, "chernarus_1", wantGroup, st.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, st.DraftRev+1, rev)
	assert.Equal(t, []string{"custom/1559212036_cf_types.xml"}, changed, "cfgeconomycore.xml nao e alterado quando ja declarado")

	f, err := e.s.Read(ctx, "chernarus_1", "custom/1559212036_cf_types.xml")
	require.NoError(t, err)
	got := string(f.Content)
	assert.Contains(t, got, `<type name="CF_Radio">`)
	assert.Contains(t, got, `<type name="CF_Battery">`)
	assert.Contains(t, got, `<nominal>0</nominal>`)
	assert.Contains(t, got, `<lifetime>3888000</lifetime>`)
	assert.Contains(t, got, `<flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="0" deloot="0"/>`)

	// Disco e storage_1/data/types.bin intactos
	assert.Equal(t, "<types/>\n", e.disk(t, "custom/1559212036_cf_types.xml"))
	binAfter, err := os.ReadFile(typesBinPath)
	require.NoError(t, err)
	assert.Equal(t, "BIN_OK", string(binAfter))

	// Revalidacao completamente limpa (valores padrao seguros nao geram erros novos)
	ps2, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Empty(t, ps2)
}

func TestValidatorPendingDeferUndeferAndPublish(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	xmlV1 := `<types>
    <type name="BadLifeA">
        <nominal>2</nominal>
        <lifetime>0</lifetime>
        <min>1</min>
    </type>
    <type name="BadLifeB">
        <nominal>2</nominal>
        <lifetime>-5</lifetime>
        <min>1</min>
    </type>
</types>
`
	e.save(t, "db/types.xml", xmlV1)

	ps1, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, ps1, 2)
	var fpA, fpB string
	for _, p := range ps1 {
		switch p.ItemKey {
		case "BadLifeA:lifetime":
			fpA = p.Fingerprint
		case "BadLifeB:lifetime":
			fpB = p.Fingerprint
		}
	}
	require.NotEmpty(t, fpA)
	require.NotEmpty(t, fpB)
	assert.NotEqual(t, fpA, fpB)

	// Marca BadLifeA como pendente
	defA, err := e.s.DeferProblem(ctx, "chernarus_1", DeferProblemRequest{
		Fingerprint: fpA,
		Reason:      "aguardando balanceamento",
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, fpA, defA.Fingerprint)
	assert.Equal(t, RuleTypeInvalid, defA.Rule)
	assert.Equal(t, "db/types.xml", defA.FilePath)
	assert.Equal(t, "BadLifeA:lifetime", defA.ItemKey)
	assert.Equal(t, "pedro", defA.MarkedBy)

	// Desloca linhas no arquivo e confirma estabilidade do fingerprint (independente de linha)
	xmlShifted := "<!-- linha 1 -->\n<!-- linha 2 -->\n<!-- linha 3 -->\n" + xmlV1
	e.save(t, "db/types.xml", xmlShifted)

	psShifted, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, psShifted, 2)
	var probA, probB *Problem
	for i := range psShifted {
		switch psShifted[i].ItemKey {
		case "BadLifeA:lifetime":
			probA = &psShifted[i]
		case "BadLifeB:lifetime":
			probB = &psShifted[i]
		}
	}
	require.NotNil(t, probA)
	require.NotNil(t, probB)
	assert.Equal(t, fpA, probA.Fingerprint, "fingerprint nao muda quando numero de linha muda")
	assert.True(t, probA.Deferred, "marcacao pendente continua associada apos deslocamento de linha")
	assert.Equal(t, "aguardando balanceamento", probA.DeferReason)
	assert.False(t, probB.Deferred)

	// Publicacao continua bloqueada enquanto existir erro nao pendente (BadLifeB)
	resBlocked, err := e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.ErrorIs(t, err, ErrInvalid)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Equal(t, 1, resBlocked.DeferredErrors)

	// ApplyFixGroup corrige apenas BadLifeB (pula BadLifeA que esta pendente)
	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	_, _, err = e.s.ApplyFixGroup(ctx, "chernarus_1", RuleTypeInvalid+":lifetime", st.DraftRev, "pedro")
	require.NoError(t, err)

	// Agora so resta BadLifeA (pendente): Publish deve suceder e retornar DeferredErrors = 1
	resOK, err := e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.NoError(t, err)
	assert.NotEmpty(t, resOK.BatchID)
	assert.Equal(t, 1, resOK.DeferredErrors)
	assert.Contains(t, e.disk(t, "db/"+typesFile), "<lifetime>3888000</lifetime>")
	assert.Contains(t, e.disk(t, "db/"+typesFile), "<lifetime>0</lifetime>")

	// Desmarcar pendente volta a bloquear publicacao
	removed, err := e.s.UndeferProblem(ctx, "chernarus_1", fpA)
	require.NoError(t, err)
	assert.True(t, removed)

	e.save(t, "db/types.xml", e.disk(t, "db/"+typesFile)+"<!-- novo toque -->\n")
	_, err = e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.ErrorIs(t, err, ErrInvalid)

	// Erro de sintaxe XML nunca pode ser marcado como pendente (cli.ExitUsage)
	e.save(t, "db/types.xml", "<types>\n<type name=\"Quebrado\">\n</types>\n")
	psSyntax, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, psSyntax, 1)
	assert.Equal(t, RuleSyntax, psSyntax[0].Rule)

	_, err = e.s.DeferProblem(ctx, "chernarus_1", DeferProblemRequest{
		Fingerprint: psSyntax[0].Fingerprint,
		Rule:        RuleSyntax,
	}, "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Mesmo se o cliente tentar disfarcar a regra no payload, o backend bloqueia com ExitUsage
	_, err = e.s.DeferProblem(ctx, "chernarus_1", DeferProblemRequest{
		Fingerprint: psSyntax[0].Fingerprint,
		Rule:        RuleTypeInvalid,
	}, "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Defesa em profundidade: mesmo inserindo manualmente no banco, syntax continua bloqueando Publish
	require.NoError(t, e.st.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: psSyntax[0].Fingerprint,
		Rule:        RuleSyntax,
		FilePath:    "db/types.xml",
		MarkedBy:    "tamper",
		MarkedAt:    1,
	}))
	resSyn, err := e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.ErrorIs(t, err, ErrInvalid)
	assert.Zero(t, resSyn.DeferredErrors)
}

func TestModSingleConsolidatedFileCleanNamingAndImport(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"cfglimitsdefinition.xml": limitsXML})

	// Mod 1 com 2 arquivos *types*.xml diferentes + item duplicado com base (AKM) + duplicado entre XMLs do mod
	mod1Dir := filepath.Join(t.TempDir(), "depot", "mods", "2443122116", "1")
	writeMission(t, mod1Dir, map[string]string{
		"Extras/rifles_types.xml": `<types>
    <type name="AKM"><nominal>1</nominal></type>
    <type name="SNAFU_M4"><nominal>2</nominal><lifetime>3600</lifetime></type>
    <type name="SNAFU_Shared"><nominal>1</nominal><lifetime>3600</lifetime></type>
</types>
`,
		"Extras/ammo_types.xml": `<types>
    <type name="SNAFU_Shared"><nominal>3</nominal><lifetime>3600</lifetime></type>
    <type name="SNAFU_Ammo556"><nominal>4</nominal><lifetime>3600</lifetime></type>
</types>
`,
	})
	// Mod 2 cujo nome sanitizado colide com Mod 1 -> deve resolver deterministicamente com sufixo _2
	mod2Dir := filepath.Join(t.TempDir(), "depot", "mods", "9999999999", "1")
	writeMission(t, mod2Dir, map[string]string{
		"types.xml": `<types>
    <type name="AltWeapon"><nominal>1</nominal><lifetime>3600</lifetime></type>
</types>
`,
	})

	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('2443122116','SNAFU Weapons','steam'),('9999999999','SNAFU Weapons!','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('2443122116','1',?,1,'h1',1),('9999999999','1',?,1,'h2',1)`, mod1Dir, mod2Dir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','2443122116','mod',1,1,'1'),('chernarus_1','9999999999','mod',2,1,'1')`)
	require.NoError(t, err)

	// 1. EconomyCore lista candidatos com nome limpo (sem Workshop ID e sem _types) e colisao _2
	view, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, view.ModCandidates, 2)
	assert.Equal(t, "snafu_weapons.xml", view.ModCandidates[0].SuggestedFile)
	assert.Equal(t, 2, len(view.ModCandidates[0].SourceFiles))
	assert.Equal(t, 3, view.ModCandidates[0].MissingItems)
	assert.Equal(t, "snafu_weapons_2.xml", view.ModCandidates[1].SuggestedFile)

	// 2. Validador agrupa por mod (1 achado consolidado por mod) e aplica em lote sem duplicar AKM nem overlap
	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, 2, rules(ps)[RuleModNoEconomy], "1 achado consolidado por mod, nao por XML")

	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	rev, changed, err := e.s.ApplyFixGroup(ctx, "chernarus_1", RuleModNoEconomy+":import", st.DraftRev, "dono")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/snafu_weapons.xml", "custom/snafu_weapons_2.xml"}, changed)

	f1, err := e.s.Read(ctx, "chernarus_1", "custom/snafu_weapons.xml")
	require.NoError(t, err)
	assert.Contains(t, string(f1.Content), `name="SNAFU_M4"`)
	assert.Contains(t, string(f1.Content), `name="SNAFU_Ammo556"`)
	assert.Equal(t, 1, strings.Count(string(f1.Content), `name="SNAFU_Shared"`), "deduplicado entre XMLs do mod")
	assert.NotContains(t, string(f1.Content), `name="AKM"`, "nao duplica item ja presente na economia")

	eco, err := e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(eco.Content), `name="snafu_weapons.xml"`))
	assert.Equal(t, 1, strings.Count(string(eco.Content), `name="snafu_weapons_2.xml"`))

	// 3. Rejeita nomes invalidos (400) e arquivos protegidos (409) em ImportModTypes
	_, err = e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "2443122116", TargetFolder: "custom", TargetFile: "../escape.xml", DraftRev: rev,
	}, "dono")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	_, err = e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "2443122116", TargetFolder: "custom", TargetFile: "CON.xml", DraftRev: rev,
	}, "dono")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	_, err = e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "2443122116", TargetFolder: "db", TargetFile: "types.xml", DraftRev: rev,
	}, "dono")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// 4. Nome editado pelo operador consolida e mescla em arquivo customizado no rascunho
	_, err = e.s.Discard(ctx, "chernarus_1")
	require.NoError(t, err)
	resImp, err := e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "2443122116", TargetFolder: "custom", TargetFile: "armas_snafu.xml", DraftRev: 0,
	}, "dono")
	require.NoError(t, err)
	assert.Equal(t, "custom/armas_snafu.xml", resImp.TargetPath)
	assert.Equal(t, 3, resImp.AddedCount)
	assert.Equal(t, 1, resImp.SkippedCount, "AKM ja existente foi preservado sem duplicar")
	assert.False(t, resImp.Merged)
}

func TestDeferGroupBatchDeferUndeferAndSyntaxRejection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	typesXML := `<types>
    <type name="BadLife1">
        <nominal>2</nominal>
        <lifetime>0</lifetime>
        <min>1</min>
    </type>
    <type name="BadLife2">
        <nominal>2</nominal>
        <lifetime>-5</lifetime>
        <min>1</min>
    </type>
</types>
`
	weatherXML := `<weather>
    <rain>
        <limits min="0" max="2.5"/>
    </rain>
    <storm density="1.5" threshold="0.5" timeout="10"/>
</weather>
`
	spawnableXML := `<spawnabletypes>
    <type name="GhostClassA"/>
</spawnabletypes>
`
	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile:       typesXML,
		"cfgweather.xml":        weatherXML,
		"cfgspawnabletypes.xml": spawnableXML,
	})

	ps, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, ps, 5)

	groups := map[string][]Problem{}
	for _, p := range ps {
		assert.NotEmpty(t, p.DeferGroup, "regra %s deve expor defer_group", p.Rule)
		groups[p.DeferGroup] = append(groups[p.DeferGroup], p)
	}
	require.Len(t, groups[RuleTypeInvalid+":lifetime"], 2)
	require.Len(t, groups[RuleWeatherInvalid], 2)
	require.Len(t, groups["remove:"+RuleUnknownClass], 1)

	// 1. Defer em lote por defer_group (type_invalid:lifetime) + estabilidade com deslocamento de linha
	resGroup, err := e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{
		DeferGroup: RuleTypeInvalid + ":lifetime",
		Reason:     "revisao de lifetimes",
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, 2, resGroup.Count)
	require.Len(t, resGroup.Deferred, 2)
	assert.Equal(t, RuleTypeInvalid+":lifetime", resGroup.DeferGroup)

	// Desloca linhas no rascunho: defer_group e fingerprints permanecem identicos
	e.save(t, "db/types.xml", "<!-- linha extra 1 -->\n<!-- linha extra 2 -->\n"+typesXML)
	psAfter, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	deferredLife := 0
	for _, p := range psAfter {
		if p.DeferGroup == RuleTypeInvalid+":lifetime" {
			assert.True(t, p.Deferred)
			assert.Equal(t, "revisao de lifetimes", p.DeferReason)
			deferredLife++
		}
	}
	assert.Equal(t, 2, deferredLife)

	// 2. Defer em lote por lista explicita de itens (1 por fingerprint, 1 por rule+file_path+item_key)
	weatherProbs := groups[RuleWeatherInvalid]
	resItems, err := e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{
		Items: []DeferProblemItem{
			{Fingerprint: weatherProbs[0].Fingerprint, Reason: "clima chuva"},
			{Rule: weatherProbs[1].Rule, FilePath: weatherProbs[1].Path, ItemKey: weatherProbs[1].ItemKey},
		},
		Reason: "motivo padrao lote",
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, 2, resItems.Count)
	assert.Equal(t, "clima chuva", resItems.Deferred[0].Reason)
	assert.Equal(t, "motivo padrao lote", resItems.Deferred[1].Reason)

	// Todos os 4 erros bloqueantes estao pendentes: Publish deve suceder com DeferredErrors=4
	pubRes, err := e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.NoError(t, err)
	assert.Equal(t, 4, pubRes.DeferredErrors)

	// 3. Desmarcacao em lote por defer_group (weather_invalid) e por fingerprints (lifetime)
	undefGrp, err := e.s.UndeferProblems(ctx, "chernarus_1", UndeferProblemsRequest{
		DeferGroup: RuleWeatherInvalid,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, undefGrp.RemovedCount)
	assert.ElementsMatch(t, []string{weatherProbs[0].Fingerprint, weatherProbs[1].Fingerprint}, undefGrp.RemovedFingerprints)

	lifeFPs := []string{resGroup.Deferred[0].Fingerprint, resGroup.Deferred[1].Fingerprint}
	undefFPs, err := e.s.UndeferProblems(ctx, "chernarus_1", UndeferProblemsRequest{
		Fingerprints: []string{lifeFPs[0], lifeFPs[1], lifeFPs[0]}, // testa deduplicacao
	})
	require.NoError(t, err)
	assert.Equal(t, 2, undefFPs.RemovedCount)

	// 4. Rejeicao atomica (400 / ExitUsage) quando lote contem erro de sintaxe XML
	e.save(t, "cfgweather.xml", "<weather><rain></weather>\n")
	psSyn, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	var synProb, validLifeProb *Problem
	for i := range psSyn {
		switch {
		case psSyn[i].Rule == RuleSyntax:
			synProb = &psSyn[i]
		case psSyn[i].Rule == RuleTypeInvalid && validLifeProb == nil:
			validLifeProb = &psSyn[i]
		}
	}
	require.NotNil(t, synProb)
	require.NotNil(t, validLifeProb)
	assert.Empty(t, synProb.DeferGroup, "erro de sintaxe nunca expoe defer_group")

	// 4a. defer_group="syntax" -> ExitUsage
	_, err = e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{DeferGroup: RuleSyntax}, "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// 4b. fingerprints misturando valido + syntax -> ExitUsage sem persistir o valido
	_, err = e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{
		Fingerprints: []string{validLifeProb.Fingerprint, synProb.Fingerprint},
	}, "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// 4c. items tentando disfarcar rule do erro de sintaxe -> ExitUsage sem persistir nada
	_, err = e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{
		Items: []DeferProblemItem{
			{Fingerprint: validLifeProb.Fingerprint, Rule: RuleTypeInvalid},
			{Fingerprint: synProb.Fingerprint, Rule: RuleTypeInvalid},
		},
	}, "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	listAfterFail, err := e.s.ListDeferredProblems(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Empty(t, listAfterFail, "rejeicao de lote com syntax nao pode persistir nenhum item")
}

func TestEconomyCoreModCandidatesDraftSyncAndPendingSync(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Missao com Mod B ja registrado parcialmente em custom/mod_b.xml e Mod A ainda nao registrado.
	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml": limitsXML,
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="mod_b.xml" type="types"/>
    </ce>
</economycore>
`,
		"custom/mod_b.xml": `<types>
    <type name="ModB_Existing"><nominal>1</nominal><lifetime>3600</lifetime></type>
</types>
`,
	})

	modADir := filepath.Join(t.TempDir(), "depot", "mods", "1111111111", "1")
	writeMission(t, modADir, map[string]string{
		"Extras/a_types.xml": `<types>
    <type name="ModA_One"><nominal>2</nominal><lifetime>3600</lifetime></type>
    <type name="ModA_Two"><nominal>2</nominal><lifetime>3600</lifetime></type>
</types>
`,
	})
	modBDir := filepath.Join(t.TempDir(), "depot", "mods", "2222222222", "1")
	writeMission(t, modBDir, map[string]string{
		"Extras/b_types.xml": `<types>
    <type name="ModB_Existing"><nominal>1</nominal><lifetime>3600</lifetime></type>
    <type name="ModB_Miss1"><nominal>2</nominal><lifetime>3600</lifetime></type>
    <type name="ModB_Miss2"><nominal>2</nominal><lifetime>3600</lifetime></type>
</types>
`,
	})

	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('1111111111','Mod Alpha','steam'),('2222222222','Mod Beta','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('1111111111','1',?,1,'ha',1),('2222222222','1',?,1,'hb',1)`, modADir, modBDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','1111111111','mod',1,1,'1'),('chernarus_1','2222222222','mod',2,1,'1')`)
	require.NoError(t, err)

	// 1. Compara fingerprints de EconomyCore.ModCandidates com Validate (100% sincronizados)
	view1, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, view1.ModCandidates, 2)
	candA, candB := view1.ModCandidates[0], view1.ModCandidates[1]
	assert.Equal(t, "1111111111", candA.ModID)
	assert.Equal(t, 2, candA.MissingItems)
	assert.False(t, candA.Deferred)
	require.Len(t, candA.PendingProblems, 1)
	require.Len(t, candA.Fingerprints, 1)
	assert.Equal(t, RuleModNoEconomy+":import", candA.DeferGroup)

	assert.Equal(t, "2222222222", candB.ModID)
	assert.Equal(t, 2, candB.MissingItems)
	assert.Equal(t, "custom/mod_b.xml", candB.RegisteredPath)
	assert.False(t, candB.Deferred)
	require.Len(t, candB.PendingProblems, 2)
	require.Len(t, candB.Fingerprints, 2)
	assert.Equal(t, RuleModNoEconomy+":insert:custom/mod_b.xml", candB.DeferGroup)

	valProbs, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	valModFPs := map[string]Problem{}
	for _, p := range valProbs {
		if p.Rule == RuleModNoEconomy {
			valModFPs[p.Fingerprint] = p
		}
	}
	require.Len(t, valModFPs, 3, "1 consolidado para Mod A + 2 por item para Mod B")
	for _, fp := range append(append([]string{}, candA.Fingerprints...), candB.Fingerprints...) {
		_, ok := valModFPs[fp]
		assert.True(t, ok, "fingerprint %s de EconomyCore deve existir exatamente igual em Validate", fp)
	}

	// 2. Marca Mod B em lote via defer_group -> EconomyCore e Validate refletem deferred=true
	defB, err := e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{
		DeferGroup: candB.DeferGroup,
		Reason:     "itens de evento sazonal",
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, 2, defB.Count)

	view2, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, view2.ModCandidates[0].Deferred)
	assert.True(t, view2.ModCandidates[1].Deferred)
	assert.Equal(t, 2, view2.ModCandidates[1].DeferredCount)
	assert.Equal(t, "pedro", view2.ModCandidates[1].DeferredBy)
	assert.Equal(t, "itens de evento sazonal", view2.ModCandidates[1].DeferReason)

	valProbs2, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	for _, p := range valProbs2 {
		if p.Path == "custom/mod_b.xml" && p.Rule == RuleModNoEconomy {
			assert.True(t, p.Deferred)
			assert.Equal(t, "pedro", p.DeferredBy)
		}
	}

	// Desmarca apenas 1 fingerprint de Mod B -> deferred parcial (Deferred=false, DeferredCount=1)
	removedOne, err := e.s.UndeferProblem(ctx, "chernarus_1", candB.Fingerprints[0])
	require.NoError(t, err)
	assert.True(t, removedOne)
	viewPartial, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, viewPartial.ModCandidates[1].Deferred)
	assert.Equal(t, 1, viewPartial.ModCandidates[1].DeferredCount)

	// 3. Mescla Mod A e Mod B no rascunho -> missing_items vira 0 e pending_problems esvazia
	resA, err := e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "1111111111", TargetFolder: "custom", TargetFile: "mod_alpha.xml", DraftRev: 0,
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, 2, resA.AddedCount)

	resB, err := e.s.ImportModTypes(ctx, "chernarus_1", ImportModTypesRequest{
		ModID: "2222222222", TargetFolder: "custom", TargetFile: "mod_b.xml", DraftRev: resA.DraftRev,
	}, "pedro")
	require.NoError(t, err)
	assert.Equal(t, 2, resB.AddedCount)
	assert.True(t, resB.Merged)

	viewMerged, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, viewMerged.ModCandidates, 2)
	assert.Equal(t, 0, viewMerged.ModCandidates[0].MissingItems)
	assert.Equal(t, "custom/mod_alpha.xml", viewMerged.ModCandidates[0].RegisteredPath)
	assert.Empty(t, viewMerged.ModCandidates[0].PendingProblems)
	assert.False(t, viewMerged.ModCandidates[0].Deferred)

	assert.Equal(t, 0, viewMerged.ModCandidates[1].MissingItems)
	assert.Empty(t, viewMerged.ModCandidates[1].PendingProblems)
	assert.False(t, viewMerged.ModCandidates[1].Deferred)

	// 4. Descartar o rascunho faz missing_items voltar a > 0 e preserva sincronia com pendencias
	_, err = e.s.Discard(ctx, "chernarus_1")
	require.NoError(t, err)
	viewDiscarded, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, viewDiscarded.ModCandidates, 2)
	assert.Equal(t, 2, viewDiscarded.ModCandidates[0].MissingItems)
	assert.Equal(t, 2, viewDiscarded.ModCandidates[1].MissingItems)
	assert.Equal(t, 1, viewDiscarded.ModCandidates[1].DeferredCount, "pendencia restante de Mod B continua sincronizada apos descartar rascunho")

	// 5. Publicar com alteracao de rascunho e erro de validacao pendente continua sincronizado
	e.save(t, "db/types.xml", `<types>
    <type name="AKM"><nominal>2</nominal><lifetime>0</lifetime><min>1</min></type>
</types>
`)
	psPub, err := e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	var lifeFP string
	for _, p := range psPub {
		if p.Rule == RuleTypeInvalid {
			lifeFP = p.Fingerprint
		}
	}
	require.NotEmpty(t, lifeFP)
	_, err = e.s.DeferProblems(ctx, "chernarus_1", DeferProblemsRequest{Fingerprints: []string{lifeFP}}, "pedro")
	require.NoError(t, err)
	pubOK, err := e.s.Publish(ctx, "chernarus_1", "pedro", false)
	require.NoError(t, err)
	assert.Equal(t, 1, pubOK.DeferredErrors)
}
