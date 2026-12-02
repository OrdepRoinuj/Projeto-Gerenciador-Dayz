package content

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

const defLimitsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <!-- categorias -->
    <categories>
        <category name="weapons"/>
        <category name="food"/>
    </categories>
    <tags>
        <tag name="floor"/>
    </tags>
    <!-- usos militares -->
    <usageflags>
        <usage name="Military"/>
        <usage name="Town"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
        <value name="Tier2"/>
    </valueflags>
</lists>
`

const defUserXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<user_lists>
    <!-- grupos de uso -->
    <usageflags>
        <user name="MilOps">
            <usage name="Military"/>
            <usage name="Town"/>
        </user>
    </usageflags>
    <valueflags>
        <user name="LowTiers">
            <value name="Tier1"/>
        </user>
    </valueflags>
</user_lists>
`

const defBaseTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <!-- rifle principal -->
    <type name="AKM">
        <nominal>10</nominal>
        <min>5</min>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier2"/>
    </type>
</types>
`

const defCETypesXML = `<types>
    <!-- item de mod -->
    <type name="ModRifle">
        <nominal>4</nominal>
        <usage name="Military"/>
        <usage user="MilOps"/>
    </type>
</types>
`

const defProtoXML = `<prototype>
    <groups>
        <group name="Land_Mil_Barracks1" lootmax="4">
            <usage name="Military"/>
            <container name="lootFloor" lootmax="4">
                <category name="weapons"/>
                <point pos="1 0 1"/>
            </container>
        </group>
    </groups>
