// Package diff gera diffs de linhas no formato unificado (para "ord content diff" e o conflito de
// tres vias). Usa o algoritmo de Myers, O((N+M)D): rapido para poucas mudancas num arquivo grande
// como o types.xml vanilla (~40 mil linhas).
package diff

import (
	"fmt"
	"strings"
)

// Op e uma operacao de linha.
type Op byte

// Operacoes.
const (
	Equal  Op = ' '
	Delete Op = '-'
	Insert Op = '+'
)

// Edit e uma linha do diff.
type Edit struct {
	Op   Op
	Line string
}

// Lines divide um texto em linhas, mantendo a quebra de linha (para nao perder \r\n).
func Lines(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.SplitAfter(s, "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// Compute devolve a sequencia de edicoes que transforma a em b.
func Compute(a, b []string) []Edit {
	// prefixo e sufixo iguais saem antes do Myers (o caso comum: poucas linhas mudadas)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []Edit
	for _, l := range a[:pre] {
		out = append(out, Edit{Equal, l})
	}
	out = append(out, myers(a[pre:len(a)-suf], b[pre:len(b)-suf])...)
	for _, l := range a[len(a)-suf:] {
		out = append(out, Edit{Equal, l})
	}
	return out
}

func myers(a, b []string) []Edit {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	max := n + m
	off := max
	v := make([]int, 2*max+2)
	var trace [][]int
	for d := 0; d <= max; d++ {
		cp := make([]int, len(v))
		copy(cp, v)
		trace = append(trace, cp)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, a, b, off)
			}
		}
	}
	return nil
}

func backtrack(trace [][]int, a, b []string, off int) []Edit {
	x, y := len(a), len(b)
	var rev []Edit
	for d := len(trace) - 1; d > 0; d-- {
		v := trace[d]
		k := x - y
		var pk int
		if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := v[off+pk]
		py := px - pk
		for x > px && y > py {
			x--
			y--
			rev = append(rev, Edit{Equal, a[x]})
		}
		if x == px {
			y--
			rev = append(rev, Edit{Insert, b[y]})
		} else {
			x--
			rev = append(rev, Edit{Delete, a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, Edit{Equal, a[x]})
	}
	out := make([]Edit, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

// Unified formata o diff com context linhas de contexto. Vazio = sem diferencas.
func Unified(nameA, nameB, a, b string, context int) string {
	edits := Compute(Lines(a), Lines(b))
	changed := false
	for _, e := range edits {
		if e.Op != Equal {
			changed = true
			break
		}
	}
	if !changed {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", nameA, nameB)
	// linhas de a/b de cada edicao
	type pos struct{ la, lb int }
	ps := make([]pos, len(edits))
	la, lb := 1, 1
	for i, e := range edits {
		ps[i] = pos{la, lb}
		switch e.Op {
		case Equal:
			la++
			lb++
		case Delete:
			la++
		case Insert:
			lb++
		}
	}
	i := 0
	for i < len(edits) {
		if edits[i].Op == Equal {
			i++
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(edits) {
			if edits[end].Op != Equal {
				end++
				continue
			}
			// sequencia de iguais: fecha o bloco se for maior que 2*context
			j := end
			for j < len(edits) && edits[j].Op == Equal {
				j++
			}
			if j == len(edits) || j-end > 2*context {
				end += min(context, j-end)
				break
			}
			end = j
		}
		ca, cb := 0, 0
		for _, e := range edits[start:end] {
			if e.Op != Insert {
				ca++
			}
			if e.Op != Delete {
				cb++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", ps[start].la, ca, ps[start].lb, cb)
		for _, e := range edits[start:end] {
			line := e.Line
			if !strings.HasSuffix(line, "\n") {
				line += "\n\\ sem quebra de linha no fim\n"
			}
			sb.WriteByte(byte(e.Op))
			sb.WriteString(line)
		}
		i = end
	}
	return sb.String()
}
