package jsonpatch_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/jsonpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/missions"
)

// Mesmo estilo do cfggameplay.json vanilla: tab e espaco misturados, "{" em linha propria, 1.0.
const gameplay = "{\n\t\"version\": 123,\n\t\"GeneralData\":\n\t{\n\t\t\"disableBaseDamage\": false,\n\t\t\"disableRespawnDialog\": false\n\t},\n    \"PlayerData\":\n\t{\n\t\t\"staminaMax\": 100.0,\n\t\t\"spawnGearPresetFiles\": []\n\t}\n}\n"

func TestRoundTripAndRead(t *testing.T) {
	d, err := jsonpatch.Parse([]byte(gameplay))
	require.NoError(t, err)
	out, err := d.Edit().Apply()
	require.NoError(t, err)
	assert.Equal(t, gameplay, string(out))
	assert.Equal(t, float64(123), d.At("version").Float())
	assert.False(t, d.At("GeneralData", "disableBaseDamage").Bool())
	assert.Equal(t, "100.0", d.At("PlayerData", "staminaMax").Raw())
	assert.Nil(t, d.At("Nada", "x"))
}

func TestEditsKeepFormat(t *testing.T) {
	d, err := jsonpatch.Parse([]byte(gameplay))
	require.NoError(t, err)
	e := d.Edit()
	require.NoError(t, e.Set(d.At("GeneralData", "disableBaseDamage"), true))
	require.NoError(t, e.Set(d.At("PlayerData", "staminaMax"), json.Number("150.0")))
	require.NoError(t, e.AddMember(d.At("GeneralData"), "disableContainerDamage", "true"))
	require.NoError(t, e.Append(d.At("PlayerData", "spawnGearPresetFiles"), `"custom/loadout.json"`))
	out, err := e.Apply()
	require.NoError(t, err)
	want := "{\n\t\"version\": 123,\n\t\"GeneralData\":\n\t{\n\t\t\"disableBaseDamage\": true,\n\t\t\"disableRespawnDialog\": false,\n\t\t\"disableContainerDamage\": true\n\t},\n    \"PlayerData\":\n\t{\n\t\t\"staminaMax\": 150.0,\n\t\t\"spawnGearPresetFiles\": [\"custom/loadout.json\"]\n\t}\n}\n"
	assert.Equal(t, want, string(out))
}

func TestRemoveMember(t *testing.T) {
	src := "{\n  \"a\": 1,\n  \"b\": 2,\n  \"c\": 3\n}"
	for key, want := range map[string]string{
		"a": "{\n  \"b\": 2,\n  \"c\": 3\n}",
		"b": "{\n  \"a\": 1,\n  \"c\": 3\n}",
		"c": "{\n  \"a\": 1,\n  \"b\": 2\n}",
	} {
		d, _ := jsonpatch.Parse([]byte(src))
		e := d.Edit()
		require.NoError(t, e.RemoveMember(d.Root, key))
		out, err := e.Apply()
		require.NoError(t, err)
		assert.Equal(t, want, string(out), key)
	}
	one, _ := jsonpatch.Parse([]byte(`{"x": {"only": 1}}`))
	e := one.Edit()
	require.NoError(t, e.RemoveMember(one.At("x"), "only"))
	out, _ := e.Apply()
	assert.Equal(t, `{"x": {}}`, string(out))
}

func TestAddToEmptyAndInline(t *testing.T) {
	d, _ := jsonpatch.Parse([]byte("{\n    \"a\": {}\n}\n"))
	e := d.Edit()
	require.NoError(t, e.AddMember(d.At("a"), "b", `{"c": 1}`))
	out, err := e.Apply()
	require.NoError(t, err)
	assert.Equal(t, "{\n    \"a\": {\n        \"b\": {\"c\": 1}\n    }\n}\n", string(out))

	inl, _ := jsonpatch.Parse([]byte(`{"a": 1}`))
	e2 := inl.Edit()
	require.NoError(t, e2.AddMember(inl.Root, "b", "2"))
	out2, _ := e2.Apply()
	assert.Equal(t, `{"a": 1, "b": 2}`, string(out2))
	assert.Error(t, e2.AddMember(inl.Root, "a", "1"), "chave repetida")
	assert.Error(t, e2.SetRaw(inl.At("a"), "{quebrado"), "valor novo invalido")
}

func TestCommentsAndErrors(t *testing.T) {
	src := "// config do mod\n{\n  /* bloco */ \"a\": 1 // fim\n}\n"
	d, err := jsonpatch.Parse([]byte(src))
	require.NoError(t, err)
	out, _ := d.Edit().Apply()
	assert.Equal(t, src, string(out))
	for _, bad := range []string{`{"a": 1,}`, `{"a" 1}`, `[1 2]`, `{"a": tru}`, `{"a": 1} x`, "{\"a\": \"x\ny\"}", `{"a": 01.2.3}`} {
		_, err := jsonpatch.Parse([]byte(bad))
		assert.Error(t, err, bad)
	}
	var se *jsonpatch.SyntaxError
	_, err = jsonpatch.Parse([]byte("{\n\"a\": 1,\n}"))
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 3, se.Line)
}

// TestRealMissionsByteIdentical e o T-26 para JSON (spec §13.4).
func TestRealMissionsByteIdentical(t *testing.T) {
	parsed, malformed := 0, 0
	for _, f := range missions.Files(t, ".json") {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		d, err := jsonpatch.Parse(src)
		if err != nil {
			malformed++
			t.Logf("malformado (sera erro do validador): %s: %v", f, err)
			continue
		}
		out, err := d.Edit().Apply()
		require.NoError(t, err)
		require.True(t, bytes.Equal(src, out), "abrir e salvar sem edicao: %s", f)
		parsed++
		if v := d.At("GeneralData", "disableBaseDamage"); v != nil { // cfggameplay.json
			e := d.Edit()
			require.NoError(t, e.Set(v, !v.Bool()))
			out, err := e.Apply()
			require.NoError(t, err, f)
			assert.Equal(t, src[:v.Start], out[:v.Start], "antes do valor igual: %s", f)
		}
	}
	t.Logf("%d arquivos JSON identicos byte a byte; %d malformados", parsed, malformed)
	require.Positive(t, parsed)
}
