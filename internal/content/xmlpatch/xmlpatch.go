// Package xmlpatch edita XML preservando o arquivo original byte a byte fora dos trechos
// alterados (spec §13.4): comentarios, ordem de elementos e atributos, espacos, entidades,
// BOM e quebras de linha. encoding/xml nao serve para isso porque reescreve o documento.
//
// O documento e lido como uma sequencia de tokens que cobre todos os bytes; sobre os tokens de
// tag e montada uma arvore de elementos com os offsets de cada parte. As edicoes viram trocas de
// trechos (offset inicial, final, texto novo) aplicadas de uma vez sobre os bytes originais.
package xmlpatch

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Kind e o tipo de um token.
type Kind int

// Tipos de token.
const (
	Text      Kind = iota // texto entre tags (inclui espacos e quebras de linha)
	StartTag              // <a ...>
	EmptyTag              // <a .../>
	EndTag                // </a>
	Comment               // <!-- ... -->
	CData                 // <![CDATA[ ... ]]>
	ProcInst              // <?xml ...?>
	Directive             // <!DOCTYPE ...>
	BOM                   // EF BB BF no inicio
)

// Token e um trecho do arquivo. A concatenacao de todos os tokens reproduz o arquivo exatamente.
type Token struct {
	Kind       Kind
	Start, End int // offsets em bytes
}

// SyntaxError e um erro de leitura com a posicao (linha e coluna contam a partir de 1).
type SyntaxError struct {
	Line, Col int
	Msg       string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("linha %d, coluna %d: %s", e.Line, e.Col, e.Msg)
}

func posErr(src []byte, off int, format string, a ...any) error {
	line, col := 1, 1
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return &SyntaxError{Line: line, Col: col, Msg: fmt.Sprintf(format, a...)}
}

// Tokenize divide o arquivo em tokens que cobrem todos os bytes, sem montar a arvore.
func Tokenize(src []byte) ([]Token, error) {
	var toks []Token
	i := 0
	if bytes.HasPrefix(src, []byte{0xEF, 0xBB, 0xBF}) {
		toks = append(toks, Token{Kind: BOM, Start: 0, End: 3})
		i = 3
	}
	for i < len(src) {
		if src[i] != '<' {
			j := bytes.IndexByte(src[i:], '<')
			if j < 0 {
				j = len(src) - i
			}
			toks = append(toks, Token{Kind: Text, Start: i, End: i + j})
			i += j
			continue
		}
		rest := src[i:]
		var end int
		var kind Kind
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			k := bytes.Index(rest[4:], []byte("-->"))
			if k < 0 {
				return nil, posErr(src, i, "comentario sem fechamento")
			}
			kind, end = Comment, i+4+k+3
		case bytes.HasPrefix(rest, []byte("<![CDATA[")):
			k := bytes.Index(rest[9:], []byte("]]>"))
			if k < 0 {
				return nil, posErr(src, i, "CDATA sem fechamento")
			}
			kind, end = CData, i+9+k+3
		case bytes.HasPrefix(rest, []byte("<?")):
			k := bytes.Index(rest[2:], []byte("?>"))
			if k < 0 {
				return nil, posErr(src, i, "instrucao de processamento sem fechamento")
			}
			kind, end = ProcInst, i+2+k+2
		case bytes.HasPrefix(rest, []byte("<!")):
			k := bytes.IndexByte(rest, '>')
			if k < 0 {
				return nil, posErr(src, i, "diretiva sem fechamento")
			}
			kind, end = Directive, i+k+1
		default:
			k, err := tagEnd(src, i)
			if err != nil {
				return nil, err
			}
			end = k
			switch {
			case len(rest) > 1 && rest[1] == '/':
				kind = EndTag
			case src[end-2] == '/':
				kind = EmptyTag
			default:
				kind = StartTag
			}
		}
		toks = append(toks, Token{Kind: kind, Start: i, End: end})
		i = end
	}
	return toks, nil
}

