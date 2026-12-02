package content

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

// Campos numericos de um <type> editaveis pela tela Loot.
var typeNumbers = []string{"nominal", "lifetime", "restock", "min", "quantmin", "quantmax", "cost"}

// TypeRow e um <type> na tela Loot.
type TypeRow struct {
	File     string            `json:"file"`
	Name     string            `json:"name"`
	Line     int               `json:"line"`
	Numbers  map[string]*int   `json:"numbers"`  // nominal, lifetime, restock, min, quantmin, quantmax, cost
	Flags    map[string]string `json:"flags"`    // count_in_cargo, count_in_map, ...
	Category string            `json:"category"` // vazio = sem categoria
	Usage    []string          `json:"usage"`    // nomes; grupos aparecem como "user:<nome>"
	Value    []string          `json:"value"`
	Tag      []string          `json:"tag"`
}

// TypesFile e um arquivo de tipos da missao.
type TypesFile struct {
	Path    string `json:"path"`
	InDraft bool   `json:"in_draft"`
	Count   int    `json:"count"`
	Error   string `json:"error,omitempty"` // malformado
}

// TypesView e a resposta da tela Loot.
type TypesView struct {
	DraftRev int64       `json:"draft_rev"`
	Files    []TypesFile `json:"files"`
	Types    []TypeRow   `json:"types"`
}

func listOf(t *xmlpatch.Node, elem string) []string {
	out := []string{}
	for _, n := range t.ChildrenNamed(elem) {
		if v, ok := n.Attr("name"); ok {
			out = append(out, v)
		} else if v, ok := n.Attr("user"); ok {
			out = append(out, "user:"+v)
		}
	}
	return out
}

func rowOf(file string, t *xmlpatch.Node) TypeRow {
	name, _ := t.Attr("name")
	r := TypeRow{File: file, Name: name, Line: t.Line(), Numbers: map[string]*int{}, Flags: map[string]string{},
		Usage: listOf(t, "usage"), Value: listOf(t, "value"), Tag: listOf(t, "tag")}
	for _, f := range typeNumbers {
		if c := t.Child(f); c != nil {
			if v, err := strconv.Atoi(c.Text()); err == nil {
				r.Numbers[f] = &v
			}
		}
	}
	if fl := t.Child("flags"); fl != nil {
		for _, a := range fl.Attrs {
			v, _ := fl.Attr(a.Name)
			r.Flags[a.Name] = v
		}
	}
	if c := t.Child("category"); c != nil {
		r.Category, _ = c.Attr("name")
	}
	return r
}

// Types lista os <type> de todos os arquivos de tipos (disco com o rascunho por cima).
func (s *Service) Types(ctx context.Context, id string) (TypesView, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return TypesView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return TypesView{}, err
	}
	out := TypesView{Files: []TypesFile{}, Types: []TypeRow{}}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}
	for _, tf := range fs.typesFiles() {
		k := fs.key(tf)
		_, inDraft := fs.draft[k]
		f := TypesFile{Path: k, InDraft: inDraft}
		d := fs.doc(tf)
		if d == nil || d.Root == nil {
			if fs.bad[k] {
				f.Error = "arquivo malformado"
			} else if !fs.exists(tf) {
				f.Error = "arquivo inexistente"
			}
			out.Files = append(out.Files, f)
			continue
		}
		for _, t := range d.Root.ChildrenNamed("type") {
			out.Types = append(out.Types, rowOf(k, t))
			f.Count++
		}
		out.Files = append(out.Files, f)
	}
	return out, nil
}

// TypeChange e uma alteracao num <type>. Campos nulos ficam como estao.
type TypeChange struct {
	File     string            `json:"file"`
	Name     string            `json:"name"`
	Delete   bool              `json:"delete,omitempty"`
	Numbers  map[string]*int   `json:"numbers,omitempty"` // valor nil remove o campo
	Flags    map[string]string `json:"flags,omitempty"`
	Category *string           `json:"category,omitempty"` // "" remove
	Usage    *[]string         `json:"usage,omitempty"`    // substitui a lista inteira
	Value    *[]string         `json:"value,omitempty"`
	Tag      *[]string         `json:"tag,omitempty"`
}

