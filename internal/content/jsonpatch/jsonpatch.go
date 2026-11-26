// Package jsonpatch edita JSON preservando o arquivo original fora dos trechos alterados (spec
// §13.4): ordem das chaves, chaves desconhecidas, indentacao (inclusive tab e espaco misturados),
// quebras de linha e a grafia dos numeros ("1.0" continua "1.0"). encoding/json sobre mapas
// embaralha as chaves e reformata tudo, por isso nao e usado para reescrever arquivos.
//
// Comentarios // e /* */ sao aceitos e preservados como espaco: alguns arquivos de mods os usam.
package jsonpatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Kind e o tipo de um valor.
type Kind int

// Tipos de valor.
const (
	Null Kind = iota
	Bool
	Number
	String
	Array
	Object
)

// Member e um par chave/valor de um objeto.
type Member struct {
	Key              string
	KeyStart, KeyEnd int // offsets da chave com as aspas
	Value            *Value
}

// Value e um valor JSON com o trecho que ocupa no arquivo.
type Value struct {
	Kind       Kind
	Start, End int
	Members    []Member // Object
	Items      []*Value // Array
	Parent     *Value
	doc        *Doc
}

// Doc e um documento lido.
type Doc struct {
	Src     []byte
	Root    *Value
	Newline string
}

// SyntaxError e um erro de leitura com linha e coluna (a partir de 1).
type SyntaxError struct {
	Line, Col int
	Msg       string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("linha %d, coluna %d: %s", e.Line, e.Col, e.Msg)
}

type parser struct {
	src []byte
	i   int
	doc *Doc
}

