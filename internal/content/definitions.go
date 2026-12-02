package content

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

// Tipos de definicao suportados em cfglimitsdefinition.xml e cfglimitsdefinitionuser.xml.
const (
	DefKindCategory  = "category"
	DefKindUsage     = "usage"
	DefKindValue     = "value"
	DefKindTag       = "tag"
	DefKindUserUsage = "user_usage"
	DefKindUserValue = "user_value"
)

// ErrDefinitionInUse indica tentativa de excluir uma definicao com referencias ativas sem confirmacao.
var ErrDefinitionInUse = errors.New("content: definicao possui referencias ativas")

var defNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type defKindMeta struct {
	kind       string
	isUser     bool
	file       string
	listElem   string // categories, usageflags, valueflags, tags
	childElem  string // category, usage, value, tag (ou user em cfglimitsdefinitionuser.xml)
	memberElem string // para user_usage/user_value: usage ou value
	typeElem   string // elemento dentro de <type>: category, usage, value, tag
	typeAttr   string // atributo dentro de <type>: name ou user
}

func resolveDefKind(raw string) (defKindMeta, error) {
	switch lower(strings.TrimSpace(raw)) {
	case "category", "categories":
		return defKindMeta{kind: DefKindCategory, file: limitsFile, listElem: "categories", childElem: "category", typeElem: "category", typeAttr: "name"}, nil
	case "usage", "usages", "usageflags":
		return defKindMeta{kind: DefKindUsage, file: limitsFile, listElem: "usageflags", childElem: "usage", typeElem: "usage", typeAttr: "name"}, nil
	case "value", "values", "valueflags":
		return defKindMeta{kind: DefKindValue, file: limitsFile, listElem: "valueflags", childElem: "value", typeElem: "value", typeAttr: "name"}, nil
	case "tag", "tags":
		return defKindMeta{kind: DefKindTag, file: limitsFile, listElem: "tags", childElem: "tag", typeElem: "tag", typeAttr: "name"}, nil
	case "user_usage", "user_usages":
		return defKindMeta{kind: DefKindUserUsage, isUser: true, file: limitsUserFile, listElem: "usageflags", childElem: "user", memberElem: "usage", typeElem: "usage", typeAttr: "user"}, nil
	case "user_value", "user_values":
		return defKindMeta{kind: DefKindUserValue, isUser: true, file: limitsUserFile, listElem: "valueflags", childElem: "user", memberElem: "value", typeElem: "value", typeAttr: "user"}, nil
	default:
		return defKindMeta{}, cli.Codef(cli.ExitUsage, "tipo de definicao invalido: %q", raw)
	}
}

func checkDefName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !defNameRe.MatchString(name) {
		return "", cli.Codef(cli.ExitUsage, "nome de definicao invalido %q (use 1..64 caracteres alfanumericos, '_', '-' ou '.')", name)
	}
	return name, nil
}

// UserDefGroup e um grupo <user name="..."> de cfglimitsdefinitionuser.xml.
type UserDefGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Line    int      `json:"line,omitempty"`
}

// DefinitionsView e a visao efetiva (disco + rascunho) de cfglimitsdefinition*.xml.
type DefinitionsView struct {
	DraftRev      int64          `json:"draft_rev"`
	HasLimitsFile bool           `json:"has_limits_file"`
	HasUserFile   bool           `json:"has_user_file"`
	LimitsInDraft bool           `json:"limits_in_draft"`
	UserInDraft   bool           `json:"user_in_draft"`
	Categories    []string       `json:"categories"`
	Usages        []string       `json:"usages"`
	Values        []string       `json:"values"`
	Tags          []string       `json:"tags"`
	UserUsages    []UserDefGroup `json:"user_usages"`
	UserValues    []UserDefGroup `json:"user_values"`
	Warnings      []string       `json:"warnings"`
}

// DefinitionUsage descreve uma ocorrencia de uma definicao na missao.
type DefinitionUsage struct {
	File    string `json:"file"`
	Context string `json:"context"` // classname do <type>, "user:<grupo>" ou nome do <group> em mapgroupproto.xml
	Line    int    `json:"line,omitempty"`
	Kind    string `json:"kind"` // "type", "user_group", "mapgroupproto"
}

// DefinitionUsages e o resultado de Find Usages em toda a missao efetiva.
type DefinitionUsages struct {
	Kind   string            `json:"kind"`
	Name   string            `json:"name"`
	Total  int               `json:"total"`
	ByFile map[string]int    `json:"by_file"`
	Usages []DefinitionUsage `json:"usages"`
}

