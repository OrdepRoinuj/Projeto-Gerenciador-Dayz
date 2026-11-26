package content

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/jsonpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Regras do validador (spec §13.5).
const (
	RuleSyntax        = "syntax"
	RuleMissingFile   = "registered_missing"
	RuleUnregistered  = "types_unregistered"
	RuleDuplicate     = "type_duplicate"
	RuleLimits        = "limits_unknown"
	RuleMinNominal    = "min_gt_nominal"
	RuleUnknownClass  = "class_not_in_types"
	RuleEventNoSpawn  = "event_without_spawn"
	RuleOrphanSpawn   = "spawn_without_event"
	RuleOutOfWorld    = "coordinate_out_of_world"
	RuleModNoEconomy  = "mod_items_not_in_economy"
	economyCore       = "cfgeconomycore.xml"
	limitsFile        = "cfglimitsdefinition.xml"
	limitsUserFile    = "cfglimitsdefinitionuser.xml"
	baseTypes         = "db/types.xml"
	eventsFile        = "db/events.xml"
	eventSpawnsFile   = "cfgeventspawns.xml"
	playerSpawnsFile  = "cfgplayerspawnpoints.xml"
	spawnableFile     = "cfgspawnabletypes.xml"
	randomPresetsFile = "cfgrandompresets.xml"
)

// Fix e uma correcao automatica proposta. Ela so altera o rascunho (spec §13.5).
type Fix struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

// WorldSize e o lado do mapa em metros, pelo nome do mapa (dayzOffline.<mapa> / ord.<mapa>).
// Mapas fora da tabela nao tem a regra de coordenada ate o tamanho ser configurado (fatia 6).
var WorldSize = map[string]float64{
	"chernarusplus": 15360, "enoch": 12800, "sakhal": 15360, "deerisle": 16384, "namalsk": 12800,
}

// fileSet e a visao efetiva da missao: o disco com o rascunho por cima.
type fileSet struct {
	s       *Service
	inst    dbq.Instance
	mission string
	draft   map[string]dbq.ContentDraftFile
	xml     map[string]*xmlpatch.Doc
	bad     map[string]bool // ja reportado como malformado
	probs   []Problem
}

func (s *Service) newFileSet(ctx context.Context, inst dbq.Instance) (*fileSet, error) {
	files, err := s.Store.R.ListDraftFilesFull(ctx, inst.ID)
	if err != nil {
		return nil, err
	}
	fs := &fileSet{s: s, inst: inst, mission: MissionDir(inst), draft: map[string]dbq.ContentDraftFile{}, xml: map[string]*xmlpatch.Doc{}, bad: map[string]bool{}}
	for _, f := range files {
		fs.draft[f.RelPath] = f
	}
	return fs, nil
}

func (fs *fileSet) key(rel string) string {
	k, err := CleanRelPath(rel)
	if err != nil {
		return rel
	}
	return k
}

// read devolve o conteudo efetivo (rascunho ou disco).
func (fs *fileSet) read(rel string) ([]byte, bool) {
	k := fs.key(rel)
	if d, ok := fs.draft[k]; ok {
		if d.NewContent == nil {
			return nil, false
		}
		return d.NewContent, true
	}
	p, err := diskPath(fs.mission, rel)
	if err != nil {
		return nil, false
	}
	b, exists, err := readIfExists(p)
	if err != nil || !exists {
		return nil, false
	}
	return b, true
}

func (fs *fileSet) exists(rel string) bool {
	_, ok := fs.read(rel)
	return ok
}

// doc le e guarda o XML; malformado vira um problema (uma vez) e devolve nil.
func (fs *fileSet) doc(rel string) *xmlpatch.Doc {
	k := fs.key(rel)
	if d, ok := fs.xml[k]; ok {
		return d
	}
	b, ok := fs.read(rel)
	if !ok {
		fs.xml[k] = nil
		return nil
	}
	d, err := xmlpatch.Parse(b)
	if err != nil {
		if !fs.bad[k] {
			fs.bad[k] = true
			p := Problem{Rule: RuleSyntax, Path: k, Severity: "error", Message: "XML malformado: " + err.Error()}
			var se *xmlpatch.SyntaxError
			if errors.As(err, &se) {
				p.Line = se.Line
			}
			fs.probs = append(fs.probs, p)
		}
		fs.xml[k] = nil
		return nil
	}
	fs.xml[k] = d
	return d
}

