package content

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	assert.Len(t, rep.Warnings, 5, "avisos para mapgrouppos, mapgroupproto, events, spawnabletypes e randompresets ausentes")
	assert.Equal(t, 1, rep.Summary.TotalTypes)
	assert.Equal(t, 0, rep.Summary.DeadLoot, "sem dados de mapa nao acusa falsos positivos de loot morto")
	require.Len(t, rep.Items, 1)
	assert.Equal(t, "AKM", rep.Items[0].Name)
	assert.Equal(t, "db/types.xml", rep.Items[0].SourceFile)
}