// DefinitionMutationResult e a resposta de Add, Rename e Delete no rascunho.
type DefinitionMutationResult struct {
	DraftRev      int64    `json:"draft_rev"`
	Files         []string `json:"files"`
	UpdatedUsages int      `json:"updated_usages,omitempty"`
	RemovedUsages int      `json:"removed_usages,omitempty"`
}

// AddDefinitionRequest adiciona um valor em cfglimitsdefinition.xml ou grupo/membros em cfglimitsdefinitionuser.xml.
type AddDefinitionRequest struct {
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Members  []string `json:"members,omitempty"`
	DraftRev int64    `json:"draft_rev"`
}

// RenameDefinitionRequest renomeia uma definicao e opcionalmente propaga o rename no rascunho.
type RenameDefinitionRequest struct {
	Kind         string `json:"kind"`
	OldName      string `json:"old_name"`
	NewName      string `json:"new_name"`
	UpdateUsages bool   `json:"update_usages"`
	DraftRev     int64  `json:"draft_rev"`
}

// DeleteDefinitionRequest remove uma definicao (exigindo force ou remove_usages se houver usos).
type DeleteDefinitionRequest struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Force        bool   `json:"force,omitempty"`
	RemoveUsages bool   `json:"remove_usages,omitempty"`
	DraftRev     int64  `json:"draft_rev"`
}

// Definitions le cfglimitsdefinition.xml e cfglimitsdefinitionuser.xml do estado efetivo (disco + rascunho).
func (s *Service) Definitions(ctx context.Context, id string) (DefinitionsView, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return DefinitionsView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DefinitionsView{}, err
	}
	out := DefinitionsView{
		Categories: []string{},
		Usages:     []string{},
		Values:     []string{},
		Tags:       []string{},
		UserUsages: []UserDefGroup{},
		UserValues: []UserDefGroup{},
		Warnings:   []string{},
	}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}
	_, out.LimitsInDraft = fs.draft[fs.key(limitsFile)]
	_, out.UserInDraft = fs.draft[fs.key(limitsUserFile)]

	collectNames := func(parent *xmlpatch.Node, child string) []string {
		res := []string{}
		if parent == nil {
			return res
		}
		for _, n := range parent.ChildrenNamed(child) {
			if v, ok := n.Attr("name"); ok && strings.TrimSpace(v) != "" {
				res = append(res, v)
			}
		}
		return res
	}
	if d := fs.doc(limitsFile); d != nil && d.Root != nil {
		out.HasLimitsFile = true
		out.Categories = collectNames(d.Root.Child("categories"), "category")
		out.Usages = collectNames(d.Root.Child("usageflags"), "usage")
		out.Values = collectNames(d.Root.Child("valueflags"), "value")
		out.Tags = collectNames(d.Root.Child("tags"), "tag")
	} else if fs.bad[fs.key(limitsFile)] {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s esta malformado", limitsFile))
	} else {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s nao encontrado na missao", limitsFile))
	}

	collectGroups := func(parent *xmlpatch.Node, memberElem string) []UserDefGroup {
		res := []UserDefGroup{}
		if parent == nil {
			return res
		}
		for _, grp := range parent.ChildrenNamed("user") {
			gname, _ := grp.Attr("name")
			if strings.TrimSpace(gname) == "" {
				continue
			}
			members := []string{}
			for _, m := range grp.ChildrenNamed(memberElem) {
				if v, ok := m.Attr("name"); ok && strings.TrimSpace(v) != "" {
					members = append(members, v)
				}
			}
			res = append(res, UserDefGroup{Name: gname, Members: members, Line: grp.Line()})
		}
		return res
	}
	if u := fs.doc(limitsUserFile); u != nil && u.Root != nil {
		out.HasUserFile = true
		out.UserUsages = collectGroups(u.Root.Child("usageflags"), "usage")
		out.UserValues = collectGroups(u.Root.Child("valueflags"), "value")
	} else if fs.bad[fs.key(limitsUserFile)] {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s esta malformado", limitsUserFile))
	}

	return out, nil
}

