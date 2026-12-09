package content

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseModTypesStreamFidelity(t *testing.T) {
	xmlData := "\xEF\xBB\xBF" + `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- comentario ignorado -->
    <type name="Mod_Rifle">
        <nominal>12</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>4</min>
        <quantmin>-1</quantmin>
        <quantmax>-1</quantmax>
        <cost>100</cost>
        <flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <usage user="CustomMil"/>
        <value name="Tier3"/>
        <tag name="floor"/>
    </type>
    <type name="Mod_Empty"/>
    <type name="Mod_Zero">
        <nominal>0</nominal>
        <min>0</min>
        <category name="tools"/>
    </type>
</types>
`
	types, isTypes, err := parseModTypesStream(strings.NewReader(strings.TrimPrefix(xmlData, "\xEF\xBB\xBF")))
	require.NoError(t, err)
	require.True(t, isTypes)
	require.Len(t, types, 3)

	assert.Equal(t, "Mod_Rifle", types[0].Name)
	assert.Equal(t, "weapons", types[0].Category)
	require.NotNil(t, types[0].Nominal)
	require.NotNil(t, types[0].Min)
	assert.Equal(t, 12, *types[0].Nominal)
	assert.Equal(t, 4, *types[0].Min)
	assert.Equal(t, []string{"Military", "CustomMil (grupo)"}, types[0].Usage)
	assert.Equal(t, []string{"Tier3"}, types[0].Value)
	assert.Equal(t, []string{"floor"}, types[0].Tag)

	assert.Equal(t, "Mod_Empty", types[1].Name)
	assert.Empty(t, types[1].Category)
	assert.Nil(t, types[1].Nominal)
	assert.Nil(t, types[1].Min)

	assert.Equal(t, "Mod_Zero", types[2].Name)
	assert.Equal(t, "tools", types[2].Category)
	require.NotNil(t, types[2].Nominal)
	require.NotNil(t, types[2].Min)
	assert.Equal(t, 0, *types[2].Nominal)
	assert.Equal(t, 0, *types[2].Min)

	// XML que nao tem raiz <types> deve retornar isTypes=false sem erro.
	nonTypes, ok, err := parseModTypesStream(strings.NewReader(`<spawnabletypes><type name="X"/></spawnabletypes>`))
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, nonTypes)

	// XML malformado deve retornar erro.
	_, _, err = parseModTypesStream(strings.NewReader(`<types><type name="Broken"><nominal>5</types>`))
	require.Error(t, err)
}

func TestModTypesCacheSHA256HitInvalidationAndEviction(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"cfglimitsdefinition.xml": limitsXML})

	modDir := filepath.Join(t.TempDir(), "depot", "mods", "2001", "1")
	xmlPath := filepath.Join(modDir, "Extras", "mod_types.xml")
	writeMission(t, modDir, map[string]string{
		"Extras/mod_types.xml": "\xEF\xBB\xBF<types>\n" +
			"    <type name=\"Mod_ItemA\"><nominal>7</nominal><min>3</min><category name=\"weapons\"/></type>\n" +
			"</types>\n",
		"Extras/other_types_not_root.xml": "<other><type name=\"Ignored\"/></other>\n",
	})
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('2001','Mod Cache','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('2001','1',?,1,'h',1)`, modDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','2001','mod',1,1,'1')`)
	require.NoError(t, err)

	var parseCalls atomic.Int32
	e.s.onModXMLParse = func(rel string) {
		if strings.HasSuffix(rel, "mod_types.xml") {
			parseCalls.Add(1)
		}
	}

	// 1a chamada: cache miss -> faz streaming parse.
	items, err := e.s.Catalog(ctx, "chernarus_1", "Mod_ItemA")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "weapons", items[0].Category)
	require.NotNil(t, items[0].Nominal)
	require.NotNil(t, items[0].Min)
	assert.Equal(t, 7, *items[0].Nominal)
	assert.Equal(t, 3, *items[0].Min)
	assert.EqualValues(t, 1, parseCalls.Load())

	// 2a chamada (Catalog + Validate) sem mudanca no arquivo: cache hit -> nao refaz parse.
	_, err = e.s.Catalog(ctx, "chernarus_1", "")
	require.NoError(t, err)
	_, err = e.s.Validate(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, parseCalls.Load(), "arquivo inalterado deve reaproveitar cache SHA-256")

	// Altera o conteudo do XML -> novo SHA-256 invalida automaticamente e refaz parse.
	updatedXML := `<types>
    <type name="Mod_ItemA"><nominal>15</nominal><min>5</min><category name="tools"/></type>
    <type name="Mod_ItemB"><nominal>2</nominal><min>1</min><category name="food"/></type>
