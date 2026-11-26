package content

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const globalsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<variables>
    <var name="AnimalMaxCount" type="0" value="200"/>
    <var name="ZombieMaxCount" type="0" value="1000"/>
</variables>
`

const spawnableXML = `<spawnabletypes>
	<type name="PlateCarrierVest">
		<attachments chance="0.2">
			<item name="Holster" chance="1.00" />
		</attachments>
		<attachments chance="0.2">
			<item name="Pouches" chance="1.00" />
		</attachments>
	</type>
</spawnabletypes>
`

func TestXMLTreeAndOps(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{"db/globals.xml": globalsXML, "cfgspawnabletypes.xml": spawnableXML})

	v, err := e.s.XMLTree(ctx, "chernarus_1", "db/globals.xml")
	require.NoError(t, err)
	require.NotNil(t, v.Root)
	assert.Equal(t, "variables", v.Root.Name)
	require.Len(t, v.Root.Children, 2)
	assert.Equal(t, [2]string{"value", "1000"}, v.Root.Children[1].Attrs[2])

	rev, err := e.s.ApplyXMLOps(ctx, "chernarus_1", "db/globals.xml", []XMLOp{
		{Op: "set_attr", Path: []Step{{Name: "var", Attr: "name", Value: "ZombieMaxCount"}}, Attr: "value", Value: "1500"},
	}, v.DraftRev, "dono")
	require.NoError(t, err)
	f, _ := e.s.Read(ctx, "chernarus_1", "db/globals.xml")
	assert.Equal(t, strings.Replace(globalsXML, `value="1000"`, `value="1500"`, 1), string(f.Content))

	// irmaos sem chave: escolhe pela posicao (segundo <attachments>)
	one := 1
	rev, err = e.s.ApplyXMLOps(ctx, "chernarus_1", "cfgspawnabletypes.xml", []XMLOp{
		{Op: "set_attr", Path: []Step{{Name: "type", Attr: "name", Value: "PlateCarrierVest"}, {Name: "attachments", Index: &one}}, Attr: "chance", Value: "0.5"},
		{Op: "append", Path: []Step{{Name: "type", Attr: "name", Value: "PlateCarrierVest"}, {Name: "attachments", Index: &one}}, XML: `<item name="Pouches_Black" chance="0.50" />`},
	}, rev, "dono")
	require.NoError(t, err)
	f, _ = e.s.Read(ctx, "chernarus_1", "cfgspawnabletypes.xml")
	want := strings.Replace(spawnableXML, "\t\t<attachments chance=\"0.2\">\n\t\t\t<item name=\"Pouches\" chance=\"1.00\" />\n",
		"\t\t<attachments chance=\"0.5\">\n\t\t\t<item name=\"Pouches\" chance=\"1.00\" />\n\t\t\t<item name=\"Pouches_Black\" chance=\"0.50\" />\n", 1)
	assert.Equal(t, want, string(f.Content), "so o segundo bloco mudou, com o recuo de tab do arquivo")

	_, err = e.s.ApplyXMLOps(ctx, "chernarus_1", "db/globals.xml", []XMLOp{{Op: "set_attr", Path: []Step{{Name: "var", Attr: "name", Value: "Nada"}}, Attr: "value", Value: "1"}}, rev, "dono")
	require.ErrorIs(t, err, ErrTypeNotFound)
	_, err = e.s.ApplyXMLOps(ctx, "chernarus_1", "db/globals.xml", []XMLOp{{Op: "append", XML: "<var name=quebrado"}}, rev, "dono")
	require.Error(t, err, "fragmento invalido")
	_, err = e.s.ApplyXMLOps(ctx, "chernarus_1", "db/globals.xml", []XMLOp{{Op: "remove"}}, rev, "dono")
	require.Error(t, err, "raiz")
	missing, err := e.s.XMLTree(ctx, "chernarus_1", "cfgweather.xml")
	require.NoError(t, err)
	assert.False(t, missing.Exists)
}