// tagEnd acha o '>' que fecha a tag iniciada em i, ignorando '>' dentro de aspas.
func tagEnd(src []byte, i int) (int, error) {
	var quote byte
	for j := i + 1; j < len(src); j++ {
		c := src[j]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '<':
			return 0, posErr(src, j, "'<' dentro de uma tag")
		case c == '>':
			return j + 1, nil
		}
	}
	return 0, posErr(src, i, "tag sem '>'")
}

// Attr e um atributo de uma tag, com os offsets do valor (sem as aspas).
type Attr struct {
	Name                 string
	NameStart            int
	ValueStart, ValueEnd int
	Quote                byte
}

// Node e um elemento.
type Node struct {
	Name     string
	Tag      Token // tag de abertura (ou a tag vazia)
	Close    Token // tag de fechamento (zero em tag vazia)
	Attrs    []Attr
	Children []*Node
	Parent   *Node
	// Inner e o trecho entre a abertura e o fechamento (vazio em tag vazia).
	InnerStart, InnerEnd int
	doc                  *Doc
}

// Doc e um documento lido.
type Doc struct {
	Src    []byte
	Tokens []Token
	Root   *Node // primeiro elemento de nivel superior
	Tops   []*Node
	// Newline e a quebra de linha predominante ("\n" ou "\r\n").
	Newline string
}

// Parse le o documento e monta a arvore. Exige tags balanceadas.
func Parse(src []byte) (*Doc, error) {
	toks, err := Tokenize(src)
	if err != nil {
		return nil, err
	}
	d := &Doc{Src: src, Tokens: toks, Newline: "\n"}
	if bytes.Count(src, []byte("\r\n")) > bytes.Count(src, []byte("\n"))/2 {
		d.Newline = "\r\n"
	}
	var stack []*Node
	for _, t := range toks {
		switch t.Kind {
		case StartTag, EmptyTag:
			n, err := d.parseTag(t)
			if err != nil {
				return nil, err
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				n.Parent = p
				p.Children = append(p.Children, n)
			} else {
				d.Tops = append(d.Tops, n)
			}
			if t.Kind == StartTag {
				n.InnerStart = t.End
				stack = append(stack, n)
			} else {
				n.InnerStart, n.InnerEnd = t.End, t.End
			}
		case EndTag:
			name := strings.TrimSpace(string(src[t.Start+2 : t.End-1]))
			if len(stack) == 0 {
				return nil, posErr(src, t.Start, "</%s> sem abertura", name)
			}
			n := stack[len(stack)-1]
			if n.Name != name {
				return nil, posErr(src, t.Start, "</%s> fecha <%s>", name, n.Name)
			}
			n.Close = t
			n.InnerEnd = t.Start
			stack = stack[:len(stack)-1]
		case Text:
			if len(stack) == 0 && len(bytes.TrimSpace(src[t.Start:t.End])) > 0 {
				return nil, posErr(src, t.Start, "texto fora do elemento raiz")
			}
		}
	}
	if len(stack) > 0 {
		n := stack[len(stack)-1]
		return nil, posErr(src, n.Tag.Start, "<%s> sem fechamento", n.Name)
	}
	if len(d.Tops) > 0 {
		d.Root = d.Tops[0]
	}
	return d, nil
}

