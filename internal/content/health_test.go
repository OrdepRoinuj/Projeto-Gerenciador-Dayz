package content

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const healthProtoXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<prototype>
    <groups>
        <group name="Land_Mil_Barracks1" lootmax="4">
            <usage name="Military"/>
            <container name="lootFloor" lootmax="3">
                <category name="weapons"/>
                <tag name="floor"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
                <point pos="4 0 4"/>
            </container>
            <container name="lootShelf" lootmax="2">
                <category name="weapons"/>
                <tag name="shelves"/>
                <point pos="1 1 1"/>
                <point pos="2 1 2"/>
            </container>
        </group>
        <group name="Land_House_1W01" lootmax="5">
            <usage name="Town"/>
            <usage name="Village"/>
            <container name="lootFloor" lootmax="5">
                <category name="food"/>
                <category name="clothes"/>
                <tag name="floor"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
                <point pos="4 0 4"/>
                <point pos="5 0 5"/>
            </container>
        </group>
        <group name="Land_Unused_Building" lootmax="10">
            <usage name="Industrial"/>
            <container name="lootFloor" lootmax="10">
                <category name="tools"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
            </container>
        </group>
    </groups>
</prototype>
`

// TestT46EconomyHealthStreamingLargeMapGroupPos e o criterio de aceitacao T-46 (CR-002 / §13.8):
// roda EconomyHealth com mapgrouppos.xml > 10 MB em streaming (xml.Decoder), identificando loot
// morto e sobrecarregado mantendo o uso de heap muito abaixo da meta de 40 MB.
func TestT46EconomyHealthStreamingLargeMapGroupPos(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"db/" + typesFile: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <type name="AKM">
        <nominal>10</nominal>
        <lifetime>14400</lifetime>
        <restock>1800</restock>
        <min>5</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <tag name="floor"/>
    </type>
    <type name="OverloadedRifle">
        <nominal>50</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>20</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <tag name="floor"/>
    </type>
    <type name="DeadItem">
        <nominal>8</nominal>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <min>4</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="tools"/>
        <usage name="Industrial"/>
    </type>
    <type name="TShirt_Red">
        <nominal>60</nominal>
        <lifetime>7200</lifetime>
        <restock>0</restock>
        <min>30</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="clothes"/>
        <usage name="Town"/>
    </type>
</types>
`,
		"mapgroupproto.xml": healthProtoXML,
		"db/events.xml":     "<events/>\n",
	})

	// Gera mapgrouppos.xml real > 10 MB no disco:
	// - 5 instancias de Land_Mil_Barracks1 (capacidade floor = min(4,3) = 3 * 5 = 15 pontos -> AKM ok, OverloadedRifle 50 > 15 sobrecarregado)
	// - 0 instancias de Land_Unused_Building -> DeadItem tem 0 pontos elegiveis -> loot morto
	// - 135.000 instancias de Land_House_1W01 (~11.5 MB)
	posPath := filepath.Join(e.mission, "mapgrouppos.xml")
	f, err := os.Create(posPath)
	require.NoError(t, err)
	bw := bufio.NewWriterSize(f, 64*1024)
	_, err = bw.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<map>\n")
	require.NoError(t, err)
	for i := 0; i < 5; i++ {
		_, err = fmt.Fprintf(bw, "    <group name=\"Land_Mil_Barracks1\" pos=\"%d.00 10.00 2000.00\" rpy=\"0 0 0\" a=\"0\"/>\n", 1000+i)
		require.NoError(t, err)
	}
	const houseCount = 135000
	for i := 0; i < houseCount; i++ {
		_, err = fmt.Fprintf(bw, "    <group name=\"Land_House_1W01\" pos=\"%d.50 12.34 %d.25\" rpy=\"0.00 0.00 90.00\" a=\"90.00\"/>\n", i%15000, i%15000)
		require.NoError(t, err)
	}
	_, err = bw.WriteString("</map>\n")
	require.NoError(t, err)
	require.NoError(t, bw.Flush())
	require.NoError(t, f.Close())

	fi, err := os.Stat(posPath)
	require.NoError(t, err)
	require.Greater(t, fi.Size(), int64(10<<20), "T-46 exige mapgrouppos.xml > 10 MB (gerado: %d bytes)", fi.Size())

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
	require.NoError(t, err)

	runtime.GC()
	runtime.ReadMemStats(&after)
	var liveDelta int64
	if after.HeapAlloc > before.HeapAlloc {
		liveDelta = int64(after.HeapAlloc - before.HeapAlloc)
	}
	assert.Less(t, liveDelta, int64(40<<20), "pico de heap retido deve ficar abaixo de 40 MB (T-46)")

	assert.True(t, rep.HasMapData)
	assert.Equal(t, houseCount+5, rep.Summary.MapGroupInsts)
	assert.Equal(t, 2, rep.Summary.UniquePosGroups)
	assert.Equal(t, 1, rep.Summary.DeadLoot)
	assert.Equal(t, 1, rep.Summary.OverloadedLoot)

	byName := map[string]EconomyHealthItem{}
	for _, it := range rep.Items {
		byName[it.Name] = it
	}
	assert.Equal(t, HealthStatusDead, byName["DeadItem"].Status)
	assert.Equal(t, 0, byName["DeadItem"].EligiblePoints)
	assert.Equal(t, RarityNoSpawn, byName["DeadItem"].Rarity)

	assert.Equal(t, HealthStatusOverloaded, byName["OverloadedRifle"].Status)
	assert.Equal(t, 15, byName["OverloadedRifle"].EligiblePoints)
	assert.Equal(t, 35, byName["OverloadedRifle"].Deficit)
	assert.InDelta(t, 3.33, byName["OverloadedRifle"].LoadRatio, 0.01)

	assert.Equal(t, HealthStatusOK, byName["AKM"].Status)
	assert.Equal(t, 15, byName["AKM"].EligiblePoints)

	assert.Equal(t, HealthStatusOK, byName["TShirt_Red"].Status)
	assert.Equal(t, houseCount*5, byName["TShirt_Red"].EligiblePoints)
	assert.Equal(t, RarityAbundant, byName["TShirt_Red"].Rarity)
}

