package content

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lootXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- armas -->
    <type name="AKM">
        <nominal>10</nominal>
        <lifetime>14400</lifetime>
        <restock>1800</restock>
        <min>5</min>
        <flags count_in_cargo="0" count_in_map="1"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier3"/>
    </type>
    <type name="Apple">
        <nominal>30</nominal>
        <min>10</min>
        <usage user="TownVillage"/>
    </type>
</types>
`

func TestTypesListAndPatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"db/Types.xml": lootXML})

	v, err := e.s.Types(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, v.Types, 2)
	akm := v.Types[0]
	assert.Equal(t, "db/types.xml", akm.File)
	assert.Equal(t, 10, *akm.Numbers["nominal"])
	assert.Equal(t, "1", akm.Flags["count_in_map"])
	assert.Equal(t, "weapons", akm.Category)
	assert.Equal(t, []string{"Military"}, akm.Usage)
	assert.Equal(t, []string{"user:TownVillage"}, v.Types[1].Usage)

	n20, cost := 20, 100
	empty := ""
	usage := []string{"Military", "Police"}
	rev, files, err := e.s.PatchTypes(ctx, "chernarus_1", []TypeChange{
		{File: "db/types.xml", Name: "akm", Numbers: map[string]*int{"nominal": &n20, "cost": &cost, "restock": nil},
			Flags: map[string]string{"count_in_cargo": "1"}, Usage: &usage},
		{File: "db/types.xml", Name: "Apple", Category: &empty},
	}, v.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, []string{"db/types.xml"}, files)
	assert.Equal(t, int64(1), rev)

	f, _ := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	got := string(f.Content)
	want := strings.NewReplacer(
		"<nominal>10</nominal>", "<nominal>20</nominal>",
		"        <restock>1800</restock>\n", "",
		`count_in_cargo="0"`, `count_in_cargo="1"`,
		"        <usage name=\"Military\"/>\n        <value name=\"Tier3\"/>\n", "        <value name=\"Tier3\"/>\n        <cost>100</cost>\n        <usage name=\"Military\"/>\n        <usage name=\"Police\"/>\n",
	).Replace(lootXML)
	assert.Equal(t, want, got, "edicoes minimas; comentario e o resto do arquivo intactos")
	assert.Equal(t, lootXML, e.disk(t, "db/Types.xml"), "o disco nao muda")

	_, _, err = e.s.PatchTypes(ctx, "chernarus_1", []TypeChange{{File: "db/types.xml", Name: "Apple", Delete: true}}, 0, "dono")
	require.ErrorIs(t, err, ErrStaleDraft, "draft_rev desatualizado")
	rev, _, err = e.s.PatchTypes(ctx, "chernarus_1", []TypeChange{{File: "db/types.xml", Name: "Apple", Delete: true}}, rev, "dono")
	require.NoError(t, err)
	v, _ = e.s.Types(ctx, "chernarus_1")
	require.Len(t, v.Types, 1)
	assert.True(t, v.Files[0].InDraft)

	_, _, err = e.s.PatchTypes(ctx, "chernarus_1", []TypeChange{{File: "db/types.xml", Name: "Fantasma", Delete: true}}, rev, "dono")
	require.ErrorIs(t, err, ErrTypeNotFound)
	bad := map[string]*int{"name": &n20}
	_, _, err = e.s.PatchTypes(ctx, "chernarus_1", []TypeChange{{File: "db/types.xml", Name: "AKM", Numbers: bad}}, rev, "dono")
	require.Error(t, err, "campo nao editavel")
}