</types>
`
	require.NoError(t, os.WriteFile(xmlPath, []byte(updatedXML), 0o640))

	items, err = e.s.Catalog(ctx, "chernarus_1", "Mod_Item")
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.EqualValues(t, 2, parseCalls.Load(), "novo SHA-256 deve invalidar cache e refazer parse")

	byName := map[string]Item{}
	for _, it := range items {
		byName[it.Name] = it
	}
	assert.Equal(t, "tools", byName["Mod_ItemA"].Category)
	require.NotNil(t, byName["Mod_ItemA"].Nominal)
	require.NotNil(t, byName["Mod_ItemA"].Min)
	assert.Equal(t, 15, *byName["Mod_ItemA"].Nominal)
	assert.Equal(t, 5, *byName["Mod_ItemA"].Min)
	assert.Equal(t, "food", byName["Mod_ItemB"].Category)

	// Confere teto de entradas (evicao FIFO) no cache.
	c := modTypesCache{maxSize: 2}
	c.set("sha1", modTypesCacheEntry{isTypes: true})
	c.set("sha2", modTypesCacheEntry{isTypes: true})
	c.set("sha3", modTypesCacheEntry{isTypes: true})
	_, ok1 := c.get("sha1")
	_, ok2 := c.get("sha2")
	_, ok3 := c.get("sha3")
	assert.False(t, ok1, "entrada mais antiga deve ser evictada ao atingir o teto")
	assert.True(t, ok2)
	assert.True(t, ok3)
}

func TestCatalogSingleflightDeduplicatesConcurrentCalls(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"cfglimitsdefinition.xml": limitsXML})

	modDir := filepath.Join(t.TempDir(), "depot", "mods", "3001", "1")
	writeMission(t, modDir, map[string]string{
		"Extras/sf_types.xml": `<types>
    <type name="SF_Alpha"><nominal>5</nominal><min>2</min><category name="weapons"/></type>
    <type name="SF_Beta"><nominal>9</nominal><min>3</min><category name="clothes"/></type>
</types>
`,
	})
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('3001','SF Mod','steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('3001','1',?,1,'h',1)`, modDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','3001','mod',1,1,'1')`)
	require.NoError(t, err)

	var buildCalls atomic.Int32
	var parseCalls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})

	e.s.onCatalogBuild = func(string) {
		if buildCalls.Add(1) == 1 {
			started <- struct{}{}
			<-release
		}
	}
	e.s.onModXMLParse = func(string) {
		parseCalls.Add(1)
	}

	const workers = 12
	queries := []string{"", "SF_Alpha", "SF_Beta", "AKM"}
	errs := make([]error, workers)
	counts := make([]int, workers)
	var wg sync.WaitGroup

	// Dispara primeiro o lider para garantir sobreposicao real das demais goroutines.
	wg.Add(1)
	go func() {
		defer wg.Done()
		items, cerr := e.s.Catalog(ctx, "chernarus_1", queries[0])
		errs[0] = cerr
		counts[0] = len(items)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando lider do singleflight iniciar")
	}

	for i := 1; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			q := queries[idx%len(queries)]
			items, cerr := e.s.Catalog(ctx, "chernarus_1", q)
			errs[idx] = cerr
			counts[idx] = len(items)
		}(i)
	}
	// Aguarda um instante para as goroutines entrarem no singleflight antes de liberar o lider.
	time.Sleep(40 * time.Millisecond)
	close(release)
	wg.Wait()

	for i := range workers {
		require.NoError(t, errs[i], "worker %d", i)
		q := queries[i%len(queries)]
		if q == "" {
			assert.GreaterOrEqual(t, counts[i], 3, "worker %d sem filtro deve ver missao + mod", i)
		} else {
			assert.Equal(t, 1, counts[i], "worker %d com filtro %q deve receber 1 item", i, q)
		}
	}
	assert.EqualValues(t, 1, buildCalls.Load(), "singleflight deve compartilhar 1 construcao entre chamadas concorrentes")
	assert.EqualValues(t, 1, parseCalls.Load(), "arquivo XML do mod deve ser parseado apenas 1 vez")
}