func TestEconomyHealthCrossReferencesUserGroupsAndRarity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfgeconomycore.xml": `<economycore>
    <ce folder="custom">
        <file name="override_types.xml" type="types"/>
    </ce>
</economycore>
`,
		"cfglimitsdefinition.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories>
        <category name="food"/>
        <category name="weapons"/>
        <category name="clothes"/>
    </categories>
    <tags>
        <tag name="floor"/>
        <tag name="shelves"/>
    </tags>
    <usageflags>
        <usage name="Military"/>
        <usage name="Town"/>
        <usage name="Village"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
        <value name="Tier2"/>
    </valueflags>
</lists>
`,
		"cfglimitsdefinitionuser.xml": `<user_lists>
    <usageflags>
        <user name="TownVillage">
            <usage name="Town"/>
            <usage name="Village"/>
        </user>
    </usageflags>
</user_lists>
`,
		"db/" + typesFile: `<types>
    <type name="M4A1">
        <nominal>2</nominal>
        <lifetime>28800</lifetime>
        <restock>3600</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="1"/>
        <category name="weapons"/>
        <usage name="Military"/>
    </type>
    <type name="Apple">
        <nominal>20</nominal>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <min>10</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="food"/>
        <usage user="TownVillage"/>
    </type>
    <type name="AK_WoodBttstck">
        <nominal>0</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>0</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
    </type>
    <type name="AmmoBox_762x39_20Rnd">
        <nominal>0</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>0</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
    </type>
    <type name="ImprovisedShelter">
        <nominal>0</nominal>
        <lifetime>604800</lifetime>
        <restock>0</restock>
        <min>0</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="1" deloot="0"/>
    </type>
    <type name="DisabledItem">
        <nominal>0</nominal>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <min>0</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
    </type>
</types>
`,
		"custom/override_types.xml": `<types>
    <type name="Apple">
        <nominal>25</nominal>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <min>10</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="food"/>
        <usage user="TownVillage"/>
    </type>
</types>
`,
		"mapgroupproto.xml": healthProtoXML,
		"mapgrouppos.xml": `<map>
    <group name="Land_House_1W01" pos="100 0 100" rpy="0 0 0" a="0"/>
    <group name="Land_House_1W01" pos="200 0 200" rpy="0 0 0" a="0"/>
    <group name="Land_House_1W01" pos="300 0 300" rpy="0 0 0" a="0"/>
    <group name="Land_House_1W01" pos="400 0 400" rpy="0 0 0" a="0"/>
    <group name="Land_House_1W01" pos="500 0 500" rpy="0 0 0" a="0"/>
    <group name="Land_House_1W01" pos="600 0 600" rpy="0 0 0" a="0"/>
</map>
`,
		"db/events.xml": `<events>
    <event name="StaticHeliCrash">
        <nominal>3</nominal>
        <active>1</active>
        <children>
            <child type="Wreck_UH1Y" lootmax="20" lootmin="10" max="3" min="1"/>
        </children>
    </event>
</events>
`,
		"cfgspawnabletypes.xml": `<spawnabletypes>
    <type name="AKM">
        <attachments chance="1.0">
            <item name="AK_WoodBttstck" chance="1.0"/>
        </attachments>
    </type>
</spawnabletypes>
`,
		"cfgrandompresets.xml": `<randompresets>
    <cargo name="ammo_ak" chance="0.5">
        <item name="AmmoBox_762x39_20Rnd" chance="0.5"/>
    </cargo>
</randompresets>
`,
	})
	require.NoError(t, os.WriteFile(filepath.Join(e.mission, areaFlagsFile), buildSyntheticAreaFlags(t, 8, 8, 1000, 1000, 8, 4, nil), 0o640))

	rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Empty(t, rep.Warnings)
	assert.True(t, rep.HasMapData)
	assert.Equal(t, 6, rep.Summary.TotalTypes)

	byName := map[string]EconomyHealthItem{}
	for _, it := range rep.Items {
		byName[it.Name] = it
	}

	// Apple sobrescrito por custom/override_types.xml e expandindo user="TownVillage" (6 casas * 5 pontos = 30)
	apple := byName["Apple"]
	assert.Equal(t, "custom/override_types.xml", apple.SourceFile)
	assert.Equal(t, 25, apple.Nominal)
	assert.Equal(t, 30, apple.EligiblePoints)
	assert.Equal(t, HealthStatusOK, apple.Status)
	assert.Contains(t, apple.Sources, SourceMapSpawn)

	// M4A1 (deloot="1") coberto por StaticHeliCrash ativo, raridade alta
	m4 := byName["M4A1"]
	assert.Equal(t, HealthStatusDynamicEvent, m4.Status)
	assert.Contains(t, m4.Sources, SourceDynamicEvent)
	assert.Equal(t, RarityVeryRare, m4.Rarity)
	assert.Greater(t, m4.RarityScore, apple.RarityScore)

	// Anexos e presets (mesmo com nominal=0)
	assert.Equal(t, HealthStatusAttachmentPreset, byName["AK_WoodBttstck"].Status)
	assert.Contains(t, byName["AK_WoodBttstck"].Sources, SourceAttachmentPreset)
	assert.Equal(t, HealthStatusAttachmentPreset, byName["AmmoBox_762x39_20Rnd"].Status)
	assert.Contains(t, byName["AmmoBox_762x39_20Rnd"].Sources, SourceAttachmentPreset)

	// Craftado e inativo
	assert.Equal(t, HealthStatusCrafted, byName["ImprovisedShelter"].Status)
	assert.Equal(t, HealthStatusInactive, byName["DisabledItem"].Status)

	// Se StaticHeliCrash for desativado no rascunho, M4A1 (deloot="1", nominal=2) vira loot morto
	e.save(t, "db/events.xml", "<events>\n    <event name=\"StaticHeliCrash\"><nominal>3</nominal><active>0</active></event>\n</events>\n")
	rep2, err := e.s.EconomyHealth(ctx, "chernarus_1")
	require.NoError(t, err)
	for _, it := range rep2.Items {
		if it.Name == "M4A1" {
			assert.Equal(t, HealthStatusDead, it.Status)
		}
	}
}

