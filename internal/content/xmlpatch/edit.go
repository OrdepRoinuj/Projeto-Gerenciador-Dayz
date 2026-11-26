package xmlpatch

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrOverlap indica duas edicoes sobre o mesmo trecho.
var ErrOverlap = errors.New("xmlpatch: edicoes sobrepostas")

type patch struct {
	start, end int
	text       string
	seq        int // ordem de chegada, para insercoes no mesmo ponto
}

// Editor acumula edicoes sobre um documento; Apply gera os bytes novos.
// Os nos continuam referindo o documento original ate a proxima leitura.
type Editor struct {
	d       *Doc
	patches []patch
}

// Edit comeca um lote de edicoes.
func (d *Doc) Edit() *Editor { return &Editor{d: d} }

func (e *Editor) add(start, end int, text string) {
	e.patches = append(e.patches, patch{start: start, end: end, text: text, seq: len(e.patches)})
}

// SetAttr troca o valor de um atributo, ou o acrescenta ao fim da tag se nao existir.
func (e *Editor) SetAttr(n *Node, name, value string) {
	for _, a := range n.Attrs {
		if a.Name == name {
			e.add(a.ValueStart, a.ValueEnd, EscapeAttr(value, a.Quote))
			return
		}
	}
	src := e.d.Src
	at := n.Tag.End - 1 // antes de '>'
	if n.Tag.Kind == EmptyTag {
		at = n.Tag.End - 2 // antes de '/>'
		for at > n.Tag.Start && isSpace(src[at-1]) {
			at--
		}
	}
	e.add(at, at, fmt.Sprintf(` %s="%s"`, name, EscapeAttr(value, '"')))
}

// RemoveAttr apaga um atributo (com o espaco que o precede).
func (e *Editor) RemoveAttr(n *Node, name string) {
	src := e.d.Src
	for _, a := range n.Attrs {
		if a.Name == name {
			start := a.NameStart
			for start > n.Tag.Start && isSpace(src[start-1]) {
				start--
			}
			e.add(start, a.ValueEnd+1, "")
			return
		}
	}
}

// SetText troca o conteudo de um elemento por texto (ex.: <nominal>20</nominal>).
// Uma tag vazia vira abertura + fechamento.
func (e *Editor) SetText(n *Node, text string) {
	if n.Tag.Kind == EmptyTag {
		src := e.d.Src
		end := n.Tag.End - 2
		for end > n.Tag.Start && isSpace(src[end-1]) {
			end--
		}
		e.add(n.Tag.Start, n.Tag.End, string(src[n.Tag.Start:end])+">"+EscapeText(text)+"</"+n.Name+">")
		return
	}
	e.add(n.InnerStart, n.InnerEnd, EscapeText(text))
}

// lineStart devolve o inicio da linha de off e se so ha espacos entre ele e off.
func (d *Doc) lineStart(off int) (int, bool) {
	i := off
	for i > 0 && d.Src[i-1] != '\n' {
		if !isSpace(d.Src[i-1]) {
			return off, false
		}
		i--
	}
	return i, true
}

// Indent devolve os espacos antes da tag do elemento na sua linha.
func (d *Doc) Indent(n *Node) string {
	ls, ok := d.lineStart(n.Tag.Start)
	if !ok {
		return ""
	}
	return string(d.Src[ls:n.Tag.Start])
}

// indentUnit descobre o passo de indentacao do documento (tab ou N espacos).
func (d *Doc) indentUnit() string {
	for _, p := range d.Find(func(n *Node) bool { return len(n.Children) > 0 }) {
		pi, ci := d.Indent(p), d.Indent(p.Children[0])
		if strings.HasPrefix(ci, pi) && len(ci) > len(pi) {
			return ci[len(pi):]
		}
	}
	return "    "
}

// Remove apaga o elemento. Se ele ocupa linhas proprias, a linha inteira sai junto.
func (e *Editor) Remove(n *Node) {
	start, end := n.Span()
	src := e.d.Src
	if ls, ok := e.d.lineStart(start); ok {
		j := end
		for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
			j++
		}
		if j < len(src) && src[j] == '\r' {
			j++
		}
		if j < len(src) && src[j] == '\n' {
			start, end = ls, j+1
		}
	}
	e.add(start, end, "")
}

