package content

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cfggameplay.json vanilla mistura tabs e espacos; as edicoes nao podem reformatar o resto.
const gameplayJSON = "{\n\t\"version\": 123,\n\t\"PlayerData\": {\n\t\t\"disablePersonalLight\": false,\n        \"StaminaData\": {\n\t\t\t\"sprintStaminaModifierErc\": 1.0\n\t\t}\n\t},\n\t\"WorldsData\": {\n\t\t\"lightingConfig\": 1\n\t}\n}\n"

func TestJSONOpsMarkGameplay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{GameplayFile: gameplayJSON, "custom/bad.json": "{oops"})

	v, err := e.s.JSONTree(ctx, "chernarus_1", GameplayFile)
	require.NoError(t, err)
	assert.True(t, v.Exists)
	assert.Empty(t, v.Error)
	assert.False(t, v.EnableGameplay, "nada no rascunho ainda")

	rev, err := e.s.ApplyJSONOps(ctx, "chernarus_1", GameplayFile, []JSONOp{
		{Op: "set", Path: []string{"PlayerData", "disablePersonalLight"}, Value: "true"},
		{Op: "add", Path: []string{"PlayerData"}, Key: "spawnGearPresetFiles", Value: `["custom/loadout.json"]`},
	}, v.DraftRev, "dono")
	require.NoError(t, err)

	v, err = e.s.JSONTree(ctx, "chernarus_1", GameplayFile)
	require.NoError(t, err)
	assert.True(t, v.InDraft)
	assert.True(t, v.EnableGameplay, "gravar o cfggameplay.json liga enableCfgGameplayFile na publicacao")
	assert.Equal(t, rev, v.DraftRev)
	assert.Contains(t, v.Content, `"disablePersonalLight": true`)
	assert.Contains(t, v.Content, `"spawnGearPresetFiles"`)
	assert.Contains(t, v.Content, "        \"StaminaData\": {", "linha com espacos intacta")
	assert.Contains(t, v.Content, "\t\"WorldsData\": {\n\t\t\"lightingConfig\": 1\n\t}\n}\n")

	_, err = e.s.ApplyJSONOps(ctx, "chernarus_1", GameplayFile, []JSONOp{{Op: "set", Path: []string{"Nada"}, Value: "1"}}, rev, "dono")
	require.Error(t, err)

	bad, err := e.s.JSONTree(ctx, "chernarus_1", "custom/bad.json")
	require.NoError(t, err)
	assert.NotEmpty(t, bad.Error)
	_, err = e.s.ApplyJSONOps(ctx, "chernarus_1", "custom/bad.json", []JSONOp{{Op: "set", Path: []string{}, Value: "{}"}}, rev, "dono")
	require.Error(t, err)
}

func TestMapsWorldSizeAndImage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	m, err := e.s.MapOf(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "chernarusplus", m)
	info, err := e.s.Map(ctx, m)
	require.NoError(t, err)
	assert.Equal(t, MapInfo{Map: m, WorldSize: 15360, Source: "builtin"}, info)

	info, err = e.s.Map(ctx, "meumapa")
	require.NoError(t, err)
	assert.Equal(t, "unknown", info.Source)
	require.NoError(t, e.s.SetWorldSize(ctx, "meumapa", 10240, "dono"))
	require.Error(t, e.s.SetWorldSize(ctx, "meumapa", 50, "dono"))
	require.Error(t, e.s.SetWorldSize(ctx, "../x", 10240, "dono"))
	size, ok := e.s.worldSize(ctx, "meumapa")
	assert.True(t, ok)
	assert.InDelta(t, 10240, size, 0)

	require.Error(t, e.s.SaveMapImage(ctx, "meumapa", strings.NewReader("GIF89a nao"), "dono"))
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...)
	require.NoError(t, e.s.SaveMapImage(ctx, "meumapa", bytes.NewReader(png), "dono"))
	info, err = e.s.Map(ctx, "meumapa")
	require.NoError(t, err)
	assert.Equal(t, MapInfo{Map: "meumapa", WorldSize: 10240, Source: "configured", HasImage: true}, info)
	f, ct, err := e.s.MapImage(ctx, "meumapa")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	assert.Equal(t, "image/png", ct)
}

func TestPublishEnablesGameplay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	writeMission(t, e.mission, map[string]string{GameplayFile: gameplayJSON})
	var enabled []string
	e.s.EnableGameplay = func(_ context.Context, id, by string) error {
		enabled = append(enabled, id+"/"+by)
		return nil
	}
	v, err := e.s.JSONTree(ctx, "chernarus_1", GameplayFile)
	require.NoError(t, err)
	_, err = e.s.ApplyJSONOps(ctx, "chernarus_1", GameplayFile, []JSONOp{{Op: "set", Path: []string{"version"}, Value: "124"}}, v.DraftRev, "dono")
	require.NoError(t, err)
	_, err = e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"chernarus_1/dono"}, enabled, "enableCfgGameplayFile so na publicacao")
}