func isNameByte(c byte) bool {
	return c == '_' || c == ':' || c == '-' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

func (d *Doc) parseTag(t Token) (*Node, error) {
	src := d.Src
	i := t.Start + 1
	end := t.End - 1
	if t.Kind == EmptyTag {
		end--
	}
	j := i
	for j < end && isNameByte(src[j]) {
		j++
	}
	if j == i {
		return nil, posErr(src, t.Start, "tag sem nome")
	}
	n := &Node{Name: string(src[i:j]), Tag: t, doc: d}
	for j < end {
		for j < end && isSpace(src[j]) {
			j++
		}
		if j >= end {
			break
		}
		ns := j
		for j < end && isNameByte(src[j]) {
			j++
		}
		if j == ns {
			return nil, posErr(src, j, "atributo invalido em <%s>", n.Name)
		}
		name := string(src[ns:j])
		for j < end && isSpace(src[j]) {
			j++
		}
		if j >= end || src[j] != '=' {
			return nil, posErr(src, j, "atributo %s sem valor", name)
		}
		j++
		for j < end && isSpace(src[j]) {
			j++
		}
		if j >= end || (src[j] != '"' && src[j] != '\'') {
			return nil, posErr(src, j, "valor do atributo %s sem aspas", name)
		}
		q := src[j]
		k := bytes.IndexByte(src[j+1:end], q)
		if k < 0 {
			return nil, posErr(src, j, "aspas sem fechamento em %s", name)
		}
		n.Attrs = append(n.Attrs, Attr{Name: name, NameStart: ns, ValueStart: j + 1, ValueEnd: j + 1 + k, Quote: q})
		j = j + 1 + k + 1
	}
	return n, nil
}

// Attr devolve o valor (com entidades decodificadas) do atributo.
func (n *Node) Attr(name string) (string, bool) {
	for _, a := range n.Attrs {
		if a.Name == name {
			return Unescape(string(n.doc.Src[a.ValueStart:a.ValueEnd])), true
		}
	}
	return "", false
}

// Text devolve o texto interno (sem filhos) decodificado e sem espacos nas pontas.
func (n *Node) Text() string {
	if len(n.Children) > 0 {
		return ""
	}
	return strings.TrimSpace(Unescape(string(n.doc.Src[n.InnerStart:n.InnerEnd])))
}

// Child devolve o primeiro filho com o nome.
func (n *Node) Child(name string) *Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ChildrenNamed devolve os filhos com o nome.
func (n *Node) ChildrenNamed(name string) []*Node {
	var out []*Node
	for _, c := range n.Children {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Line devolve a linha (a partir de 1) da tag de abertura.
func (n *Node) Line() int { return 1 + bytes.Count(n.doc.Src[:n.Tag.Start], []byte("\n")) }

// Span e o trecho completo do elemento, da abertura ao fim do fechamento.
func (n *Node) Span() (int, int) {
	if n.Tag.Kind == EmptyTag {
		return n.Tag.Start, n.Tag.End
	}
	return n.Tag.Start, n.Close.End
}

// Find percorre a arvore em profundidade e devolve os elementos para os quais fn e verdadeiro.
func (d *Doc) Find(fn func(*Node) bool) []*Node {
	var out []*Node
	var walk func([]*Node)
	walk = func(ns []*Node) {
		for _, n := range ns {
			if fn(n) {
				out = append(out, n)
			}
			walk(n.Children)
		}
	}
	walk(d.Tops)
	return out
}

var unesc = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&")

// Unescape decodifica as entidades basicas e as numericas.
func Unescape(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		i := strings.IndexByte(s, '&')
		if i < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		s = s[i:]
		j := strings.IndexByte(s, ';')
		if j < 0 {
			b.WriteString(s)
			break
		}
		ent := s[:j+1]
		if strings.HasPrefix(ent, "&#") {
			var r rune
			var err error
			if strings.HasPrefix(ent, "&#x") || strings.HasPrefix(ent, "&#X") {
				_, err = fmt.Sscanf(ent[3:j], "%x", &r)
			} else {
				_, err = fmt.Sscanf(ent[2:j], "%d", &r)
			}
			if err == nil && utf8.ValidRune(r) {
				b.WriteRune(r)
				s = s[j+1:]
				continue
			}
		}
		b.WriteString(unesc.Replace(ent))
		s = s[j+1:]
	}
	return b.String()
}

// EscapeAttr codifica um valor de atributo para as aspas dadas.
func EscapeAttr(s string, quote byte) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	s = r.Replace(s)
	if quote == '\'' {
		return strings.ReplaceAll(s, "'", "&apos;")
	}
	return strings.ReplaceAll(s, `"`, "&quot;")
}

// EscapeText codifica texto de elemento.
func EscapeText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