// FindDefinitionUsages busca todas as referencias a uma definicao em toda a missao efetiva:
// arquivos de types (db/types.xml + <ce>), cfglimitsdefinitionuser.xml e mapgroupproto.xml.
func (s *Service) FindDefinitionUsages(ctx context.Context, id, kind, name string) (DefinitionUsages, error) {
	meta, err := resolveDefKind(kind)
	if err != nil {
		return DefinitionUsages{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return DefinitionUsages{}, cli.Codef(cli.ExitUsage, "informe o nome da definicao")
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return DefinitionUsages{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DefinitionUsages{}, err
	}
	return fs.findDefinitionUsages(ctx, meta, name)
}

func (fs *fileSet) findDefinitionUsages(ctx context.Context, meta defKindMeta, name string) (DefinitionUsages, error) {
	out := DefinitionUsages{
		Kind:   meta.kind,
		Name:   name,
		ByFile: map[string]int{},
		Usages: []DefinitionUsage{},
	}
	addUsage := func(u DefinitionUsage) {
		out.Usages = append(out.Usages, u)
		out.ByFile[u.File]++
		out.Total++
	}

	// 1. Todos os arquivos de types resolvidos via CE (db/types.xml + <ce folder>)
	for _, tf := range fs.ceFiles("types") {
		d := fs.doc(tf)
		if d == nil || d.Root == nil {
			continue
		}
		k := fs.key(tf)
		for _, t := range d.Root.ChildrenNamed("type") {
			tname, _ := t.Attr("name")
			for _, n := range t.ChildrenNamed(meta.typeElem) {
				if v, ok := n.Attr(meta.typeAttr); ok && strings.EqualFold(strings.TrimSpace(v), name) {
					addUsage(DefinitionUsage{File: k, Context: tname, Line: n.Line(), Kind: "type"})
				}
			}
		}
	}

	// 2. cfglimitsdefinitionuser.xml (referencias a usage/value dentro de grupos <user>)
	if !meta.isUser && (meta.kind == DefKindUsage || meta.kind == DefKindValue) {
		if u := fs.doc(limitsUserFile); u != nil && u.Root != nil {
			if parent := u.Root.Child(meta.listElem); parent != nil {
				uk := fs.key(limitsUserFile)
				for _, grp := range parent.ChildrenNamed("user") {
					gname, _ := grp.Attr("name")
					for _, m := range grp.ChildrenNamed(meta.childElem) {
						if v, ok := m.Attr("name"); ok && strings.EqualFold(strings.TrimSpace(v), name) {
							addUsage(DefinitionUsage{File: uk, Context: "user:" + gname, Line: m.Line(), Kind: "user_group"})
						}
					}
				}
			}
		}
	}

	// 3. mapgroupproto.xml em streaming (sem manter DOM em RAM)
	if rc, exists, err := fs.openStream(mapGroupProtoFile); err == nil && exists {
		defer func() { _ = rc.Close() }()
		if err := scanProtoUsages(ctx, rc, meta, name, func(groupName string, line int) {
			addUsage(DefinitionUsage{File: fs.key(mapGroupProtoFile), Context: groupName, Line: line, Kind: "mapgroupproto"})
		}); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return DefinitionUsages{}, err
			}
		}
	}

	return out, nil
}

func scanProtoUsages(ctx context.Context, r io.Reader, meta defKindMeta, target string, hit func(groupName string, line int)) error {
	dec := xml.NewDecoder(bufio.NewReaderSize(r, 64*1024))
	curGroup := ""
	steps := 0
	for {
		steps++
		if steps&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			el := lower(t.Name.Local)
			if el == "group" {
				curGroup = attrStr(t.Attr, "name")
				continue
			}
			if el == meta.typeElem {
				if v := attrStr(t.Attr, meta.typeAttr); strings.EqualFold(v, target) {
					line, _ := dec.InputPos()
					ctxName := curGroup
					if ctxName == "" {
						ctxName = "mapgroupproto"
					}
					hit(ctxName, line)
				}
			}
		case xml.EndElement:
			if lower(t.Name.Local) == "group" {
				curGroup = ""
			}
		}
	}
}

// applyPatchBatch aplica todos os editores em memoria antes de tocar o rascunho;
// se qualquer arquivo falhar (ou o gancho de teste faultPatchFile disparar), retorna erro sem gravar nada.
func (s *Service) applyPatchBatch(editors map[string]*xmlpatch.Editor, created map[string][]byte) (map[string][]byte, error) {
	keys := make([]string, 0, len(editors))
	for k := range editors {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string][]byte, len(editors)+len(created))
	for _, k := range keys {
		if s.faultPatchFile != nil {
			if err := s.faultPatchFile(k); err != nil {
				return nil, err
			}
		}
		data, err := editors[k].Apply()
		if err != nil {
			return nil, fmt.Errorf("content: erro aplicando xmlpatch em %s: %w", k, err)
		}
		out[k] = data
	}
	for k, data := range created {
		if s.faultPatchFile != nil {
			if err := s.faultPatchFile(k); err != nil {
				return nil, err
			}
		}
		out[k] = data
	}
	return out, nil
}