func TestEconomyHealthMissingOptionalFilesGraceful(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Apenas db/types.xml e cfgeconomycore.xml existem; todos os opcionais ausentes
	rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.False(t, rep.HasMapData)
	assert.Len(t, rep.Warnings, 6, "avisos para areaflags, mapgrouppos, mapgroupproto, events, spawnabletypes e randompresets ausentes")
	assert.Equal(t, 1, rep.Summary.TotalTypes)
	assert.Equal(t, 0, rep.Summary.DeadLoot, "sem dados de mapa nao acusa falsos positivos de loot morto")
	require.Len(t, rep.Items, 1)
	assert.Equal(t, "AKM", rep.Items[0].Name)
	assert.Equal(t, "db/types.xml", rep.Items[0].SourceFile)
}

func writeCellBits(layer []byte, bits uint32, idx int64, val uint32) {
	switch bits {
	case 32:
		binary.LittleEndian.PutUint32(layer[idx*4:idx*4+4], val)
	case 16:
		binary.LittleEndian.PutUint16(layer[idx*2:idx*2+2], uint16(val))
	case 8:
		layer[idx] = byte(val)
	default:
		bitPos := idx * int64(bits)
		byteOff := bitPos >> 3
		shift := uint(bitPos & 7)
		mask := byte((1 << bits) - 1)
		layer[byteOff] = (layer[byteOff] &^ (mask << shift)) | ((byte(val) & mask) << shift)
	}
}

