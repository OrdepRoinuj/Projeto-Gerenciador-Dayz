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
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/1559212036_cf_types.xml"}, changed)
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