func listElem(elem, v string) string {
	if u, ok := strings.CutPrefix(v, "user:"); ok {
		return fmt.Sprintf(`<%s user="%s"/>`, elem, xmlpatch.EscapeAttr(u, '"'))
	}
	return fmt.Sprintf(`<%s name="%s"/>`, elem, xmlpatch.EscapeAttr(v, '"'))
}

func applyTypeChange(e *xmlpatch.Editor, t *xmlpatch.Node, c TypeChange) error {
	if c.Delete {
		e.Remove(t)
		return nil
	}
	for _, f := range sortedKeys(c.Numbers) {
		if !contains(typeNumbers, f) {
			return cli.Codef(cli.ExitUsage, "campo %q nao e editavel", f)
		}
		v := c.Numbers[f]
		n := t.Child(f)
		switch {
		case v == nil && n != nil:
			e.Remove(n)
		case v != nil && n != nil:
			e.SetText(n, strconv.Itoa(*v))
		case v != nil:
			e.AppendChild(t, fmt.Sprintf("<%s>%d</%s>", f, *v, f))
		}
	}
	if len(c.Flags) > 0 {
		fl := t.Child("flags")
		if fl == nil {
			var attrs []string
			for _, k := range sortedKeys(c.Flags) {
				attrs = append(attrs, fmt.Sprintf(`%s="%s"`, k, xmlpatch.EscapeAttr(c.Flags[k], '"')))
			}
			e.AppendChild(t, "<flags "+strings.Join(attrs, " ")+"/>")
		} else {
			for _, k := range sortedKeys(c.Flags) {
				e.SetAttr(fl, k, c.Flags[k])
			}
		}
	}
	if c.Category != nil {
		cat := t.Child("category")
		switch {
		case *c.Category == "" && cat != nil:
			e.Remove(cat)
		case *c.Category != "" && cat != nil:
			e.SetAttr(cat, "name", *c.Category)
		case *c.Category != "":
			e.AppendChild(t, listElem("category", *c.Category))
		}
	}
	for _, l := range []struct {
		elem string
		vals *[]string
	}{{"usage", c.Usage}, {"value", c.Value}, {"tag", c.Tag}} {
		if l.vals == nil {
			continue
		}
		for _, n := range t.ChildrenNamed(l.elem) {
			e.Remove(n)
		}
		for _, v := range *l.vals {
			if v = strings.TrimSpace(v); v != "" {
				e.AppendChild(t, listElem(l.elem, v))
			}
		}
	}
	return nil
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ErrTypeNotFound: o <type> nao existe no arquivo (recarregue).
var ErrTypeNotFound = errors.New("content: tipo nao encontrado")

// PatchTypes aplica alteracoes de tipos ao rascunho com edicoes minimas (xmlpatch): so os trechos
// alterados mudam; o resto do arquivo fica byte a byte igual.
func (s *Service) PatchTypes(ctx context.Context, id string, changes []TypeChange, expectRev int64, by string) (int64, []string, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, nil, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return 0, nil, err
	}
	byFile := map[string][]TypeChange{}
	for _, c := range changes {
		k, err := CleanRelPath(c.File)
		if err != nil {
			return 0, nil, err
		}
		byFile[k] = append(byFile[k], c)
	}
	files := sortedKeys(byFile)
	rev := expectRev
	for _, f := range files {
		d := fs.doc(f)
		if d == nil || d.Root == nil {
			return 0, nil, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", f)
		}
		e := d.Edit()
		for _, c := range byFile[f] {
			var node *xmlpatch.Node
			for _, t := range d.Root.ChildrenNamed("type") {
				if n, _ := t.Attr("name"); strings.EqualFold(n, c.Name) {
					node = t
					break
				}
			}
			if node == nil {
				return 0, nil, cli.WithCode(cli.ExitConflict, fmt.Errorf("%w: %s em %s", ErrTypeNotFound, c.Name, f))
			}
			if err := applyTypeChange(e, node, c); err != nil {
				return 0, nil, err
			}
		}
		out, err := e.Apply()
		if err != nil {
			return 0, nil, err
		}
		if rev, err = s.Save(ctx, id, f, out, rev, by); err != nil {
			return 0, nil, err
		}
	}
	return rev, files, nil
}