func buildSyntheticAreaFlags(t *testing.T, layerW, layerH, worldW, worldH, usageBits, valueBits uint32, cells map[[2]uint32][2]uint32) []byte {
	t.Helper()
	cellsTotal := int64(layerW) * int64(layerH)
	usageBytes := (cellsTotal * int64(usageBits)) / 8
	valueBytes := (cellsTotal * int64(valueBits)) / 8
	out := make([]byte, areaFlagsHeaderBytes+usageBytes+valueBytes)

	binary.LittleEndian.PutUint32(out[0:4], layerW)
	binary.LittleEndian.PutUint32(out[4:8], layerH)
	binary.LittleEndian.PutUint32(out[8:12], worldW)
	binary.LittleEndian.PutUint32(out[12:16], worldH)
	binary.LittleEndian.PutUint32(out[16:20], usageBits)
	usageData := out[20 : 20+usageBytes]

	valHdrOff := 20 + usageBytes
	binary.LittleEndian.PutUint32(out[valHdrOff:valHdrOff+4], valueBits)
	valueData := out[valHdrOff+4:]

	for coord, masks := range cells {
		col, row := int64(coord[0]), int64(coord[1])
		idx := row*int64(layerW) + col
		writeCellBits(usageData, usageBits, idx, masks[0])
		writeCellBits(valueData, valueBits, idx, masks[1])
	}
	return out
}

func TestAreaFlagsReaderUnitAndValidation(t *testing.T) {
	lim := orderedLimitDefs{
		usages: []string{"military", "industrial", "contaminatedarea"},
		values: []string{"tier1", "tier2", "tier3", "tier4"},
	}

	// Grade 4x4, mundo 400x400, usage=8 bits, value=4 bits (LSB-first: 2 pixels por byte)
	// Celula (0,0) = pixel par (nibble baixo), celula (1,0) = pixel impar (nibble alto)
	// Tambem grava bits desconhecidos acima da lista (bit 7 em usage) para validar descarte seguro.
	raw := buildSyntheticAreaFlags(t, 4, 4, 400, 400, 8, 4, map[[2]uint32][2]uint32{
		{0, 0}: {0x01 | 0x80, 0x01}, // Military + bit7(desconhecido), Tier1
		{1, 0}: {0x04, 0x08},        // ContaminatedArea, Tier4
		{3, 3}: {0x02, 0x03},        // Industrial, Tier1|Tier2
	})

	af, err := newAreaFlagsReader(bytes.NewReader(raw), int64(len(raw)), lim)
	require.NoError(t, err)

	u, v, err := af.Lookup(50, 50) // col=0, row=0
	require.NoError(t, err)
	assert.Equal(t, uint32(0x01), u, "bit 7 desconhecido deve ser mascarado fora")
	assert.Equal(t, uint32(0x01), v, "nibble baixo (col=0) = Tier1")

	u, v, err = af.Lookup(150, 50) // col=1, row=0 (mesmo byte que col=0, nibble alto)
	require.NoError(t, err)
	assert.Equal(t, uint32(0x04), u, "ContaminatedArea = bit 2")
	assert.Equal(t, uint32(0x08), v, "nibble alto (col=1) = Tier4")

	// Clamp de coordenadas fora dos limites e canto superior direito (ultimo byte -> ReadAt com EOF possivel)
	u, v, err = af.Lookup(9999, 9999) // clamped para (3,3)
	require.NoError(t, err)
	assert.Equal(t, uint32(0x02), u)
	assert.Equal(t, uint32(0x03), v)

	u, v, err = af.Lookup(-50, -10) // clamped para (0,0)
	require.NoError(t, err)
	assert.Equal(t, uint32(0x01), u)
	assert.Equal(t, uint32(0x01), v)

	// Casos invalidos/truncados
	_, err = newAreaFlagsReader(bytes.NewReader(raw[:10]), 10, lim)
	assert.Error(t, err, "arquivo menor que 24 bytes deve falhar")

	_, err = newAreaFlagsReader(bytes.NewReader(raw[:len(raw)-1]), int64(len(raw)-1), lim)
	assert.Error(t, err, "arquivo truncado deve falhar")

	badDim := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint32(badDim[0:4], 0)
	_, err = newAreaFlagsReader(bytes.NewReader(badDim), int64(len(badDim)), lim)
	assert.Error(t, err, "layerW=0 deve falhar")

	badHugeDim := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint32(badHugeDim[0:4], maxAreaFlagsDim+1)
	_, err = newAreaFlagsReader(bytes.NewReader(badHugeDim), int64(len(badHugeDim)), lim)
	assert.Error(t, err, "layerW > 16384 deve falhar")

	badBits := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint32(badBits[16:20], 12)
	_, err = newAreaFlagsReader(bytes.NewReader(badBits), int64(len(badBits)), lim)
	assert.Error(t, err, "usage_bits=12 deve falhar")

	badValBits := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint32(badValBits[20+16:20+20], 3)
	_, err = newAreaFlagsReader(bytes.NewReader(badValBits), int64(len(badValBits)), lim)
	assert.Error(t, err, "value_bits=3 deve falhar")
}

