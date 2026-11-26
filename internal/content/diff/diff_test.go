package diff_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/diff"
)

func apply(edits []diff.Edit) (a, b string) {
	var sa, sb strings.Builder
	for _, e := range edits {
		if e.Op != diff.Insert {
			sa.WriteString(e.Line)
		}
		if e.Op != diff.Delete {
			sb.WriteString(e.Line)
		}
	}
	return sa.String(), sb.String()
}

func TestComputeReconstructs(t *testing.T) {
	cases := [][2]string{
		{"", ""}, {"a\n", ""}, {"", "a\n"}, {"a\nb\nc\n", "a\nx\nc\n"},
		{"1\n2\n3\n4\n5\n", "0\n1\n3\n5\n6\n"}, {"a\r\nb\r\n", "a\r\nc\r\n"}, {"sem fim", "sem fim!"},
	}
	for _, c := range cases {
		a, b := apply(diff.Compute(diff.Lines(c[0]), diff.Lines(c[1])))
		assert.Equal(t, c[0], a)
		assert.Equal(t, c[1], b)
	}
}

func TestUnified(t *testing.T) {
	var lines []string
	for i := 1; i <= 40; i++ {
		lines = append(lines, fmt.Sprintf("linha %d\n", i))
	}
	a := strings.Join(lines, "")
	lines[19] = "linha 20 mudada\n"
	b := strings.Join(lines, "")
	u := diff.Unified("disco/db/types.xml", "rascunho/db/types.xml", a, b, 3)
	assert.Contains(t, u, "--- disco/db/types.xml\n+++ rascunho/db/types.xml\n")
	assert.Contains(t, u, "@@ -17,7 +17,7 @@\n")
	assert.Contains(t, u, "-linha 20\n+linha 20 mudada\n")
	assert.NotContains(t, u, "linha 10\n", "so o contexto perto da mudanca")
	assert.Empty(t, diff.Unified("a", "b", a, a, 3), "sem diferenca")
}

func TestLargeFileFewChanges(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40000; i++ {
		fmt.Fprintf(&sb, "<type name=\"Item%d\"><nominal>%d</nominal></type>\n", i, i%50)
	}
	a := sb.String()
	b := strings.Replace(a, "<type name=\"Item20000\"><nominal>0</nominal>", "<type name=\"Item20000\"><nominal>99</nominal>", 1)
	u := diff.Unified("a", "b", a, b, 3)
	assert.Equal(t, 1, strings.Count(u, "@@ "))
}