func (p *parser) fail(format string, a ...any) error {
	line, col := 1, 1
	for j := 0; j < p.i && j < len(p.src); j++ {
		if p.src[j] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return &SyntaxError{Line: line, Col: col, Msg: fmt.Sprintf(format, a...)}
}

// Parse le o documento.
func Parse(src []byte) (*Doc, error) {
	d := &Doc{Src: src, Newline: "\n"}
	if bytes.Count(src, []byte("\r\n")) > bytes.Count(src, []byte("\n"))/2 {
		d.Newline = "\r\n"
	}
	p := &parser{src: src, doc: d}
	if bytes.HasPrefix(src, []byte{0xEF, 0xBB, 0xBF}) {
		p.i = 3
	}
	if err := p.space(); err != nil {
		return nil, err
	}
	v, err := p.value(nil)
	if err != nil {
		return nil, err
	}
	if err := p.space(); err != nil {
		return nil, err
	}
	if p.i != len(src) {
		return nil, p.fail("conteudo depois do valor raiz")
	}
	d.Root = v
	return d, nil
}

func (p *parser) space() error {
	for p.i < len(p.src) {
		c := p.src[p.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			p.i++
		case c == '/' && p.i+1 < len(p.src) && p.src[p.i+1] == '/':
			k := bytes.IndexByte(p.src[p.i:], '\n')
			if k < 0 {
				p.i = len(p.src)
			} else {
				p.i += k + 1
			}
		case c == '/' && p.i+1 < len(p.src) && p.src[p.i+1] == '*':
			k := bytes.Index(p.src[p.i+2:], []byte("*/"))
			if k < 0 {
				return p.fail("comentario /* sem fechamento")
			}
			p.i += 2 + k + 2
		default:
			return nil
		}
	}
	return nil
}

func (p *parser) value(parent *Value) (*Value, error) {
	if p.i >= len(p.src) {
		return nil, p.fail("valor esperado")
	}
	v := &Value{Start: p.i, Parent: parent, doc: p.doc}
	switch c := p.src[p.i]; {
	case c == '{':
		v.Kind = Object
		p.i++
		if err := p.space(); err != nil {
			return nil, err
		}
		if p.i < len(p.src) && p.src[p.i] == '}' {
			p.i++
			break
		}
		for {
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.i >= len(p.src) || p.src[p.i] != '"' {
				return nil, p.fail("chave entre aspas esperada")
			}
			ks := p.i
			if err := p.str(); err != nil {
				return nil, err
			}
			key, err := strconv.Unquote(string(p.src[ks:p.i]))
			if err != nil {
				var s string
				if json.Unmarshal(p.src[ks:p.i], &s) != nil {
					return nil, p.fail("chave invalida")
				}
				key = s
			}
			ke := p.i
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.i >= len(p.src) || p.src[p.i] != ':' {
				return nil, p.fail("':' esperado depois da chave %q", key)
			}
			p.i++
			if err := p.space(); err != nil {
				return nil, err
			}
			mv, err := p.value(v)
			if err != nil {
				return nil, err
			}
			v.Members = append(v.Members, Member{Key: key, KeyStart: ks, KeyEnd: ke, Value: mv})
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.i < len(p.src) && p.src[p.i] == ',' {
				p.i++
				continue
			}
			if p.i < len(p.src) && p.src[p.i] == '}' {
				p.i++
				break
			}
			return nil, p.fail("',' ou '}' esperado")
		}
	case c == '[':
		v.Kind = Array
		p.i++
		if err := p.space(); err != nil {
			return nil, err
		}
		if p.i < len(p.src) && p.src[p.i] == ']' {
			p.i++
			break
		}
		for {
			if err := p.space(); err != nil {
				return nil, err
			}
			it, err := p.value(v)
			if err != nil {
				return nil, err
			}
			v.Items = append(v.Items, it)
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.i < len(p.src) && p.src[p.i] == ',' {
				p.i++
				continue
			}
			if p.i < len(p.src) && p.src[p.i] == ']' {
				p.i++
				break
			}
			return nil, p.fail("',' ou ']' esperado")
		}
	case c == '"':
		v.Kind = String
		if err := p.str(); err != nil {
			return nil, err
		}
	case c == 't' && bytes.HasPrefix(p.src[p.i:], []byte("true")), c == 'f' && bytes.HasPrefix(p.src[p.i:], []byte("false")):
		v.Kind = Bool
		if c == 't' {
			p.i += 4
		} else {
			p.i += 5
		}
	case c == 'n' && bytes.HasPrefix(p.src[p.i:], []byte("null")):
		v.Kind = Null
		p.i += 4
	case c == '-' || (c >= '0' && c <= '9'):
		v.Kind = Number
		j := p.i + 1
		for j < len(p.src) && strings.IndexByte("0123456789.eE+-", p.src[j]) >= 0 {
			j++
		}
		if _, err := strconv.ParseFloat(string(p.src[p.i:j]), 64); err != nil {
			return nil, p.fail("numero invalido %q", p.src[p.i:j])
		}
		p.i = j
	default:
		return nil, p.fail("valor inesperado %q", c)
	}
	v.End = p.i
	return v, nil
}

func (p *parser) str() error {
	for j := p.i + 1; j < len(p.src); j++ {
		switch p.src[j] {
		case '\\':
			j++
		case '"':
			p.i = j + 1
			return nil
		case '\n':
			return p.fail("quebra de linha dentro de texto")
		}
	}
	return p.fail("texto sem aspas de fechamento")
}

// Raw devolve o texto original do valor.
func (v *Value) Raw() string { return string(v.doc.Src[v.Start:v.End]) }

// Str devolve o texto decodificado de um String.
func (v *Value) Str() string {
	var s string
	_ = json.Unmarshal(v.doc.Src[v.Start:v.End], &s)
	return s
}

// Float devolve um Number como float64.
func (v *Value) Float() float64 {
	f, _ := strconv.ParseFloat(v.Raw(), 64)
	return f
}

// Bool devolve um Bool.
func (v *Value) Bool() bool { return v.Raw() == "true" }

// Get devolve o membro de um objeto.
func (v *Value) Get(key string) *Value {
	if v == nil || v.Kind != Object {
		return nil
	}
	for _, m := range v.Members {
		if m.Key == key {
			return m.Value
		}
	}
	return nil
}

// At segue um caminho de chaves (objetos) e indices em texto (arrays): At("PlayerData", "StaminaData").
func (d *Doc) At(path ...string) *Value {
	v := d.Root
	for _, k := range path {
		if v == nil {
			return nil
		}
		if v.Kind == Array {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(v.Items) {
				return nil
			}
			v = v.Items[i]
			continue
		}
		v = v.Get(k)
	}
	return v
}

// ---------------- edicao ----------------

// ErrOverlap indica duas edicoes sobre o mesmo trecho.
var ErrOverlap = errors.New("jsonpatch: edicoes sobrepostas")

type patch struct {
	start, end int
	text       string
	seq        int
}

// Editor acumula edicoes; Apply gera os bytes novos.
type Editor struct {
	d       *Doc
	patches []patch
}

// Edit comeca um lote de edicoes.
func (d *Doc) Edit() *Editor { return &Editor{d: d} }

func (e *Editor) add(start, end int, text string) {
	e.patches = append(e.patches, patch{start: start, end: end, text: text, seq: len(e.patches)})
}

// Marshal codifica um valor Go em JSON compacto (para valores novos).
func Marshal(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// SetRaw troca o valor pelo JSON dado (que deve ser valido).
func (e *Editor) SetRaw(v *Value, raw string) error {
	if _, err := Parse([]byte(raw)); err != nil {
		return fmt.Errorf("jsonpatch: valor novo invalido: %w", err)
	}
	e.add(v.Start, v.End, raw)
	return nil
}

// Set troca o valor por um valor Go codificado. Numeros podem vir como json.Number para manter a
// grafia (ex.: "1.0").
func (e *Editor) Set(v *Value, val any) error {
	raw, err := Marshal(val)
	if err != nil {
		return err
	}
	e.add(v.Start, v.End, raw)
	return nil
}

func (d *Doc) lineIndent(off int) (string, bool) {
	i := off
	for i > 0 && d.Src[i-1] != '\n' {
		c := d.Src[i-1]
		if c != ' ' && c != '\t' {
			return "", false
		}
		i--
	}
	return string(d.Src[i:off]), true
}

func (d *Doc) indentUnit() string {
	var unit string
	var walk func(v *Value) bool
	walk = func(v *Value) bool {
		if v.Kind == Object && len(v.Members) > 0 {
			pi, ok1 := d.lineIndent(v.Start)
			ci, ok2 := d.lineIndent(v.Members[0].KeyStart)
			if !ok1 {
				// "{" na mesma linha da chave do pai: usa o recuo da linha da chave
				pi = d.lineOf(v.Start)
				ok1 = true
			}
			if ok1 && ok2 && strings.HasPrefix(ci, pi) && len(ci) > len(pi) {
				unit = ci[len(pi):]
				return true
			}
		}
		for _, m := range v.Members {
			if walk(m.Value) {
				return true
			}
		}
		for _, it := range v.Items {
			if walk(it) {
				return true
			}
		}
		return false
	}
	if d.Root != nil && walk(d.Root) {
		return unit
	}
	return "    "
}

// lineOf devolve o recuo da linha onde off esta.
func (d *Doc) lineOf(off int) string {
	i := off
	for i > 0 && d.Src[i-1] != '\n' {
		i--
	}
	j := i
	for j < len(d.Src) && (d.Src[j] == ' ' || d.Src[j] == '\t') {
		j++
	}
	return string(d.Src[i:j])
}

func (e *Editor) reindent(raw, indent string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = indent + lines[i]
		}
	}
	return strings.Join(lines, e.d.Newline)
}