func TestEconomyHealthAreaFlagsSpatialTiersAndUsages(t *testing.T) {
	const limitsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories>
        <category name="weapons"/>
        <category name="tools"/>
    </categories>
    <tags>
        <tag name="floor"/>
    </tags>
    <usageflags>
        <usage name="Military"/>
        <usage name="Industrial"/>
        <usage name="ContaminatedArea"/>
        <usage name="Underground"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
        <value name="Tier2"/>
        <value name="Tier3"/>
        <value name="Tier4"/>
    </valueflags>
</lists>
`
	const protoXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<prototype>
    <groups>
        <group name="Land_Mil_Barracks1" lootmax="4">
            <usage name="Military"/>
            <container name="lootFloor" lootmax="4">
                <category name="weapons"/>
                <tag name="floor"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
                <point pos="4 0 4"/>
            </container>
        </group>
        <group name="Land_Container_1Moh" lootmax="3">
            <usage name="Industrial"/>
            <container name="lootFloor" lootmax="3">
                <category name="weapons"/>
                <tag name="floor"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
            </container>
        </group>
        <group name="Land_Underground_Bunker" lootmax="5">
            <usage name="Military"/>
            <usage name="Underground"/>
            <value name="Tier2"/>
            <container name="lootFloor" lootmax="5">
                <category name="weapons"/>
                <tag name="floor"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
                <point pos="4 0 4"/>
                <point pos="5 0 5"/>
            </container>
        </group>
    </groups>
</prototype>
`
	const typesXMLData = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <type name="VSD_Tier4">
        <nominal>3</nominal>
        <lifetime>14400</lifetime>
        <restock>1800</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier4"/>
        <tag name="floor"/>
    </type>
    <type name="M4A1_GasZone">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <restock>1800</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="ContaminatedArea"/>
        <value name="Tier1"/>
        <tag name="floor"/>
    </type>
    <type name="Bunker_SubItem">
        <nominal>4</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>2</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Underground"/>
        <value name="Tier2"/>
        <tag name="floor"/>
    </type>
    <type name="MissingTier3Item">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier3"/>
        <tag name="floor"/>
    </type>
</types>
`
	// Posicoes numa grade 8x8 de mundo 800x800 (cada celula = 100m x 100m):
	// - (50, 50)   -> col=0, row=0: Tier1 (bit0=0x1), usage=0 (barracks na costa: nao serve para Tier4)
	// - (150, 50)  -> col=1, row=0: Tier4 (bit3=0x8), usage=Military (bit0=0x1) (1 barracks em Tisy -> 4 pts)
	// - (250, 50)  -> col=2, row=0: Tier1 (bit0=0x1), usage=Industrial|ContaminatedArea (0x2|0x4=0x6) (Rify -> 3 pts)
	// - (350, 50)  -> col=3, row=0: Tier1 (bit0=0x1), usage=0 (container fora da gas zone: nao serve para ContaminatedArea)
	// - (50, 150)  -> col=0, row=1: value=0, usage=Military (0x1) (Bunker Enoch: proto fornece Underground + Tier2!)
	const posXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<map>
    <group name="Land_Mil_Barracks1" pos="50.0 10.0 50.0" rpy="0 0 0" a="0"/>
    <group name="Land_Mil_Barracks1" pos="150.0 10.0 50.0" rpy="0 0 0" a="0"/>
    <group name="Land_Container_1Moh" pos="250.0 10.0 50.0" rpy="0 0 0" a="0"/>
    <group name="Land_Container_1Moh" pos="350.0 10.0 50.0" rpy="0 0 0" a="0"/>
    <group name="Land_Underground_Bunker" pos="50.0 10.0 150.0" rpy="0 0 0" a="0"/>
</map>
`
	cells := map[[2]uint32][2]uint32{
		{0, 0}: {0x00, 0x01}, // Tier1
		{1, 0}: {0x01, 0x08}, // Military + Tier4 (nibble alto do byte 0 em 4-bit!)
		{2, 0}: {0x06, 0x01}, // Industrial|ContaminatedArea + Tier1
		{3, 0}: {0x00, 0x01}, // Tier1 sem ContaminatedArea
		{0, 1}: {0x01, 0x00}, // Military sem tier no mapa (proto tem Underground + Tier2)
	}

	for _, tc := range []struct {
		name      string
		usageBits uint32
		valueBits uint32
	}{
		{name: "usage8_value4_LSB", usageBits: 8, valueBits: 4},
		{name: "usage32_value8", usageBits: 32, valueBits: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			writeMission(t, e.mission, map[string]string{
				"cfglimitsdefinition.xml": limitsXML,
				"db/" + typesFile:         typesXMLData,
				"mapgroupproto.xml":       protoXML,
				"mapgrouppos.xml":         posXML,
				"db/events.xml":           "<events/>\n",
				"cfgspawnabletypes.xml":   "<spawnabletypes/>\n",
				"cfgrandompresets.xml":    "<randompresets/>\n",
			})
			afBytes := buildSyntheticAreaFlags(t, 8, 8, 800, 800, tc.usageBits, tc.valueBits, cells)
			require.NoError(t, os.WriteFile(filepath.Join(e.mission, areaFlagsFile), afBytes, 0o640))

			rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
			require.NoError(t, err)
			assert.Empty(t, rep.Warnings)
			assert.True(t, rep.HasMapData)
			assert.Equal(t, 3, rep.Summary.UniquePosGroups)
			assert.Equal(t, 5, rep.Summary.MapGroupInsts)

			byName := map[string]EconomyHealthItem{}
			for _, it := range rep.Items {
				byName[it.Name] = it
			}

			// Apenas o barracks na celula Tier4 conta (4 pts, 1 grupo) — o barracks em Tier1 e filtrado
			vsd := byName["VSD_Tier4"]
			assert.Equal(t, HealthStatusOK, vsd.Status)
			assert.Equal(t, 1, vsd.EligibleGroups)
			assert.Equal(t, 4, vsd.EligiblePoints)

			// M4A1_GasZone usa ContaminatedArea (ausente no proto, injetado por areaflags.map na celula 2,0 -> 3 pts)
			m4 := byName["M4A1_GasZone"]
			assert.Equal(t, HealthStatusOK, m4.Status)
			assert.Equal(t, 1, m4.EligibleGroups)
			assert.Equal(t, 3, m4.EligiblePoints)

			// Bunker_SubItem preserva Underground + Tier2 do proto por uniao mesmo com valueMask=0 e usageMask=Military no mapa
			bunker := byName["Bunker_SubItem"]
			assert.Equal(t, HealthStatusOK, bunker.Status)
			assert.Equal(t, 1, bunker.EligibleGroups)
			assert.Equal(t, 5, bunker.EligiblePoints)

			// Nenhum predio militar esta em Tier3 -> loot morto real detectado gracas ao areaflags.map
			t3 := byName["MissingTier3Item"]
			assert.Equal(t, HealthStatusDead, t3.Status)
			assert.Equal(t, 0, t3.EligiblePoints)
		})
	}
}