// reindent ajusta as linhas de um fragmento (a partir da segunda) ao recuo dado e troca as
// quebras de linha pela do documento.
func (e *Editor) reindent(fragment, indent string) string {
	fragment = strings.ReplaceAll(strings.TrimRight(fragment, " \t\r\n"), "\r\n", "\n")
	lines := strings.Split(fragment, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = indent + lines[i]
		}
	}
	return strings.Join(lines, e.d.Newline)
}

// InsertAfter coloca um fragmento XML numa linha nova logo depois do elemento, com o mesmo recuo.
func (e *Editor) InsertAfter(ref *Node, fragment string) {
	_, end := ref.Span()
	indent := e.d.Indent(ref)
	e.add(end, end, e.d.Newline+indent+e.reindent(fragment, indent))
}

// InsertBefore coloca um fragmento numa linha nova antes do elemento, com o mesmo recuo.
func (e *Editor) InsertBefore(ref *Node, fragment string) {
	start, _ := ref.Span()
	indent := e.d.Indent(ref)
	if ls, ok := e.d.lineStart(start); ok {
		e.add(ls, ls, indent+e.reindent(fragment, indent)+e.d.Newline)
		return
	}
	e.add(start, start, e.reindent(fragment, indent)+" ")
}

// AppendChild acrescenta um fragmento como ultimo filho do elemento. Com a tag de fechamento
// em linha propria, insere logo antes dela (no recuo do ultimo filho): assim nao colide com a
// remocao do ultimo filho no mesmo lote.
func (e *Editor) AppendChild(parent *Node, fragment string) {
	if n := len(parent.Children); n > 0 {
		last := parent.Children[n-1]
		if parent.Tag.Kind == StartTag {
			if ls, ok := e.d.lineStart(parent.Close.Start); ok {
				if _, lastEnd := last.Span(); lastEnd <= ls {
					indent := e.d.Indent(last)
					e.add(ls, ls, indent+e.reindent(fragment, indent)+e.d.Newline)
					return
				}
			}
		}
		e.InsertAfter(last, fragment)
		return
	}
	indent := e.d.Indent(parent)
	child := indent + e.d.indentUnit()
	body := e.d.Newline + child + e.reindent(fragment, child) + e.d.Newline + indent
	if parent.Tag.Kind == EmptyTag {
		src := e.d.Src
		end := parent.Tag.End - 2
		for end > parent.Tag.Start && isSpace(src[end-1]) {
			end--
		}
		e.add(parent.Tag.Start, parent.Tag.End, string(src[parent.Tag.Start:end])+">"+body+"</"+parent.Name+">")
		return
	}
	// conteudo so com espacos: substitui; senao acrescenta antes do fechamento
	inner := e.d.Src[parent.InnerStart:parent.InnerEnd]
	if len(bytes.TrimSpace(inner)) == 0 {
		e.add(parent.InnerStart, parent.InnerEnd, body)
		return
	}
	e.add(parent.InnerEnd, parent.InnerEnd, body)
}

// Len diz quantas edicoes o lote tem.
func (e *Editor) Len() int { return len(e.patches) }

// Apply aplica as edicoes sobre os bytes originais. Edicoes que se sobrepoem sao recusadas.
func (e *Editor) Apply() ([]byte, error) {
	ps := append([]patch(nil), e.patches...)
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].start != ps[j].start {
			return ps[i].start < ps[j].start
		}
		return ps[i].seq < ps[j].seq
	})
	var out bytes.Buffer
	out.Grow(len(e.d.Src) + 256)
	pos := 0
	for _, p := range ps {
		if p.start < pos {
			return nil, ErrOverlap
		}
		out.Write(e.d.Src[pos:p.start])
		out.WriteString(p.text)
		pos = p.end
	}
	out.Write(e.d.Src[pos:])
	return out.Bytes(), nil
}