// AddDefinition adiciona uma definicao em cfglimitsdefinition.xml ou grupo/membros em
// cfglimitsdefinitionuser.xml no rascunho via xmlpatch.
func (s *Service) AddDefinition(ctx context.Context, id string, req AddDefinitionRequest, by string) (DefinitionMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	defer leave()

	meta, err := resolveDefKind(req.Kind)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	name, err := checkDefName(req.Name)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DefinitionMutationResult{}, err
	}

	editors := map[string]*xmlpatch.Editor{}
	created := map[string][]byte{}

	if !meta.isUser {
		d := fs.doc(limitsFile)
		if d == nil || d.Root == nil {
			return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", limitsFile)
		}
		parent := d.Root.Child(meta.listElem)
		if parent != nil {
			for _, n := range parent.ChildrenNamed(meta.childElem) {
				if v, _ := n.Attr("name"); strings.EqualFold(strings.TrimSpace(v), name) {
					return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q ja existe em %s", meta.kind, name, limitsFile)
				}
			}
		}
		ed := d.Edit()
		frag := fmt.Sprintf(`<%s name="%s"/>`, meta.childElem, xmlpatch.EscapeAttr(name, '"'))
		if parent != nil {
			ed.AppendChild(parent, frag)
		} else {
			ed.AppendChild(d.Root, fmt.Sprintf("<%s>\n    %s\n</%s>", meta.listElem, frag, meta.listElem))
		}
		editors[fs.key(limitsFile)] = ed
	} else {
		cleanMembers := make([]string, 0, len(req.Members))
		seenM := map[string]bool{}
		for _, rawM := range req.Members {
			m, err := checkDefName(rawM)
			if err != nil {
				return DefinitionMutationResult{}, err
			}
			if !seenM[lower(m)] {
				seenM[lower(m)] = true
				cleanMembers = append(cleanMembers, m)
			}
		}

		u := fs.doc(limitsUserFile)
		if u == nil {
			if fs.bad[fs.key(limitsUserFile)] {
				return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", limitsUserFile)
			}
			// Cria cfglimitsdefinitionuser.xml no rascunho preservando estrutura padrao DayZ
			var inner strings.Builder
			for _, m := range cleanMembers {
				fmt.Fprintf(&inner, "            <%s name=\"%s\"/>\n", meta.memberElem, xmlpatch.EscapeAttr(m, '"'))
			}
			var grpXML string
			if inner.Len() == 0 {
				grpXML = fmt.Sprintf("        <user name=\"%s\"/>\n", xmlpatch.EscapeAttr(name, '"'))
			} else {
				grpXML = fmt.Sprintf("        <user name=\"%s\">\n%s        </user>\n", xmlpatch.EscapeAttr(name, '"'), inner.String())
			}
			otherList := "valueflags"
			if meta.listElem == "valueflags" {
				otherList = "usageflags"
			}
			body := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<user_lists>\n    <%s>\n%s    </%s>\n    <%s/>\n</user_lists>\n",
				meta.listElem, grpXML, meta.listElem, otherList)
			created[fs.key(limitsUserFile)] = []byte(body)
		} else {
			if u.Root == nil {
				return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", limitsUserFile)
			}
			parent := u.Root.Child(meta.listElem)
			var existing *xmlpatch.Node
			if parent != nil {
				for _, grp := range parent.ChildrenNamed("user") {
					if v, _ := grp.Attr("name"); strings.EqualFold(strings.TrimSpace(v), name) {
						existing = grp
						break
					}
				}
			}
			ed := u.Edit()
			if existing != nil {
				if len(cleanMembers) == 0 {
					return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "grupo %q ja existe em %s", name, limitsUserFile)
				}
				have := map[string]bool{}
				for _, ch := range existing.ChildrenNamed(meta.memberElem) {
					if v, _ := ch.Attr("name"); v != "" {
						have[lower(strings.TrimSpace(v))] = true
					}
				}
				added := 0
				for _, m := range cleanMembers {
					if have[lower(m)] {
						continue
					}
					ed.AppendChild(existing, fmt.Sprintf(`<%s name="%s"/>`, meta.memberElem, xmlpatch.EscapeAttr(m, '"')))
					added++
				}
				if added == 0 {
					return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "todos os membros informados ja existem no grupo %q", name)
				}
			} else {
				var lines []string
				for _, m := range cleanMembers {
					lines = append(lines, fmt.Sprintf(`    <%s name="%s"/>`, meta.memberElem, xmlpatch.EscapeAttr(m, '"')))
				}
				var grpFrag string
				if len(lines) == 0 {
					grpFrag = fmt.Sprintf(`<user name="%s"/>`, xmlpatch.EscapeAttr(name, '"'))
				} else {
					grpFrag = fmt.Sprintf("<user name=\"%s\">\n%s\n</user>", xmlpatch.EscapeAttr(name, '"'), strings.Join(lines, "\n"))
				}
				if parent != nil {
					ed.AppendChild(parent, grpFrag)
				} else {
					ed.AppendChild(u.Root, fmt.Sprintf("<%s>\n    %s\n</%s>", meta.listElem, grpFrag, meta.listElem))
				}
			}
			editors[fs.key(limitsUserFile)] = ed
		}
	}

	outputs, err := s.applyPatchBatch(editors, created)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	return DefinitionMutationResult{DraftRev: rev, Files: files}, nil
}