func TestEconomyHealthAreaFlagsInvalidAndMissingFallback(t *testing.T) {
	const limitsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories><category name="weapons"/></categories>
    <tags><tag name="floor"/></tags>
    <usageflags><usage name="Military"/></usageflags>
    <valueflags><value name="Tier1"/><value name="Tier4"/></valueflags>
</lists>
`
	const typesXMLData = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <type name="VSD_Tier4">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier4"/>
        <tag name="floor"/>
    </type>
</types>
`
	const posXML = `<map>
    <group name="Land_Mil_Barracks1" pos="100 0 100" rpy="0 0 0" a="0"/>
    <group name="Land_Mil_Barracks1"/>
</map>
`
	cases := []struct {
		name        string
		writeLimits bool
		limitsBody  string
		writeAF     bool
		afBody      []byte
		wantWarnSub string
	}{
		{
			name:        "ausente",
			writeLimits: true,
			limitsBody:  limitsXML,
			writeAF:     false,
			wantWarnSub: "areaflags.map nao encontrado",
		},
		{
			name:        "truncado",
			writeLimits: true,
			limitsBody:  limitsXML,
			writeAF:     true,
			afBody:      []byte{0x01, 0x02, 0x03, 0x04},
			wantWarnSub: "areaflags.map invalido",
		},
		{
			name:        "cabecalho_invalido",
			writeLimits: true,
			limitsBody:  limitsXML,
			writeAF:     true,
			afBody: func() []byte {
				b := make([]byte, 32)
				binary.LittleEndian.PutUint32(b[0:4], 4096)
				binary.LittleEndian.PutUint32(b[4:8], 4096)
				binary.LittleEndian.PutUint32(b[8:12], 15360)
				binary.LittleEndian.PutUint32(b[12:16], 15360)
				binary.LittleEndian.PutUint32(b[16:20], 99) // bits invalido
				return b
			}(),
			wantWarnSub: "areaflags.map invalido",
		},
		{
			name:        "sem_cfglimitsdefinition",
			writeLimits: false,
			writeAF:     true,
			afBody:      buildSyntheticAreaFlags(t, 4, 4, 400, 400, 8, 4, nil),
			wantWarnSub: "cfglimitsdefinition.xml nao encontrado",
		},
		{
			name:        "cfglimitsdefinition_sem_valueflags",
			writeLimits: true,
			limitsBody:  `<lists><usageflags><usage name="Military"/></usageflags><valueflags/></lists>`,
			writeAF:     true,
			afBody:      buildSyntheticAreaFlags(t, 4, 4, 400, 400, 8, 4, nil),
			wantWarnSub: "sem usageflags/valueflags",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			files := map[string]string{
				"db/" + typesFile:       typesXMLData,
				"mapgroupproto.xml":     healthProtoXML,
				"mapgrouppos.xml":       posXML,
				"db/events.xml":         "<events/>\n",
				"cfgspawnabletypes.xml": "<spawnabletypes/>\n",
				"cfgrandompresets.xml":  "<randompresets/>\n",
			}
			if tc.writeLimits {
				files["cfglimitsdefinition.xml"] = tc.limitsBody
			}
			writeMission(t, e.mission, files)
			if tc.writeAF {
				require.NoError(t, os.WriteFile(filepath.Join(e.mission, areaFlagsFile), tc.afBody, 0o640))
			}

			rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
			require.NoError(t, err)
			assert.True(t, rep.HasMapData)
			foundWarn := false
			for _, w := range rep.Warnings {
				if strings.Contains(w, tc.wantWarnSub) {
					foundWarn = true
					break
				}
			}
			assert.True(t, foundWarn, "esperado aviso contendo %q; obtidos: %v", tc.wantWarnSub, rep.Warnings)

			// Fallback limpo: sem areaflags ativo, proto sem <value> continua aceitando VSD_Tier4 (2 * 3 = 6 pts)
			require.Len(t, rep.Items, 1)
			assert.Equal(t, HealthStatusOK, rep.Items[0].Status)
			assert.Equal(t, 6, rep.Items[0].EligiblePoints)
		})
	}
}

