package xmlpatch_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/missions"
)

const sample = "\xEF\xBB\xBF<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\r\n" +
	"<!-- economia <custom> -->\r\n" +
	"<types>\r\n" +
	"\t<type name=\"AKM\">\r\n" +
	"\t\t<nominal>10</nominal>\r\n" +
	"\t\t<min>5</min>\r\n" +
	"\t\t<flags count_in_cargo='0'  count_in_map=\"1\"/>\r\n" +
	"\t\t<usage name=\"Military\"/>\r\n" +
	"\t</type>\r\n" +
	"\t<type name=\"Apple &amp; Co\"><nominal>3</nominal></type>\r\n" +
	"</types>\r\n"

func TestRoundTripAndTree(t *testing.T) {
	d, err := xmlpatch.Parse([]byte(sample))
	require.NoError(t, err)
	out, err := d.Edit().Apply()
	require.NoError(t, err)
	assert.Equal(t, sample, string(out), "sem edicoes: byte a byte")
	assert.Equal(t, "\r\n", d.Newline)

	types := d.Root.ChildrenNamed("type")
	require.Len(t, types, 2)
	name, _ := types[1].Attr("name")
	assert.Equal(t, "Apple & Co", name, "entidade decodificada")
	assert.Equal(t, "10", types[0].Child("nominal").Text())
	assert.Equal(t, 4, types[0].Line())
	v, ok := types[0].Child("flags").Attr("count_in_cargo")
	assert.True(t, ok)
	assert.Equal(t, "0", v, "aspas simples")
}

func TestMinimalEdits(t *testing.T) {
	d, err := xmlpatch.Parse([]byte(sample))
	require.NoError(t, err)
	akm := d.Root.ChildrenNamed("type")[0]
	e := d.Edit()
	e.SetText(akm.Child("nominal"), "20")
	e.SetAttr(akm.Child("flags"), "count_in_map", "0")
	e.SetAttr(akm.Child("flags"), "crafted", "1")
	e.Remove(akm.Child("min"))
	e.InsertAfter(akm.Child("usage"), `<tag name="floor"/>`)
	out, err := e.Apply()
	require.NoError(t, err)
	want := strings.NewReplacer(
		"<nominal>10</nominal>", "<nominal>20</nominal>",
		"\t\t<min>5</min>\r\n", "",
		`count_in_map="1"/>`, `count_in_map="0" crafted="1"/>`,
		"<usage name=\"Military\"/>\r\n", "<usage name=\"Military\"/>\r\n\t\t<tag name=\"floor\"/>\r\n",
	).Replace(sample)
	assert.Equal(t, want, string(out))
	_, err = xmlpatch.Parse(out)
	require.NoError(t, err, "resultado continua valido")
}

func TestAppendChildAndRemoveType(t *testing.T) {
	src := "<types>\n    <type name=\"A\">\n        <nominal>1</nominal>\n    </type>\n</types>\n"
	d, err := xmlpatch.Parse([]byte(src))
	require.NoError(t, err)
	e := d.Edit()
	e.AppendChild(d.Root, "<type name=\"B\">\n    <nominal>2</nominal>\n</type>")
	out, err := e.Apply()
	require.NoError(t, err)
	assert.Equal(t, "<types>\n    <type name=\"A\">\n        <nominal>1</nominal>\n    </type>\n    <type name=\"B\">\n        <nominal>2</nominal>\n    </type>\n</types>\n", string(out))

	d2, _ := xmlpatch.Parse(out)
	e2 := d2.Edit()
	e2.Remove(d2.Root.Children[0])
	out2, _ := e2.Apply()
	assert.Equal(t, "<types>\n    <type name=\"B\">\n        <nominal>2</nominal>\n    </type>\n</types>\n", string(out2))

	empty, _ := xmlpatch.Parse([]byte("<types>\n</types>\n"))
	e3 := empty.Edit()
	e3.AppendChild(empty.Root, `<type name="C"/>`)
	out3, _ := e3.Apply()
	assert.Equal(t, "<types>\n    <type name=\"C\"/>\n</types>\n", string(out3), "recuo padrao sem irmaos")
}

func TestOverlapAndErrors(t *testing.T) {
	d, _ := xmlpatch.Parse([]byte(sample))
	n := d.Root.ChildrenNamed("type")[0].Child("nominal")
	e := d.Edit()
	e.SetText(n, "1")
	e.Remove(n)
	_, err := e.Apply()
	require.ErrorIs(t, err, xmlpatch.ErrOverlap)

	for src, msg := range map[string]string{
		"<a><b></a>":           "fecha <b>",
		"<a>":                  "sem fechamento",
		"<a x=1/>":             "sem aspas",
		"<a><!-- x </a>":       "comentario",
		"<a/>lixo":             "fora do elemento raiz",
		"<a b=\"1\" b2></a>":   "sem valor",
		"<types><t></types>\n": "linha 1",
	} {
		_, err := xmlpatch.Parse([]byte(src))
		require.Error(t, err, src)
		assert.Contains(t, err.Error(), msg, src)
	}
	var se *xmlpatch.SyntaxError
	_, err = xmlpatch.Parse([]byte("<a>\n<b>\n</a>"))
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 3, se.Line)
}

// TestRealMissionsByteIdentical e o T-26 (spec §13.4): todo XML das missoes e mods locais e lido,
// os tokens cobrem o arquivo inteiro e uma edicao muda so o trecho editado.
func TestRealMissionsByteIdentical(t *testing.T) {
	files := missions.Files(t, ".xml")
	parsed, malformed := 0, 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		toks, err := xmlpatch.Tokenize(src)
		if err != nil {
			malformed++
			t.Logf("nao tokeniza (sera erro do validador): %s: %v", f, err)
			continue
		}
		var b bytes.Buffer
		for _, tk := range toks {
			b.Write(src[tk.Start:tk.End])
		}
		require.True(t, bytes.Equal(src, b.Bytes()), "tokens cobrem o arquivo: %s", f)
		d, err := xmlpatch.Parse(src)
		if err != nil {
			malformed++
			t.Logf("malformado (sera erro do validador): %s: %v", f, err)
			continue
		}
		out, err := d.Edit().Apply()
		require.NoError(t, err)
		require.True(t, bytes.Equal(src, out), "abrir e salvar sem edicao: %s", f)
		parsed++
		if filepath.Base(f) == "types.xml" && d.Root != nil {
			checkMinimalEdit(t, f, d)
		}
	}
	t.Logf("%d arquivos XML identicos byte a byte; %d malformados", parsed, malformed)
	require.Positive(t, parsed)
}

func checkMinimalEdit(t *testing.T, f string, d *xmlpatch.Doc) {
	t.Helper()
	types := d.Root.ChildrenNamed("type")
	if len(types) == 0 {
		t.Logf("types.xml sem <type>: %s", f)
		return
	}
	n := types[len(types)/2].Child("nominal")
	if n == nil {
		return
	}
	e := d.Edit()
	e.SetText(n, "999")
	out, err := e.Apply()
	require.NoError(t, err)
	// tudo fora do trecho editado permanece igual
	assert.Equal(t, d.Src[:n.InnerStart], out[:n.InnerStart], f)
	assert.Equal(t, d.Src[n.InnerEnd:], out[n.InnerStart+3:], f)
}
