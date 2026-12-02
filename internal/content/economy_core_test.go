package content

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

const splitterBaseTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- armas para extrair -->
    <type name="AKM">
        <nominal>10</nominal>
        <lifetime>14400</lifetime>
        <min>5</min>
    </type>
    <type name="M4A1">
        <nominal>4</nominal>
        <lifetime>14400</lifetime>
        <min>2</min>
    </type>
    <type name="VSS">
        <nominal>3</nominal>
        <lifetime>14400</lifetime>
        <min>1</min>
    </type>
    <type name="SVD">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <min>1</min>
    </type>
    <type name="FAL">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <min>1</min>
    </type>
    <!-- comida mantida -->
    <type name="Apple">
        <nominal>30</nominal>
        <lifetime>3600</lifetime>
        <min>10</min>
    </type>
</types>
`

const splitterEcoCore = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<economycore>
    <!-- classes raiz do motor -->
    <classes>
        <rootclass name="DefaultWeapon"/>
        <rootclass name="HouseNoDestruct" reportMemoryLOD="no"/>
    </classes>
    <defaults>
        <default name="dyn_radius" value="30"/>
    </defaults>
</economycore>
`

// TestT48TypeSplitterMoveAndPublish e o criterio de aceitacao T-48 (CR-002 / §13.8):
// extrai 5 itens de db/types.xml para custom/weapons_types.xml (modo move) no rascunho, registra
// automaticamente em cfgeconomycore.xml mantendo o disco 100% intacto ate Publish, e ao publicar
// cria custom/ atomicamente e ResolveCE passa a resolver os 5 itens em custom/weapons_types.xml.
func TestT48TypeSplitterMoveAndPublish(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile:    splitterBaseTypes,
		"cfgeconomycore.xml": splitterEcoCore,
	})

	// 1. Leitura inicial de EconomyCore
	view, err := e.s.EconomyCore(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.True(t, view.Exists)
	require.Len(t, view.RootClasses, 2)
	assert.Equal(t, "DefaultWeapon", view.RootClasses[0].Name)
	assert.Equal(t, "no", view.RootClasses[1].ReportMemoryLOD)

	// 2. Extrair 5 itens com Type Splitter (mode: "move") para custom/weapons_types.xml
	weapons := []string{"AKM", "M4A1", "VSS", "SVD", "FAL"}
	res, err := e.s.SplitTypes(ctx, "chernarus_1", SplitTypesRequest{
		SourceFile:   "db/types.xml",
		Classnames:   weapons,
		TargetFolder: "custom",
		TargetFile:   "weapons_types.xml",
		Mode:         "move",
		DraftRev:     view.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.DraftRev)
	assert.Equal(t, "custom/weapons_types.xml", res.TargetPath)
	assert.Equal(t, "move", res.Mode)
	assert.Equal(t, 5, res.Count)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/weapons_types.xml", "db/types.xml"}, res.Files)

	// 3. Disco 100% intocado antes da publicacao
	assert.Equal(t, splitterBaseTypes, e.disk(t, "db/"+typesFile))
	assert.Equal(t, splitterEcoCore, e.disk(t, "cfgeconomycore.xml"))
	_, statErr := os.Stat(filepath.Join(e.mission, "custom", "weapons_types.xml"))
	assert.True(t, errors.Is(statErr, os.ErrNotExist), "custom/weapons_types.xml nao pode existir no disco antes de publicar")

	// 4. Rascunho: db/types.xml sem os 5 itens e comentarios preservados byte a byte
	fBase, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	wantBase := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- armas para extrair -->
    <!-- comida mantida -->
    <type name="Apple">
        <nominal>30</nominal>
        <lifetime>3600</lifetime>
        <min>10</min>
    </type>
</types>
`
	assert.Equal(t, wantBase, string(fBase.Content))

	// 5. Rascunho: custom/weapons_types.xml criado com os 5 itens
	fTarget, err := e.s.Read(ctx, "chernarus_1", "custom/weapons_types.xml")
	require.NoError(t, err)
	for _, w := range weapons {
		assert.Contains(t, string(fTarget.Content), `name="`+w+`"`)
	}
	assert.NotContains(t, string(fTarget.Content), `name="Apple"`)

	// 6. Rascunho: cfgeconomycore.xml atualizado preservando comentarios e blocos anteriores
	fEco, err := e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	require.NoError(t, err)
	assert.Contains(t, string(fEco.Content), "<!-- classes raiz do motor -->")
	assert.Contains(t, string(fEco.Content), `<ce folder="custom">`)
	assert.Contains(t, string(fEco.Content), `<file name="weapons_types.xml" type="types"/>`)

	// 7. Publicacao cria subpasta custom/ e grava atomicamente no disco; ResolveCE aponta origem efetiva para custom/weapons_types.xml
	pub, err := e.s.Publish(ctx, "chernarus_1", "admin", false)
	require.NoError(t, err)
	assert.NotEmpty(t, pub.BatchID)
	assert.Equal(t, wantBase, e.disk(t, "db/"+typesFile))
	assert.Contains(t, e.disk(t, "custom/weapons_types.xml"), `name="AKM"`)
	assert.Contains(t, e.disk(t, "cfgeconomycore.xml"), `weapons_types.xml`)

	chain, err := e.s.ResolveCE(ctx, "chernarus_1")
	require.NoError(t, err)
	for _, w := range weapons {
		rt, ok := chain.LookupType(w)
		require.True(t, ok, "item %s deve resolver na cadeia CE", w)
		assert.Equal(t, "custom/weapons_types.xml", rt.File)
		assert.Equal(t, "ce", rt.Source)
	}
	apple, ok := chain.LookupType("Apple")
	require.True(t, ok)
	assert.Equal(t, "db/types.xml", apple.File)
}

func TestEconomyCoreCopyAppendDuplicatePathTraversalAtomicityAndRootClasses(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile:    splitterBaseTypes,
		"cfgeconomycore.xml": splitterEcoCore,
	})

	// 1. Bloqueio de path traversal e extensoes invalidas
	for _, tc := range []SplitTypesRequest{
		{SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "../fora", TargetFile: "x.xml", Mode: "copy"},
		{SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "../evil.xml", Mode: "copy"},
		{SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "evil.txt", Mode: "copy"},
		{SourceFile: "../fora.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "x.xml", Mode: "copy"},
		{SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "db", TargetFile: "types.xml", Mode: "copy"},
	} {
		_, err := e.s.SplitTypes(ctx, "chernarus_1", tc, "admin")
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// 2. Atomicidade em falha no meio do lote -> rascunho permanece vazio
	e.s.faultPatchFile = func(rel string) error {
		if rel == "cfgeconomycore.xml" {
			return errors.New("falha simulada no lote")
		}
		return nil
	}
	_, err := e.s.SplitTypes(ctx, "chernarus_1", SplitTypesRequest{
		SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "copy_types.xml", Mode: "copy", DraftRev: 0,
	}, "admin")
	require.Error(t, err)
	e.s.faultPatchFile = nil
	st, _ := e.s.Status(ctx, "chernarus_1")
	assert.Zero(t, st.DraftRev)
	assert.Empty(t, st.Files)

	// 3. Modo copy mantem item na origem e cria destino; segundo split anexa no mesmo arquivo destino
	r1, err := e.s.SplitTypes(ctx, "chernarus_1", SplitTypesRequest{
		SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "copy_types.xml", Mode: "copy", DraftRev: 0,
	}, "admin")
	require.NoError(t, err)
	fSrc, _ := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	assert.Contains(t, string(fSrc.Content), `name="AKM"`, "modo copy preserva a origem")

	// Duplicata no destino existente -> rejeitada (409 ExitConflict)
	_, err = e.s.SplitTypes(ctx, "chernarus_1", SplitTypesRequest{
		SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "copy_types.xml", Mode: "copy", DraftRev: r1.DraftRev,
	}, "admin")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// Append de item novo no destino existente via xmlpatch (sem duplicar registro em cfgeconomycore.xml)
	r2, err := e.s.SplitTypes(ctx, "chernarus_1", SplitTypesRequest{
		SourceFile: "db/types.xml", Classnames: []string{"M4A1"}, TargetFolder: "custom", TargetFile: "copy_types.xml", Mode: "copy", DraftRev: r1.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, []string{"custom/copy_types.xml"}, r2.Files, "cfgeconomycore.xml ja tinha o registro")
	fDst, _ := e.s.Read(ctx, "chernarus_1", "custom/copy_types.xml")
	assert.Contains(t, string(fDst.Content), `name="AKM"`)
	assert.Contains(t, string(fDst.Content), `name="M4A1"`)

	// 4. SaveRootClass (add, update, delete) preservando comentarios em cfgeconomycore.xml
	rcAdd, err := e.s.SaveRootClass(ctx, "chernarus_1", RootClassRequest{
		Action: "add", Name: "CarScript", ReportMemoryLOD: "no", Act: "car", DraftRev: r2.DraftRev,
	}, "admin")
	require.NoError(t, err)
	fEco, _ := e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	assert.Contains(t, string(fEco.Content), "<!-- classes raiz do motor -->")
	assert.Contains(t, string(fEco.Content), `<rootclass name="CarScript" reportMemoryLOD="no" act="car"/>`)

	rcUpd, err := e.s.SaveRootClass(ctx, "chernarus_1", RootClassRequest{
		Action: "update", Name: "CarScript", Act: "car", DraftRev: rcAdd.DraftRev,
	}, "admin")
	require.NoError(t, err)
	fEco, _ = e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	assert.Contains(t, string(fEco.Content), `<rootclass name="CarScript" act="car"/>`)

	rcDel, err := e.s.SaveRootClass(ctx, "chernarus_1", RootClassRequest{
		Action: "delete", Name: "CarScript", DraftRev: rcUpd.DraftRev,
	}, "admin")
	require.NoError(t, err)
	fEco, _ = e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	assert.NotContains(t, string(fEco.Content), "CarScript")

	// 5. SaveEconomyCoreCE (add + remove)
	ceAdd, err := e.s.SaveEconomyCoreCE(ctx, "chernarus_1", EconomyCoreCERequest{
		Action: "add", Folder: "custom", Name: "extra_events.xml", Type: "events", DraftRev: rcDel.DraftRev,
	}, "admin")
	require.NoError(t, err)
	ceRem, err := e.s.SaveEconomyCoreCE(ctx, "chernarus_1", EconomyCoreCERequest{
		Action: "remove", Folder: "custom", Name: "extra_events.xml", Type: "events", DraftRev: ceAdd.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, []string{"cfgeconomycore.xml"}, ceRem.Files)
	fEco, _ = e.s.Read(ctx, "chernarus_1", "cfgeconomycore.xml")
	assert.NotContains(t, string(fEco.Content), "extra_events.xml")
}