// TestT46EconomyHealthLargeAreaFlagsMemoryBudget valida o orcamento de memoria (< 40 MB / T-46)
// com um areaflags.map de tamanho real (4096x4096 = 80 MiB no disco) combinado com mapgrouppos.xml > 10 MB,
// comprovando leitura sob demanda via io.ReaderAt sem carregar o arquivo binario inteiro em RAM.
func TestT46EconomyHealthLargeAreaFlagsMemoryBudget(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	writeMission(t, e.mission, map[string]string{
		"cfglimitsdefinition.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories>
        <category name="weapons"/>
        <category name="clothes"/>
        <category name="food"/>
    </categories>
    <tags>
        <tag name="floor"/>
        <tag name="shelves"/>
    </tags>
    <usageflags>
        <usage name="Military"/>
        <usage name="Town"/>
        <usage name="Village"/>
        <usage name="ContaminatedArea"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
        <value name="Tier2"/>
        <value name="Tier3"/>
        <value name="Tier4"/>
        <value name="Unique"/>
    </valueflags>
</lists>
`,
		"db/" + typesFile: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<types>
    <type name="TisyRifle">
        <nominal>6</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>3</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
        <value name="Tier4"/>
        <tag name="floor"/>
    </type>
    <type name="GasRifle">
        <nominal>2</nominal>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <min>1</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="ContaminatedArea"/>
        <value name="Tier1"/>
        <tag name="floor"/>
    </type>
    <type name="TShirt_Red">
        <nominal>60</nominal>
        <lifetime>7200</lifetime>
        <restock>0</restock>
        <min>30</min>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="clothes"/>
        <usage name="Town"/>
    </type>
</types>
`,
		"mapgroupproto.xml":     healthProtoXML,
		"db/events.xml":         "<events/>\n",
		"cfgspawnabletypes.xml": "<spawnabletypes/>\n",
		"cfgrandompresets.xml":  "<randompresets/>\n",
	})

	// Cria areaflags.map real de 4096x4096 (83.886.104 bytes = 80 MiB + 24 bytes) no disco sem alocar 80 MiB em RAM
	const (
		layerDim   = uint32(4096)
		worldDim   = uint32(15360)
		usageBytes = int64(layerDim) * int64(layerDim) * 4
		valueBytes = int64(layerDim) * int64(layerDim)
		totalSize  = int64(areaFlagsHeaderBytes) + usageBytes + valueBytes
	)
	afPath := filepath.Join(e.mission, areaFlagsFile)
	afFile, err := os.Create(afPath)
	require.NoError(t, err)
	require.NoError(t, afFile.Truncate(totalSize))
	var hdr [20]byte
	binary.LittleEndian.PutUint32(hdr[0:4], layerDim)
	binary.LittleEndian.PutUint32(hdr[4:8], layerDim)
	binary.LittleEndian.PutUint32(hdr[8:12], worldDim)
	binary.LittleEndian.PutUint32(hdr[12:16], worldDim)
	binary.LittleEndian.PutUint32(hdr[16:20], 32)
	_, err = afFile.WriteAt(hdr[:], 0)
	require.NoError(t, err)
	var vhdr [4]byte
	binary.LittleEndian.PutUint32(vhdr[:], 8)
	_, err = afFile.WriteAt(vhdr[:], 20+usageBytes)
	require.NoError(t, err)

	paintCell := func(x, z float64, uMask uint32, vMask byte) {
		col := int64(x * float64(layerDim) / float64(worldDim))
		row := int64(z * float64(layerDim) / float64(worldDim))
		idx := row*int64(layerDim) + col
		var ub [4]byte
		binary.LittleEndian.PutUint32(ub[:], uMask)
		_, werr := afFile.WriteAt(ub[:], 20+idx*4)
		require.NoError(t, werr)
		_, werr = afFile.WriteAt([]byte{vMask}, 20+usageBytes+4+idx)
		require.NoError(t, werr)
	}
	// Tisy (1600, 14000): Military + Tier4 (0x08)
	paintCell(1600, 14000, 0x01, 0x08)
	// Rify (13850, 11150): ContaminatedArea (bit 3 = 0x08) + Tier1 (0x01)
	paintCell(13850, 11150, 0x08, 0x01)
	// Elektro (10450, 2250): Tier1 (0x01)
	paintCell(10450, 2250, 0x00, 0x01)
	require.NoError(t, afFile.Close())

	// Gera mapgrouppos.xml > 10 MB no disco
	posPath := filepath.Join(e.mission, "mapgrouppos.xml")
	pf, err := os.Create(posPath)
	require.NoError(t, err)
	bw := bufio.NewWriterSize(pf, 64*1024)
	_, err = bw.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<map>\n")
	require.NoError(t, err)
	// 2 barracks em Tisy (Tier4 -> 2*3 = 6 pts) + 1 barracks em Rify (ContaminatedArea + Tier1 -> 1*3 = 3 pts) + 2 barracks em Elektro (Tier1)
	_, err = bw.WriteString("    <group name=\"Land_Mil_Barracks1\" pos=\"1600.0 10.0 14000.0\" rpy=\"0 0 0\" a=\"0\"/>\n")
	require.NoError(t, err)
	_, err = bw.WriteString("    <group name=\"Land_Mil_Barracks1\" pos=\"1600.0 10.0 14000.0\" rpy=\"0 0 0\" a=\"0\"/>\n")
	require.NoError(t, err)
	_, err = bw.WriteString("    <group name=\"Land_Mil_Barracks1\" pos=\"13850.0 10.0 11150.0\" rpy=\"0 0 0\" a=\"0\"/>\n")
	require.NoError(t, err)
	_, err = bw.WriteString("    <group name=\"Land_Mil_Barracks1\" pos=\"10450.0 10.0 2250.0\" rpy=\"0 0 0\" a=\"0\"/>\n")
	require.NoError(t, err)
	_, err = bw.WriteString("    <group name=\"Land_Mil_Barracks1\" pos=\"10450.0 10.0 2250.0\" rpy=\"0 0 0\" a=\"0\"/>\n")
	require.NoError(t, err)
	const houseCount = 135000
	for i := 0; i < houseCount; i++ {
		_, err = fmt.Fprintf(bw, "    <group name=\"Land_House_1W01\" pos=\"10450.00 12.34 2250.00\" rpy=\"0.00 0.00 90.00\" a=\"90.00\"/>\n")
		require.NoError(t, err)
	}
	_, err = bw.WriteString("</map>\n")
	require.NoError(t, err)
	require.NoError(t, bw.Flush())
	require.NoError(t, pf.Close())

	fi, err := os.Stat(posPath)
	require.NoError(t, err)
	require.Greater(t, fi.Size(), int64(10<<20), "T-46 exige mapgrouppos.xml > 10 MB")

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	rep, err := e.s.EconomyHealth(ctx, "chernarus_1")
	require.NoError(t, err)

	runtime.GC()
	runtime.ReadMemStats(&after)
	var liveDelta int64
	if after.HeapAlloc > before.HeapAlloc {
		liveDelta = int64(after.HeapAlloc - before.HeapAlloc)
	}
	assert.Less(t, liveDelta, int64(40<<20), "pico de heap retido com areaflags.map de 80 MiB deve ficar abaixo de 40 MB (T-46)")
	assert.Empty(t, rep.Warnings)
	assert.True(t, rep.HasMapData)

	byName := map[string]EconomyHealthItem{}
	for _, it := range rep.Items {
		byName[it.Name] = it
	}
	assert.Equal(t, HealthStatusOK, byName["TisyRifle"].Status)
	assert.Equal(t, 6, byName["TisyRifle"].EligiblePoints, "apenas 2 barracks em Tisy (Tier4) = 6 pontos")

	assert.Equal(t, HealthStatusOK, byName["GasRifle"].Status)
	assert.Equal(t, 3, byName["GasRifle"].EligiblePoints, "apenas 1 barracks em Rify (ContaminatedArea+Tier1) = 3 pontos")

	assert.Equal(t, HealthStatusOK, byName["TShirt_Red"].Status)
	assert.Equal(t, houseCount*5, byName["TShirt_Red"].EligiblePoints)
}
