package content

import (
	"context"
	"fmt"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

// TreeNode e um elemento XML para as telas do editor (Eventos, Anexos, Presets, Globais, Clima).
type TreeNode struct {
	Name     string      `json:"name"`
	Attrs    [][2]string `json:"attrs"`
	Text     string      `json:"text,omitempty"` // so em elementos sem filhos
	Line     int         `json:"line"`
	Children []*TreeNode `json:"children,omitempty"`
}

// XMLView e a arvore de um arquivo, com o draft_rev para gravar.
type XMLView struct {
	Path     string    `json:"path"`
	Exists   bool      `json:"exists"`
	InDraft  bool      `json:"in_draft"`
	DraftRev int64     `json:"draft_rev"`
	Root     *TreeNode `json:"root"`
	Error    string    `json:"error,omitempty"`
}

func toTree(n *xmlpatch.Node) *TreeNode {
	t := &TreeNode{Name: n.Name, Line: n.Line(), Attrs: [][2]string{}}
	for _, a := range n.Attrs {
		v, _ := n.Attr(a.Name)
		t.Attrs = append(t.Attrs, [2]string{a.Name, v})
	}
	if len(n.Children) == 0 {
		t.Text = n.Text()
	}
	for _, c := range n.Children {
		t.Children = append(t.Children, toTree(c))
	}
	return t
}

// XMLTree devolve a arvore efetiva (disco com o rascunho por cima) de um arquivo da missao.
func (s *Service) XMLTree(ctx context.Context, id, rel string) (XMLView, error) {
	key, err := CleanRelPath(rel)
	if err != nil {
		return XMLView{}, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return XMLView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return XMLView{}, err
	}
	v := XMLView{Path: key, Exists: fs.exists(key)}
	_, v.InDraft = fs.draft[key]
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		v.DraftRev = d.DraftRev
	}
	if !v.Exists {
		return v, nil
	}
	d := fs.doc(key)
	if d == nil || d.Root == nil {
		v.Error = "arquivo malformado"
		for _, p := range fs.probs {
			if p.Path == key {
				v.Error = p.Message
			}
		}
		return v, nil
	}
	v.Root = toTree(d.Root)
	return v, nil
}

// Step e um passo do seletor: o filho com o nome e, para escolher entre irmaos de mesmo nome,
// o atributo-chave (ex.: name=AKM) ou a posicao entre eles.
type Step struct {
	Name  string `json:"name"`
	Attr  string `json:"attr,omitempty"`
	Value string `json:"value,omitempty"`
	Index *int   `json:"index,omitempty"`
}

// XMLOp e uma operacao sobre o elemento escolhido pelo seletor (a partir da raiz; vazio = raiz).
type XMLOp struct {
	Op    string `json:"op"` // set_attr, remove_attr, set_text, remove, append, insert_after
	Path  []Step `json:"path"`
	Attr  string `json:"attr,omitempty"`
	Value string `json:"value,omitempty"`
	Text  string `json:"text,omitempty"`
	XML   string `json:"xml,omitempty"` // fragmento para append/insert_after
}

func resolve(root *xmlpatch.Node, path []Step) (*xmlpatch.Node, error) {
	n := root
	for i, st := range path {
		var match *xmlpatch.Node
		count := 0
		for _, c := range n.Children {
			if c.Name != st.Name {
				continue
			}
			switch {
			case st.Attr != "":
				if v, _ := c.Attr(st.Attr); strings.EqualFold(v, st.Value) {
					match = c
				}
			case st.Index != nil:
				if count == *st.Index {
					match = c
				}
				count++
			default:
				match = c
			}
			if match != nil {
				break
			}
		}
		if match == nil {
			return nil, cli.WithCode(cli.ExitConflict, fmt.Errorf("%w: passo %d (%s %s=%s) nao existe mais; recarregue", ErrTypeNotFound, i+1, st.Name, st.Attr, st.Value))
		}
		n = match
	}
	return n, nil
}

// ApplyXMLOps aplica operacoes minimas (xmlpatch) a um arquivo e grava no rascunho.
func (s *Service) ApplyXMLOps(ctx context.Context, id, rel string, ops []XMLOp, expectRev int64, by string) (int64, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, err
	}
	defer leave()

	key, err := CleanRelPath(rel)
	if err != nil {
		return 0, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return 0, err
	}
	d := fs.doc(key)
	if d == nil || d.Root == nil {
		return 0, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", key)
	}
	e := d.Edit()
	for _, op := range ops {
		n, err := resolve(d.Root, op.Path)
		if err != nil {
			return 0, err
		}
		switch op.Op {
		case "set_attr":
			if op.Attr == "" {
				return 0, cli.Codef(cli.ExitUsage, "set_attr sem atributo")
			}
			e.SetAttr(n, op.Attr, op.Value)
		case "remove_attr":
			e.RemoveAttr(n, op.Attr)
		case "set_text":
			if len(n.Children) > 0 {
				return 0, cli.Codef(cli.ExitUsage, "<%s> tem filhos; set_text recusado", n.Name)
			}
			e.SetText(n, op.Text)
		case "remove":
			if n == d.Root {
				return 0, cli.Codef(cli.ExitUsage, "a raiz nao pode ser removida")
			}
			e.Remove(n)
		case "append", "insert_after":
			if _, err := xmlpatch.Parse([]byte(op.XML)); err != nil {
				return 0, cli.Codef(cli.ExitUsage, "fragmento XML invalido: %v", err)
			}
			if op.Op == "append" {
				e.AppendChild(n, op.XML)
			} else {
				e.InsertAfter(n, op.XML)
			}
		default:
			return 0, cli.Codef(cli.ExitUsage, "operacao %q desconhecida", op.Op)
		}
	}
	out, err := e.Apply()
	if err != nil {
		return 0, cli.WithCode(cli.ExitUsage, err)
	}
	return s.Save(ctx, id, key, out, expectRev, by)
}