</prototype>
`

// TestT47DefinitionsFindUsagesRenameAndDelete e o criterio de aceitacao T-47 (CR-002 / §13.8):
//   - FindDefinitionUsages encontra todas as referencias em db/types.xml, <ce folder>,
//     cfglimitsdefinitionuser.xml e mapgroupproto.xml;
//   - RenameDefinition (update_usages: true) propaga no rascunho via xmlpatch preservando o XML
//     byte a byte fora do trecho alterado e sem tocar o disco;
//   - DeleteDefinition bloqueia quando ha referencias sem confirmacao e remove no rascunho com
//     remove_usages: true preservando o XML ao redor.
func TestT47DefinitionsFindUsagesRenameAndDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml":     defLimitsXML,
		"cfglimitsdefinitionuser.xml": defUserXML,
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="mod_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"db/" + typesFile:      defBaseTypesXML,
		"custom/mod_types.xml": defCETypesXML,
		"mapgroupproto.xml":    defProtoXML,
	})

	// 1. Leitura inicial
	view, err := e.s.Definitions(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.True(t, view.HasLimitsFile)
	assert.True(t, view.HasUserFile)
	assert.Equal(t, []string{"weapons", "food"}, view.Categories)
	assert.Equal(t, []string{"Military", "Town"}, view.Usages)
	assert.Equal(t, []string{"Tier1", "Tier2"}, view.Values)
	assert.Equal(t, []string{"floor"}, view.Tags)
	require.Len(t, view.UserUsages, 1)
	assert.Equal(t, "MilOps", view.UserUsages[0].Name)
	assert.Equal(t, []string{"Military", "Town"}, view.UserUsages[0].Members)

	// 2. Find Usages de "Military"
	usages, err := e.s.FindDefinitionUsages(ctx, "chernarus_1", DefKindUsage, "Military")
	require.NoError(t, err)
	assert.Equal(t, 4, usages.Total, "db/types.xml + custom/mod_types.xml + cfglimitsdefinitionuser.xml + mapgroupproto.xml")
	assert.Equal(t, 1, usages.ByFile["db/types.xml"])
	assert.Equal(t, 1, usages.ByFile["custom/mod_types.xml"])
	assert.Equal(t, 1, usages.ByFile["cfglimitsdefinitionuser.xml"])
	assert.Equal(t, 1, usages.ByFile["mapgroupproto.xml"])

	// 3. Rename com update_usages: true -> propaga via xmlpatch preservando XML byte a byte, disco intacto
	ren, err := e.s.RenameDefinition(ctx, "chernarus_1", RenameDefinitionRequest{
		Kind:         DefKindUsage,
		OldName:      "Military",
		NewName:      "MilSpecial",
		UpdateUsages: true,
		DraftRev:     view.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(1), ren.DraftRev)
	assert.Equal(t, 3, ren.UpdatedUsages, "db/types.xml + custom/mod_types.xml + cfglimitsdefinitionuser.xml")
	assert.ElementsMatch(t, []string{
		"cfglimitsdefinition.xml",
		"cfglimitsdefinitionuser.xml",
		"custom/mod_types.xml",
		"db/types.xml",
	}, ren.Files)

	// Disco 100% intocado
	assert.Equal(t, defLimitsXML, e.disk(t, "cfglimitsdefinition.xml"))
	assert.Equal(t, defUserXML, e.disk(t, "cfglimitsdefinitionuser.xml"))
	assert.Equal(t, defBaseTypesXML, e.disk(t, "db/"+typesFile))
	assert.Equal(t, defCETypesXML, e.disk(t, "custom/mod_types.xml"))

	// Rascunho preservou comentarios, recuos, quebras de linha e ordem byte a byte
	fLim, err := e.s.Read(ctx, "chernarus_1", "cfglimitsdefinition.xml")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(defLimitsXML, `"Military"`, `"MilSpecial"`, 1), string(fLim.Content))

	fBase, err := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(defBaseTypesXML, `"Military"`, `"MilSpecial"`, 1), string(fBase.Content))

	fCE, err := e.s.Read(ctx, "chernarus_1", "custom/mod_types.xml")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(defCETypesXML, `"Military"`, `"MilSpecial"`, 1), string(fCE.Content))

	fUser, err := e.s.Read(ctx, "chernarus_1", "cfglimitsdefinitionuser.xml")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(defUserXML, `"Military"`, `"MilSpecial"`, 1), string(fUser.Content))

	// 4. Delete sem confirmacao -> bloqueado com ErrDefinitionInUse (412)
	_, err = e.s.DeleteDefinition(ctx, "chernarus_1", DeleteDefinitionRequest{
		Kind:     DefKindUsage,
		Name:     "MilSpecial",
		DraftRev: ren.DraftRev,
	}, "admin")
	require.ErrorIs(t, err, ErrDefinitionInUse)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))

	// 5. Delete com remove_usages: true -> remove definicao e referencias orfas preservando XML ao redor
	del, err := e.s.DeleteDefinition(ctx, "chernarus_1", DeleteDefinitionRequest{
		Kind:         DefKindUsage,
		Name:         "MilSpecial",
		RemoveUsages: true,
		DraftRev:     ren.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(2), del.DraftRev)
	assert.Equal(t, 3, del.RemovedUsages)

	fLim2, _ := e.s.Read(ctx, "chernarus_1", "cfglimitsdefinition.xml")
	assert.Equal(t, strings.Replace(defLimitsXML, "        <usage name=\"Military\"/>\n", "", 1), string(fLim2.Content))
	fBase2, _ := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	assert.Equal(t, strings.Replace(defBaseTypesXML, "        <usage name=\"Military\"/>\n", "", 1), string(fBase2.Content))
	fUser2, _ := e.s.Read(ctx, "chernarus_1", "cfglimitsdefinitionuser.xml")
	assert.Equal(t, strings.Replace(defUserXML, "            <usage name=\"Military\"/>\n", "", 1), string(fUser2.Content))
	// Disco continua 100% intocado
	assert.Equal(t, defLimitsXML, e.disk(t, "cfglimitsdefinition.xml"))
}

func TestDefinitionsAtomicityOnMidBatchFailure(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml": defLimitsXML,
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="mod_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"db/" + typesFile:      defBaseTypesXML,
		"custom/mod_types.xml": defCETypesXML,
	})

	// Simula falha ao gerar patch do segundo arquivo do lote
	e.s.faultPatchFile = func(rel string) error {
		if rel == "custom/mod_types.xml" {
			return errors.New("falha simulada no patch")
		}
		return nil
	}
	defer func() { e.s.faultPatchFile = nil }()

	_, err := e.s.RenameDefinition(ctx, "chernarus_1", RenameDefinitionRequest{
		Kind:         DefKindUsage,
		OldName:      "Military",
		NewName:      "MilBroken",
		UpdateUsages: true,
		DraftRev:     0,
	}, "admin")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "falha simulada")

	// Nenhum arquivo pode ter sido gravado parcialmente no rascunho
	st, err := e.s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Zero(t, st.DraftRev)
	assert.Empty(t, st.Files)
}

func TestDefinitionsAddValidationAndUserGroups(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml": defLimitsXML,
		"db/" + typesFile:         defBaseTypesXML,
	})

	// cfglimitsdefinitionuser.xml ausente e tratado graciosamente
	view, err := e.s.Definitions(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, view.HasUserFile)
	assert.Empty(t, view.UserUsages)

	// Rejeita nome vazio, caracteres invalidos e duplicata
	_, err = e.s.AddDefinition(ctx, "chernarus_1", AddDefinitionRequest{Kind: DefKindUsage, Name: "   ", DraftRev: 0}, "admin")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	_, err = e.s.AddDefinition(ctx, "chernarus_1", AddDefinitionRequest{Kind: DefKindUsage, Name: "Bad<Name>", DraftRev: 0}, "admin")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	_, err = e.s.AddDefinition(ctx, "chernarus_1", AddDefinitionRequest{Kind: DefKindUsage, Name: "military", DraftRev: 0}, "admin")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Adiciona novo usage
	res, err := e.s.AddDefinition(ctx, "chernarus_1", AddDefinitionRequest{Kind: DefKindUsage, Name: "Bunker", DraftRev: 0}, "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.DraftRev)
	assert.Equal(t, []string{"cfglimitsdefinition.xml"}, res.Files)

	// Cria grupo user mesmo sem cfglimitsdefinitionuser.xml previo
	res2, err := e.s.AddDefinition(ctx, "chernarus_1", AddDefinitionRequest{
		Kind:     DefKindUserUsage,
		Name:     "BunkerMil",
		Members:  []string{"Bunker", "Military"},
		DraftRev: res.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, []string{"cfglimitsdefinitionuser.xml"}, res2.Files)

	// Referencia o grupo em db/types.xml no rascunho e testa Find Usages + Rename de grupo user
	e.save(t, "db/types.xml", strings.Replace(defBaseTypesXML, `<usage name="Military"/>`, `<usage user="BunkerMil"/>`, 1))
	st, _ := e.s.Status(ctx, "chernarus_1")

	usages, err := e.s.FindDefinitionUsages(ctx, "chernarus_1", DefKindUserUsage, "BunkerMil")
	require.NoError(t, err)
	assert.Equal(t, 1, usages.Total)
	assert.Equal(t, "AKM", usages.Usages[0].Context)

	ren, err := e.s.RenameDefinition(ctx, "chernarus_1", RenameDefinitionRequest{
		Kind:         DefKindUserUsage,
		OldName:      "BunkerMil",
		NewName:      "BunkerElite",
		UpdateUsages: true,
		DraftRev:     st.DraftRev,
	}, "admin")
	require.NoError(t, err)
	assert.Equal(t, 1, ren.UpdatedUsages)
	fTypes, _ := e.s.Read(ctx, "chernarus_1", "db/types.xml")
	assert.Contains(t, string(fTypes.Content), `<usage user="BunkerElite"/>`)
}