// RenameDefinition renomeia uma definicao em cfglimitsdefinition.xml ou grupo em
// cfglimitsdefinitionuser.xml no rascunho via xmlpatch, podendo propagar o rename em cascata
// para todos os arquivos de types (db/ + <ce>) e cfglimitsdefinitionuser.xml de forma atomica.
func (s *Service) RenameDefinition(ctx context.Context, id string, req RenameDefinitionRequest, by string) (DefinitionMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	defer leave()

	meta, err := resolveDefKind(req.Kind)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	oldName, err := checkDefName(req.OldName)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	newName, err := checkDefName(req.NewName)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	if oldName == newName {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "o novo nome e igual ao nome atual (%q)", oldName)
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DefinitionMutationResult{}, err
	}

	defDoc := fs.doc(meta.file)
	if defDoc == nil || defDoc.Root == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", meta.file)
	}
	parent := defDoc.Root.Child(meta.listElem)
	if parent == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q nao encontrado em %s", meta.kind, oldName, meta.file)
	}

	var targetNode *xmlpatch.Node
	for _, n := range parent.ChildrenNamed(meta.childElem) {
		v, _ := n.Attr("name")
		v = strings.TrimSpace(v)
		if strings.EqualFold(v, oldName) && targetNode == nil {
			targetNode = n
		} else if strings.EqualFold(v, newName) {
			return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q ja existe em %s", meta.kind, newName, meta.file)
		}
	}
	if targetNode == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q nao encontrado em %s", meta.kind, oldName, meta.file)
	}

	editors := map[string]*xmlpatch.Editor{}
	getEditor := func(rel string) (*xmlpatch.Editor, error) {
		k := fs.key(rel)
		if ed, ok := editors[k]; ok {
			return ed, nil
		}
		d := fs.doc(k)
		if d == nil || d.Root == nil {
			return nil, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", k)
		}
		ed := d.Edit()
		editors[k] = ed
		return ed, nil
	}

	defEd, err := getEditor(meta.file)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	defEd.SetAttr(targetNode, "name", newName)

	updated := 0
	if req.UpdateUsages {
		// Propaga em todos os arquivos de types da cadeia CE (db/types.xml + <ce>)
		for _, tf := range fs.ceFiles("types") {
			d := fs.doc(tf)
			if d == nil || d.Root == nil {
				continue
			}
			var ed *xmlpatch.Editor
			for _, t := range d.Root.ChildrenNamed("type") {
				for _, n := range t.ChildrenNamed(meta.typeElem) {
					if v, ok := n.Attr(meta.typeAttr); ok && strings.EqualFold(strings.TrimSpace(v), oldName) {
						if ed == nil {
							if ed, err = getEditor(tf); err != nil {
								return DefinitionMutationResult{}, err
							}
						}
						ed.SetAttr(n, meta.typeAttr, newName)
						updated++
					}
				}
			}
		}

		// Propaga em cfglimitsdefinitionuser.xml para usage/value
		if !meta.isUser && (meta.kind == DefKindUsage || meta.kind == DefKindValue) {
			if u := fs.doc(limitsUserFile); u != nil && u.Root != nil {
				if uParent := u.Root.Child(meta.listElem); uParent != nil {
					var ed *xmlpatch.Editor
					for _, grp := range uParent.ChildrenNamed("user") {
						for _, m := range grp.ChildrenNamed(meta.childElem) {
							if v, ok := m.Attr("name"); ok && strings.EqualFold(strings.TrimSpace(v), oldName) {
								if ed == nil {
									if ed, err = getEditor(limitsUserFile); err != nil {
										return DefinitionMutationResult{}, err
									}
								}
								ed.SetAttr(m, "name", newName)
								updated++
							}
						}
					}
				}
			}
		}
	}

	outputs, err := s.applyPatchBatch(editors, nil)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	return DefinitionMutationResult{DraftRev: rev, Files: files, UpdatedUsages: updated}, nil
}