// AddMember acrescenta key: raw ao fim do objeto, no recuo dos outros membros.
func (e *Editor) AddMember(obj *Value, key, raw string) error {
	if obj.Kind != Object {
		return errors.New("jsonpatch: AddMember exige objeto")
	}
	if obj.Get(key) != nil {
		return fmt.Errorf("jsonpatch: chave %q ja existe", key)
	}
	if _, err := Parse([]byte(raw)); err != nil {
		return fmt.Errorf("jsonpatch: valor novo invalido: %w", err)
	}
	k, _ := Marshal(key)
	if n := len(obj.Members); n > 0 {
		last := obj.Members[n-1]
		indent, ok := e.d.lineIndent(last.KeyStart)
		if !ok { // objeto numa linha so: {"a": 1}
			e.add(last.Value.End, last.Value.End, ", "+k+": "+raw)
			return nil
		}
		e.add(last.Value.End, last.Value.End, ","+e.d.Newline+indent+k+": "+e.reindent(raw, indent))
		return nil
	}
	base := e.d.lineOf(obj.Start)
	child := base + e.d.indentUnit()
	e.add(obj.Start+1, obj.End-1, e.d.Newline+child+k+": "+e.reindent(raw, child)+e.d.Newline+base)
	return nil
}

// RemoveMember apaga o membro (a linha dele, se estiver numa linha propria) e acerta a virgula.
func (e *Editor) RemoveMember(obj *Value, key string) error {
	idx := -1
	for i, m := range obj.Members {
		if m.Key == key {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("jsonpatch: chave %q nao existe", key)
	}
	m := obj.Members[idx]
	src := e.d.Src
	if idx < len(obj.Members)-1 {
		// do inicio da chave ate o inicio da proxima chave (leva a virgula e o espaco)
		start := m.KeyStart
		if _, ok := e.d.lineIndent(start); ok {
			for start > 0 && src[start-1] != '\n' {
				start--
			}
			next := obj.Members[idx+1].KeyStart
			for next > 0 && src[next-1] != '\n' {
				next--
			}
			e.add(start, next, "")
			return nil
		}
		e.add(start, obj.Members[idx+1].KeyStart, "")
		return nil
	}
	if idx == 0 { // unico membro
		e.add(obj.Start+1, obj.End-1, "")
		return nil
	}
	// ultimo membro: do fim do valor anterior ate o fim deste (leva a virgula de antes)
	e.add(obj.Members[idx-1].Value.End, m.Value.End, "")
	return nil
}

// Append acrescenta um item ao fim do array.
func (e *Editor) Append(arr *Value, raw string) error {
	if arr.Kind != Array {
		return errors.New("jsonpatch: Append exige array")
	}
	if _, err := Parse([]byte(raw)); err != nil {
		return fmt.Errorf("jsonpatch: valor novo invalido: %w", err)
	}
	if n := len(arr.Items); n > 0 {
		last := arr.Items[n-1]
		if indent, ok := e.d.lineIndent(last.Start); ok {
			e.add(last.End, last.End, ","+e.d.Newline+indent+e.reindent(raw, indent))
		} else {
			e.add(last.End, last.End, ", "+raw)
		}
		return nil
	}
	e.add(arr.Start+1, arr.End-1, raw)
	return nil
}

// Len diz quantas edicoes o lote tem.
func (e *Editor) Len() int { return len(e.patches) }

// Apply aplica as edicoes; o resultado e validado de novo.
func (e *Editor) Apply() ([]byte, error) {
	ps := append([]patch(nil), e.patches...)
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].start != ps[j].start {
			return ps[i].start < ps[j].start
		}
		return ps[i].seq < ps[j].seq
	})
	var out bytes.Buffer
	out.Grow(len(e.d.Src) + 128)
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
	if len(ps) > 0 {
		if _, err := Parse(out.Bytes()); err != nil {
			return nil, fmt.Errorf("jsonpatch: resultado invalido: %w", err)
		}
	}
	return out.Bytes(), nil
}