func (fs *fileSet) add(p Problem) { fs.probs = append(fs.probs, p) }

// typesRef e um arquivo de tipos registrado.
type typesRef struct {
	Path string
	Node *xmlpatch.Node // <file> em cfgeconomycore.xml (nil para db/types.xml)
}

// registered devolve todos os <file> de cfgeconomycore.xml (qualquer tipo) com o caminho.
func (fs *fileSet) registered() []typesRef {
	d := fs.doc(economyCore)
	if d == nil || d.Root == nil {
		return nil
	}
	var out []typesRef
	for _, ce := range d.Root.ChildrenNamed("ce") {
		folder, _ := ce.Attr("folder")
		for _, f := range ce.ChildrenNamed("file") {
			name, _ := f.Attr("name")
			if name == "" {
				continue
			}
			out = append(out, typesRef{Path: path.Join(strings.Trim(strings.ReplaceAll(folder, `\`, "/"), "/"), name), Node: f})
		}
	}
	return out
}

func fileType(n *xmlpatch.Node) string {
	t, _ := n.Attr("type")
	return t
}

// typesFiles sao db/types.xml mais os <file type="types"> registrados.
func (fs *fileSet) typesFiles() []string {
	out := []string{baseTypes}
	for _, r := range fs.registered() {
		if fileType(r.Node) == "types" && fs.key(r.Path) != baseTypes {
			out = append(out, r.Path)
		}
	}
	return out
}

func lower(s string) string { return strings.ToLower(s) }

// Validate roda as regras da spec §13.5 sobre o disco com o rascunho por cima.
func (s *Service) Validate(ctx context.Context, id string) ([]Problem, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return nil, err
	}
	_, probs, err := s.validate(ctx, fs)
	return probs, err
}

// fixer aplica uma correcao sobre os editores do lote.
type fixer func(b *fixBatch) error

func (s *Service) validate(ctx context.Context, fs *fileSet) (map[string]fixer, []Problem, error) {
	fixes := map[string]fixer{}
	addFix := func(p *Problem, id, desc string, f fixer) {
		p.Fix = &Fix{ID: id, Description: desc}
		fixes[id] = f
	}

	// 1. sintaxe de todo arquivo do rascunho (XML e JSON)
	for k, d := range fs.draft {
		if d.NewContent == nil {
			continue
		}
		switch lower(path.Ext(k)) {
		case ".xml":
			fs.doc(k)
		case ".json":
			if _, err := jsonpatch.Parse(d.NewContent); err != nil {
				p := Problem{Rule: RuleSyntax, Path: k, Severity: "error", Message: "JSON malformado: " + err.Error()}
				var se *jsonpatch.SyntaxError
				if errors.As(err, &se) {
					p.Line = se.Line
				}
				fs.add(p)
			}
		}
	}

	// 2. arquivo registrado inexistente
	regs := fs.registered()
	registered := map[string]bool{fs.key(baseTypes): true}
	for _, r := range regs {
		registered[fs.key(r.Path)] = true
		if fs.exists(r.Path) {
			continue
		}
		p := Problem{Rule: RuleMissingFile, Path: economyCore, Line: r.Node.Line(), Severity: "error",
			Message: fmt.Sprintf("arquivo registrado nao existe: %s (tipo %s)", r.Path, fileType(r.Node))}
		node := r.Node
		addFix(&p, fmt.Sprintf("%s:%s", RuleMissingFile, fs.key(r.Path)), "remover o registro de "+r.Path, func(b *fixBatch) error {
			e, err := b.editor(economyCore)
			if err != nil {
				return err
			}
			e.Remove(node)
			return nil
		})
		fs.add(p)
	}

	// 3. arquivo de tipos existente e nao registrado
	for _, rel := range fs.candidateTypesFiles() {
		if registered[fs.key(rel)] {
			continue
		}
		d := fs.doc(rel)
		if d == nil || d.Root == nil || d.Root.Name != "types" {
			continue
		}
		p := Problem{Rule: RuleUnregistered, Path: rel, Severity: "warning", Message: "arquivo de tipos nao registrado em cfgeconomycore.xml (o servidor o ignora)"}
		r := rel
		addFix(&p, RuleUnregistered+":"+fs.key(rel), "registrar "+rel+" em cfgeconomycore.xml", func(b *fixBatch) error { return b.register(r, "types") })
		fs.add(p)
	}

	// 4..6. tipos: duplicados, limites, min > nominal
	limits := fs.limits()
	unknown := map[string]*limitHit{}
	var unknownOrder []string
	type seen struct {
		file string
		line int
	}
	first := map[string]seen{}
	for _, tf := range fs.typesFiles() {
		d := fs.doc(tf)
		if d == nil || d.Root == nil {
			continue
		}
		for _, t := range d.Root.ChildrenNamed("type") {
			name, _ := t.Attr("name")
			if name == "" {
				continue
			}
			if f, dup := first[lower(name)]; dup {
				p := Problem{Rule: RuleDuplicate, Path: fs.key(tf), Line: t.Line(), Severity: "error",
					Message: fmt.Sprintf("<type name=%q> duplicado (o primeiro esta em %s:%d)", name, f.file, f.line)}
				file, node := tf, t
				addFix(&p, fmt.Sprintf("%s:%s:%d", RuleDuplicate, fs.key(tf), t.Line()), "manter o primeiro e remover este", func(b *fixBatch) error {
					e, err := b.editor(file)
					if err != nil {
						return err
					}
					e.Remove(node)
					return nil
				})
				fs.add(p)
				continue
			}
			first[lower(name)] = seen{fs.key(tf), t.Line()}
			if limits != nil {
				fs.checkLimits(tf, t, name, limits, func(h limitHit) {
					k := h.key()
					if prev, ok := unknown[k]; ok {
						prev.count++
						if len(prev.examples) < 3 {
							prev.examples = append(prev.examples, name)
						}
						return
					}
					h.count, h.examples = 1, []string{name}
					unknown[k] = &h
					unknownOrder = append(unknownOrder, k)
				})
			}
			nom, min := t.Child("nominal"), t.Child("min")
			if nom != nil && min != nil {
				nv, e1 := strconv.Atoi(nom.Text())
				mv, e2 := strconv.Atoi(min.Text())
				// nominal 0 desativa o item (o vanilla tem muitos com min 1): a regra so vale com nominal > 0
				if e1 == nil && e2 == nil && nv > 0 && mv > nv {
					p := Problem{Rule: RuleMinNominal, Path: fs.key(tf), Line: min.Line(), Severity: "error",
						Message: fmt.Sprintf("%s: min %d maior que nominal %d", name, mv, nv)}
					file, node, val := tf, min, nom.Text()
					addFix(&p, fmt.Sprintf("%s:%s:%s", RuleMinNominal, fs.key(tf), lower(name)), "igualar min a nominal ("+val+")", func(b *fixBatch) error {
						e, err := b.editor(file)
						if err != nil {
							return err
						}
						e.SetText(node, val)
						return nil
					})
					fs.add(p)
				}
			}
		}
	}

	// limites desconhecidos: um problema por valor (com a contagem), nao um por tipo
	for _, k := range unknownOrder {
		h := unknown[k]
		msg := fmt.Sprintf("%s %q nao existe em %s (usado por %d tipo(s), ex.: %s)", h.elem, h.value, h.where, h.count, strings.Join(h.examples, ", "))
		p := Problem{Rule: RuleLimits, Path: h.file, Line: h.line, Severity: "error", Message: msg}
		if !h.user {
			list, child, val := h.list, h.elem, h.value
			addFix(&p, fmt.Sprintf("%s:%s:%s", RuleLimits, h.elem, lower(h.value)), fmt.Sprintf("acrescentar %s %q a %s", h.elem, h.value, limitsFile), func(b *fixBatch) error {
				return b.addLimit(list, child, val)
			})
		}
		fs.add(p)
	}

	// 7. classes em spawnabletypes/randompresets fora de todos os tipos
	if len(first) > 0 {
		fs.checkClasses(spawnableFile, first2set(first), func(n *xmlpatch.Node) bool { return n.Name == "type" || n.Name == "item" })
		fs.checkClasses(randomPresetsFile, first2set(first), func(n *xmlpatch.Node) bool { return n.Name == "item" })
	}

	// 8. eventos x pontos de spawn
	fs.checkEvents(addFix)

	// 9. coordenadas fora do mundo
	if size, ok := s.worldSize(ctx, mapName(fs.inst)); ok {
		fs.checkCoords(eventSpawnsFile, size)
		fs.checkCoords(playerSpawnsFile, size)
	}

	// 10. itens de mods ativos sem entrada na economia
	if err := s.checkModItems(ctx, fs, first2set(first), addFix); err != nil {
		return nil, nil, err
	}

	sort.SliceStable(fs.probs, func(i, j int) bool {
		a, b := fs.probs[i], fs.probs[j]
		if (a.Severity == "error") != (b.Severity == "error") {
			return a.Severity == "error"
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Line < b.Line
	})
	return fixes, fs.probs, nil
}

func first2set[T any](m map[string]T) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// mapName extrai o mapa do template (dayzOffline.<mapa>) ou da pasta (ord.<mapa>).
func mapName(inst dbq.Instance) string {
	for _, s := range []string{inst.MissionTemplate, inst.MissionFolder} {
		if i := strings.LastIndexByte(s, '.'); i >= 0 && i < len(s)-1 {
			return lower(s[i+1:])
		}
	}
	return ""
}

// candidateTypesFiles lista arquivos *.xml da missao (disco + rascunho) com "type" no nome.
func (fs *fileSet) candidateTypesFiles() []string {
	set := map[string]bool{}
	_ = filepath.WalkDir(fs.mission, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := lower(d.Name())
		if strings.HasSuffix(name, ".xml") && strings.Contains(name, "type") && !strings.Contains(name, "spawnable") {
			if rel, err := filepath.Rel(fs.mission, p); err == nil {
				set[filepath.ToSlash(rel)] = true
			}
		}
		return nil
	})
	for k, d := range fs.draft {
		base := lower(path.Base(k))
		if d.NewContent != nil && strings.HasSuffix(base, ".xml") && strings.Contains(base, "type") && !strings.Contains(base, "spawnable") {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// limitSets sao os nomes aceitos de cfglimitsdefinition*.xml.
type limitSets struct {
	category, tag, usage, value, usageUser, valueUser map[string]bool
}

func (fs *fileSet) limits() *limitSets {
	d := fs.doc(limitsFile)
	if d == nil || d.Root == nil {
		return nil
	}
	l := &limitSets{map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}}
	collect := func(parent *xmlpatch.Node, child string, into map[string]bool) {
		if parent == nil {
			return
		}
		for _, n := range parent.ChildrenNamed(child) {
			if v, ok := n.Attr("name"); ok {
				into[lower(v)] = true
			}
		}
	}
	collect(d.Root.Child("categories"), "category", l.category)
	collect(d.Root.Child("tags"), "tag", l.tag)
	collect(d.Root.Child("usageflags"), "usage", l.usage)
	collect(d.Root.Child("valueflags"), "value", l.value)
	if u := fs.doc(limitsUserFile); u != nil && u.Root != nil {
		collect(u.Root.Child("usageflags"), "user", l.usageUser)
		collect(u.Root.Child("valueflags"), "user", l.valueUser)
	}
	return l
}

// limitHit e um valor de categoria/tag/usage/value desconhecido.
type limitHit struct {
	elem, list, value, where, file string
	line, count                    int
	user                           bool
	examples                       []string
}

func (h limitHit) key() string { return fmt.Sprintf("%s|%t|%s", h.elem, h.user, lower(h.value)) }

func (fs *fileSet) checkLimits(tf string, t *xmlpatch.Node, _ string, l *limitSets, hit func(limitHit)) {
	type spec struct {
		elem, list, child string
		names, users      map[string]bool
	}
	for _, sp := range []spec{
		{"category", "categories", "category", l.category, nil},
		{"tag", "tags", "tag", l.tag, nil},
		{"usage", "usageflags", "usage", l.usage, l.usageUser},
		{"value", "valueflags", "value", l.value, l.valueUser},
	} {
		for _, n := range t.ChildrenNamed(sp.elem) {
			if v, ok := n.Attr("name"); ok && v != "" && !sp.names[lower(v)] {
				hit(limitHit{elem: sp.child, list: sp.list, value: v, where: limitsFile, file: fs.key(tf), line: n.Line()})
			}
			if u, ok := n.Attr("user"); ok && u != "" && sp.users != nil && !sp.users[lower(u)] {
				hit(limitHit{elem: sp.child, list: sp.list, value: u, where: limitsUserFile + " (grupo user)", file: fs.key(tf), line: n.Line(), user: true})
			}
		}
	}
}

func (fs *fileSet) checkClasses(rel string, types map[string]bool, match func(*xmlpatch.Node) bool) {
	d := fs.doc(rel)
	if d == nil {
		return
	}
	seen := map[string]bool{}
	for _, n := range d.Find(match) {
		name, _ := n.Attr("name")
		if name == "" || types[lower(name)] || seen[lower(name)] {
			continue
		}
		seen[lower(name)] = true
		fs.add(Problem{Rule: RuleUnknownClass, Path: rel, Line: n.Line(), Severity: "warning",
			Message: fmt.Sprintf("classe %q nao aparece em nenhum arquivo de tipos", name)})
	}
}

// isTerritoryEvent: eventos de animais nascem pelos territorios (env/*.xml), nao pelo cfgeventspawns.
func isTerritoryEvent(name string, ev *xmlpatch.Node) bool {
	n := lower(name)
	if strings.HasPrefix(n, "animal") || strings.HasPrefix(n, "ambient") {
		return true
	}
	if ch := ev.Child("children"); ch != nil {
		for _, c := range ch.ChildrenNamed("child") {
			if t, _ := c.Attr("type"); strings.HasPrefix(lower(t), "animal_") {
				return true
			}
		}
	}
	return false
}

func (fs *fileSet) checkEvents(addFix func(*Problem, string, string, fixer)) {
	ev, sp := fs.doc(eventsFile), fs.doc(eventSpawnsFile)
	if ev == nil || ev.Root == nil || sp == nil || sp.Root == nil {
		return
	}
	spawns := map[string]bool{}
	for _, e := range sp.Root.ChildrenNamed("event") {
		if n, _ := e.Attr("name"); n != "" {
			spawns[lower(n)] = true
		}
	}
	events := map[string]bool{}
	for _, e := range ev.Root.ChildrenNamed("event") {
		name, _ := e.Attr("name")
		events[lower(name)] = true
		pos := e.Child("position")
		active := e.Child("active")
		nom := e.Child("nominal")
		if pos == nil || pos.Text() != "fixed" || (active != nil && active.Text() == "0") || (nom != nil && nom.Text() == "0") {
			continue
		}
		if !spawns[lower(name)] && !isTerritoryEvent(name, e) {
			fs.add(Problem{Rule: RuleEventNoSpawn, Path: eventsFile, Line: e.Line(), Severity: "warning",
				Message: fmt.Sprintf("evento %q (position fixed) sem pontos em %s", name, eventSpawnsFile)})
		}
	}
	for _, e := range sp.Root.ChildrenNamed("event") {
		name, _ := e.Attr("name")
		if name == "" || events[lower(name)] {
			continue
		}
		p := Problem{Rule: RuleOrphanSpawn, Path: eventSpawnsFile, Line: e.Line(), Severity: "warning",
			Message: fmt.Sprintf("pontos de spawn do evento %q, que nao existe em %s", name, eventsFile)}
		node := e
		addFix(&p, RuleOrphanSpawn+":"+lower(name), "remover os pontos orfaos de "+name, func(b *fixBatch) error {
			ed, err := b.editor(eventSpawnsFile)
			if err != nil {
				return err
			}
			ed.Remove(node)
			return nil
		})
		fs.add(p)
	}
}

func (fs *fileSet) checkCoords(rel string, size float64) {
	d := fs.doc(rel)
	if d == nil {
		return
	}
	for _, n := range d.Find(func(n *xmlpatch.Node) bool { return n.Name == "pos" }) {
		xs, okx := n.Attr("x")
		zs, okz := n.Attr("z")
		if !okx || !okz {
			continue
		}
		x, e1 := strconv.ParseFloat(xs, 64)
		z, e2 := strconv.ParseFloat(zs, 64)
		if e1 != nil || e2 != nil {
			fs.add(Problem{Rule: RuleOutOfWorld, Path: rel, Line: n.Line(), Severity: "error", Message: fmt.Sprintf("coordenada invalida x=%q z=%q", xs, zs)})
			continue
		}
		if x < 0 || z < 0 || x > size || z > size {
			fs.add(Problem{Rule: RuleOutOfWorld, Path: rel, Line: n.Line(), Severity: "error",
				Message: fmt.Sprintf("coordenada x=%s z=%s fora do mapa (0..%.0f)", xs, zs, size)})
		}
	}
}

// ---------------- correcoes ----------------

// fixBatch junta as edicoes das correcoes escolhidas, um editor por arquivo.
type fixBatch struct {
	fs      *fileSet
	editors map[string]*xmlpatch.Editor
	order   []string
	created map[string][]byte // arquivos novos
	regs    map[string]string // registros novos em cfgeconomycore: path -> tipo
}

func (b *fixBatch) editor(rel string) (*xmlpatch.Editor, error) {
	k := b.fs.key(rel)
	if e, ok := b.editors[k]; ok {
		return e, nil
	}
	d := b.fs.doc(rel)
	if d == nil {
		return nil, fmt.Errorf("content: %s nao pode ser editado (inexistente ou malformado)", rel)
	}
	e := d.Edit()
	b.editors[k] = e
	b.order = append(b.order, k)
	return e, nil
}

// register acrescenta <file> em cfgeconomycore.xml (num <ce folder> existente ou novo).
func (b *fixBatch) register(rel, typ string) error {
	if b.regs == nil {
		b.regs = map[string]string{}
	}
	b.regs[rel] = typ
	return nil
}

func (b *fixBatch) flushRegs() error {
	if len(b.regs) == 0 {
		return nil
	}
	e, err := b.editor(economyCore)
	if err != nil {
		return err
	}
	d := b.fs.doc(economyCore)
	byFolder := map[string][]string{}
	var folders []string
	for rel := range b.regs {
		folder, name := path.Dir(rel), path.Base(rel)
		if folder == "." {
			folder = ""
		}
		if _, ok := byFolder[folder]; !ok {
			folders = append(folders, folder)
		}
		byFolder[folder] = append(byFolder[folder], name)
	}
	sort.Strings(folders)
	for _, folder := range folders {
		names := byFolder[folder]
		sort.Strings(names)
		var target *xmlpatch.Node
		for _, ce := range d.Root.ChildrenNamed("ce") {
			if f, _ := ce.Attr("folder"); strings.EqualFold(strings.Trim(f, "/"), folder) {
				target = ce
				break
			}
		}
		var files []string
		for _, n := range names {
			files = append(files, fmt.Sprintf(`<file name="%s" type="%s"/>`, xmlpatch.EscapeAttr(n, '"'), b.regs[path.Join(folder, n)]))
		}
		if target != nil {
			for _, f := range files {
				e.AppendChild(target, f)
			}
			continue
		}
		frag := fmt.Sprintf("<ce folder=\"%s\">\n    %s\n</ce>", xmlpatch.EscapeAttr(folder, '"'), strings.Join(files, "\n    "))
		e.AppendChild(d.Root, frag)
	}
	return nil
}

// addLimit acrescenta <child name=v/> a lista de cfglimitsdefinition.xml.
func (b *fixBatch) addLimit(list, child, v string) error {
	e, err := b.editor(limitsFile)
	if err != nil {
		return err
	}
	d := b.fs.doc(limitsFile)
	frag := fmt.Sprintf(`<%s name="%s"/>`, child, xmlpatch.EscapeAttr(v, '"'))
	if parent := d.Root.Child(list); parent != nil {
		e.AppendChild(parent, frag)
		return nil
	}
	e.AppendChild(d.Root, fmt.Sprintf("<%s>\n    %s\n</%s>", list, frag, list))
	return nil
}

// ApplyFixes aplica as correcoes escolhidas (pelos ids devolvidos em Validate) como alteracoes do
// rascunho, sem tocar no disco (spec §13.5). Devolve o draft_rev novo e os arquivos alterados.
func (s *Service) ApplyFixes(ctx context.Context, id string, ids []string, expectRev int64, by string) (int64, []string, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return 0, nil, err
	}
	fixes, _, err := s.validate(ctx, fs)
	if err != nil {
		return 0, nil, err
	}
	b := &fixBatch{fs: fs, editors: map[string]*xmlpatch.Editor{}, created: map[string][]byte{}}
	for _, fid := range ids {
		f, ok := fixes[fid]
		if !ok {
			return 0, nil, fmt.Errorf("content: correcao %q nao se aplica mais (revalide)", fid)
		}
		if err := f(b); err != nil {
			return 0, nil, err
		}
	}
	if err := b.flushRegs(); err != nil {
		return 0, nil, err
	}
	out := map[string][]byte{}
	for _, k := range b.order {
		data, err := b.editors[k].Apply()
		if err != nil {
			return 0, nil, err
		}
		out[k] = data
	}
	for k, data := range b.created {
		out[k] = data
	}
	if len(out) == 0 {
		return expectRev, nil, nil
	}
	paths := make([]string, 0, len(out))
	for k := range out {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	rev := expectRev
	for _, k := range paths {
		if rev, err = s.Save(ctx, id, k, out[k], rev, by); err != nil {
			return 0, nil, err
		}
	}
	return rev, paths, nil
}