// DeleteDefinition remove uma definicao de cfglimitsdefinition.xml (ou grupo de
// cfglimitsdefinitionuser.xml) no rascunho via xmlpatch. Bloqueia com ErrDefinitionInUse (412)
// se houver referencias ativas e nem force nem remove_usages estiverem marcados.
func (s *Service) DeleteDefinition(ctx context.Context, id string, req DeleteDefinitionRequest, by string) (DefinitionMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	defer leave()

	meta, err := resolveDefKind(req.Kind)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	name, err := checkDefName(req.Name)
	if err != nil {
		return DefinitionMutationResult{}, err
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DefinitionMutationResult{}, err
	}

	defDoc := fs.doc(meta.file)
	if defDoc == nil || defDoc.Root == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", meta.file)
	}
	parent := defDoc.Root.Child(meta.listElem)
	if parent == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q nao encontrado em %s", meta.kind, name, meta.file)
	}

	var targetNode *xmlpatch.Node
	for _, n := range parent.ChildrenNamed(meta.childElem) {
		if v, _ := n.Attr("name"); strings.EqualFold(strings.TrimSpace(v), name) {
			targetNode = n
			break
		}
	}
	if targetNode == nil {
		return DefinitionMutationResult{}, cli.Codef(cli.ExitUsage, "%s %q nao encontrado em %s", meta.kind, name, meta.file)
	}

	usages, err := fs.findDefinitionUsages(ctx, meta, name)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	if usages.Total > 0 && !req.Force && !req.RemoveUsages {
		return DefinitionMutationResult{}, cli.WithCode(cli.ExitPrecondition,
			fmt.Errorf("%w: %s %q possui %d referencia(s) ativa(s); confirme com force ou remove_usages", ErrDefinitionInUse, meta.kind, name, usages.Total))
	}

	editors := map[string]*xmlpatch.Editor{}
	getEditor := func(rel string) (*xmlpatch.Editor, error) {
		k := fs.key(rel)
		if ed, ok := editors[k]; ok {
			return ed, nil
		}
		d := fs.doc(k)
		if d == nil || d.Root == nil {
			return nil, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", k)
		}
		ed := d.Edit()
		editors[k] = ed
		return ed, nil
	}

	defEd, err := getEditor(meta.file)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	defEd.Remove(targetNode)

	removed := 0
	if req.RemoveUsages {
		for _, tf := range fs.ceFiles("types") {
			d := fs.doc(tf)
			if d == nil || d.Root == nil {
				continue
			}
			var ed *xmlpatch.Editor
			for _, t := range d.Root.ChildrenNamed("type") {
				for _, n := range t.ChildrenNamed(meta.typeElem) {
					if v, ok := n.Attr(meta.typeAttr); ok && strings.EqualFold(strings.TrimSpace(v), name) {
						if ed == nil {
							if ed, err = getEditor(tf); err != nil {
								return DefinitionMutationResult{}, err
							}
						}
						ed.Remove(n)
						removed++
					}
				}
			}
		}

		if !meta.isUser && (meta.kind == DefKindUsage || meta.kind == DefKindValue) {
			if u := fs.doc(limitsUserFile); u != nil && u.Root != nil {
				if uParent := u.Root.Child(meta.listElem); uParent != nil {
					var ed *xmlpatch.Editor
					for _, grp := range uParent.ChildrenNamed("user") {
						for _, m := range grp.ChildrenNamed(meta.childElem) {
							if v, ok := m.Attr("name"); ok && strings.EqualFold(strings.TrimSpace(v), name) {
								if ed == nil {
									if ed, err = getEditor(limitsUserFile); err != nil {
										return DefinitionMutationResult{}, err
									}
								}
								ed.Remove(m)
								removed++
							}
						}
					}
				}
			}
		}
	}

	outputs, err := s.applyPatchBatch(editors, nil)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return DefinitionMutationResult{}, err
	}
	return DefinitionMutationResult{DraftRev: rev, Files: files, RemovedUsages: removed}, nil
}
