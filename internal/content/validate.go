package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"math"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/jsonpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Regras do validador (spec §13.5).
const (
	RuleSyntax            = "syntax"
	RuleMissingFile       = "registered_missing"
	RuleUnregistered      = "types_unregistered"
	RuleDuplicate         = "type_duplicate"
	RuleLimits            = "limits_unknown"
	RuleMinNominal        = "min_gt_nominal"
	RuleCraftedSpawn      = "crafted_with_spawn"
	RuleTypeInvalid       = "type_invalid"
	RuleUnknownClass      = "class_not_in_types"
	RuleEventNoSpawn      = "event_without_spawn"
	RuleOrphanSpawn       = "spawn_without_event"
	RuleEventGroupMissing = "event_group_missing"
	RuleWeatherInvalid    = "weather_invalid"
	RuleOutOfWorld        = "coordinate_out_of_world"
	RuleModNoEconomy      = "mod_items_not_in_economy"
	economyCore           = "cfgeconomycore.xml"
	limitsFile            = "cfglimitsdefinition.xml"
	limitsUserFile        = "cfglimitsdefinitionuser.xml"
	baseTypes             = "db/types.xml"
	eventsFile            = "db/events.xml"
	eventSpawnsFile       = "cfgeventspawns.xml"
	eventGroupsFile       = "cfgeventgroups.xml"
	weatherFile           = "cfgweather.xml"
	playerSpawnsFile      = "cfgplayerspawnpoints.xml"
	spawnableFile         = "cfgspawnabletypes.xml"
	randomPresetsFile     = "cfgrandompresets.xml"
	defaultSafeLifetime   = "3888000"
)

// Fix e uma correcao automatica proposta. Ela so altera o rascunho (spec §13.5).
type Fix struct {
	ID             string `json:"id"`
	Description    string `json:"description"`
	FixGroup       string `json:"fix_group,omitempty"`
	SuggestedValue string `json:"suggested_value,omitempty"`
}

// ValidatorPendingRule representa uma regra do validador marcada como pendente na instancia.
type ValidatorPendingRule struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule"`
	FilePath    string `json:"file_path"`
	ItemKey     string `json:"item_key,omitempty"`
	Reason      string `json:"reason,omitempty"`
	MarkedBy    string `json:"marked_by"`
	MarkedAt    int64  `json:"marked_at"`
}

// DeferProblemRequest descreve a solicitacao unitaria para marcar um problema do validador como pendente.
type DeferProblemRequest struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
	ItemKey     string `json:"item_key,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// DeferProblemItem descreve um item explicito em uma marcacao em lote como pendente.
type DeferProblemItem struct {
	Fingerprint string `json:"fingerprint,omitempty"`
	Rule        string `json:"rule,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
	ItemKey     string `json:"item_key,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// DeferProblemsRequest descreve a solicitacao em lote (por defer_group, fingerprints ou items)
// para marcar problemas do validador como pendentes de forma atomica.
type DeferProblemsRequest struct {
	DeferGroup   string             `json:"defer_group,omitempty"`
	Fingerprints []string           `json:"fingerprints,omitempty"`
	Items        []DeferProblemItem `json:"items,omitempty"`
	Reason       string             `json:"reason,omitempty"`
}

// DeferProblemsResult descreve o resultado atomico da marcacao em lote de regras pendentes.
type DeferProblemsResult struct {
	DeferGroup string                 `json:"defer_group,omitempty"`
	Count      int                    `json:"count"`
	Deferred   []ValidatorPendingRule `json:"deferred"`
}

// UndeferProblemsRequest descreve a solicitacao em lote (por defer_group, fingerprints ou fingerprint)
// para remover a marcacao de pendente de problemas na instancia.
type UndeferProblemsRequest struct {
	Fingerprint  string   `json:"fingerprint,omitempty"`
	DeferGroup   string   `json:"defer_group,omitempty"`
	Fingerprints []string `json:"fingerprints,omitempty"`
}

// UndeferProblemsResult descreve o resultado atomico da desmarcacao em lote de regras pendentes.
type UndeferProblemsResult struct {
	DeferGroup          string   `json:"defer_group,omitempty"`
	RemovedCount        int      `json:"removed_count"`
	RemovedFingerprints []string `json:"removed_fingerprints"`
}

// problemFingerprint gera um identificador estavel e independente de numero de linha.
func problemFingerprint(rule, filePath, itemKey string) string {
	normRule := lower(strings.TrimSpace(rule))
	normPath := lower(strings.TrimSpace(strings.ReplaceAll(filePath, `\`, "/")))
	normItem := lower(strings.TrimSpace(itemKey))
	sum := sha256.Sum256([]byte(normRule + "\x00" + normPath + "\x00" + normItem))
	return hex.EncodeToString(sum[:])
}

// problemDeferGroup gera uma chave deterministica de agrupamento para marcacao em lote
// de problemas semelhantes como pendentes, independente de numero de linha.
// Erros de sintaxe (RuleSyntax) nunca sao elegiveis e sempre retornam string vazia.
func problemDeferGroup(p Problem) string {
	rule := lower(strings.TrimSpace(p.Rule))
	if rule == "" || rule == RuleSyntax {
		return ""
	}
	if p.Fix != nil {
		if fg := strings.TrimSpace(p.Fix.FixGroup); fg != "" {
			return fg
		}
	}
	switch rule {
	case RuleTypeInvalid:
		if _, rest, ok := strings.Cut(strings.TrimSpace(p.ItemKey), ":"); ok && rest != "" {
			kind, _, _ := strings.Cut(rest, ":")
			kind = lower(strings.TrimSpace(kind))
			if kind != "" {
				return RuleTypeInvalid + ":" + kind
			}
		}
		return RuleTypeInvalid
	case RuleLimits:
		if parts := strings.Split(strings.TrimSpace(p.ItemKey), ":"); len(parts) >= 2 {
			elem := lower(strings.TrimSpace(parts[0]))
			if elem != "" {
				if len(parts) >= 3 && strings.EqualFold(strings.TrimSpace(parts[1]), "user") {
					return RuleLimits + ":" + elem + ":user"
				}
				return RuleLimits + ":" + elem
			}
		}
		return RuleLimits
	}
	if p.Remove != nil {
		if fg := strings.TrimSpace(p.Remove.FixGroup); fg != "" {
			return fg
		}
	}
	return rule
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
			out = append(out, typesRef{Path: ceJoinPath(folder, name), Node: f})
		}
	}
	return out
}

func fileType(n *xmlpatch.Node) string {
	t, _ := n.Attr("type")
	return t
}

// typesFiles sao db/types.xml mais os <file type="types"> registrados na ordem declarada.
func (fs *fileSet) typesFiles() []string {
	return fs.ceFiles("types")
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

type fixAdder func(p *Problem, fix Fix, f fixer)

func (s *Service) validate(ctx context.Context, fs *fileSet) (map[string]fixer, []Problem, error) {
	fixes := map[string]fixer{}
	addFix := func(p *Problem, fix Fix, f fixer) {
		fx := fix
		p.Fix = &fx
		fixes[fix.ID] = f
	}
	addRemove := func(p *Problem, fix Fix, f fixer) {
		fx := fix
		p.Remove = &fx
		if _, exists := fixes[fix.ID]; !exists {
			fixes[fix.ID] = f
		}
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
		itemKey := fs.key(r.Path)
		if ft := lower(strings.TrimSpace(fileType(r.Node))); ft != "" {
			itemKey = ft + ":" + itemKey
		}
		p := Problem{
			Rule: RuleMissingFile, Path: economyCore, Line: r.Node.Line(), Severity: "error",
			ItemKey: itemKey,
			Message: fmt.Sprintf("arquivo registrado nao existe: %s (tipo %s)", r.Path, fileType(r.Node)),
			Target:  &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce", "q": r.Path}},
		}
		node := r.Node
		addFix(&p, Fix{
			ID:          fmt.Sprintf("%s:%s", RuleMissingFile, fs.key(r.Path)),
			Description: "remover o registro de " + r.Path,
			FixGroup:    RuleMissingFile,
		}, func(b *fixBatch) error {
			return b.removeNode(economyCore, node)
		})
		addRemove(&p, Fix{
			ID:          fmt.Sprintf("remove:ce_file:%s:%d", economyCore, r.Node.Line()),
			Description: fmt.Sprintf("remover registro %s de %s", r.Path, economyCore),
			FixGroup:    "remove:" + RuleMissingFile,
		}, func(b *fixBatch) error {
			return b.removeNode(economyCore, node)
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
		dir, base := path.Dir(rel), path.Base(rel)
		if dir == "." {
			dir = ""
		}
		p := Problem{
			Rule: RuleUnregistered, Path: rel, Severity: "warning",
			ItemKey: fs.key(rel),
			Message: "arquivo de tipos nao registrado em cfgeconomycore.xml (o servidor o ignora)",
			Target:  &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce", "folder": dir, "name": base}},
		}
		r := rel
		addFix(&p, Fix{
			ID:          RuleUnregistered + ":" + fs.key(rel),
			Description: "registrar " + rel + " em cfgeconomycore.xml",
			FixGroup:    RuleUnregistered,
		}, func(b *fixBatch) error { return b.register(r, "types") })
		fs.add(p)
	}

	// 4..6. tipos: duplicados, limites, min > nominal, crafted="1", invariantes de types.xml
	limits := fs.limits()
	unknown := map[string]*limitHit{}
	var unknownOrder []string
	recordLimitHit := func(h limitHit) {
		k := h.key()
		if prev, ok := unknown[k]; ok {
			prev.count++
			if len(prev.examples) < 3 {
				prev.examples = append(prev.examples, h.examples...)
			}
			return
		}
		h.count = 1
		unknown[k] = &h
		unknownOrder = append(unknownOrder, k)
	}
	type seen struct {
		file string
		line int
	}
	first := map[string]seen{}
	dupCounts := map[string]int{}
	for _, tf := range fs.typesFiles() {
		d := fs.doc(tf)
		if d == nil || d.Root == nil {
			continue
		}
		for _, t := range d.Root.ChildrenNamed("type") {
			name, _ := t.Attr("name")
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if f, dup := first[lower(name)]; dup {
				k := fs.key(tf)
				dk := k + "|" + lower(name)
				dupCounts[dk]++
				itemKey := name
				if dupCounts[dk] > 1 {
					itemKey = fmt.Sprintf("%s#%d", name, dupCounts[dk])
				}
				p := Problem{
					Rule: RuleDuplicate, Path: k, Line: t.Line(), Severity: "error",
					ItemKey: itemKey,
					Message: fmt.Sprintf("<type name=%q> duplicado (o primeiro esta em %s:%d)", name, f.file, f.line),
					Target:  typeTarget(k, name, t.Line()),
				}
				file, node := tf, t
				addFix(&p, Fix{
					ID:          fmt.Sprintf("%s:%s:%d", RuleDuplicate, k, t.Line()),
					Description: "manter o primeiro e remover este",
					FixGroup:    RuleDuplicate,
				}, func(b *fixBatch) error {
					return b.removeNode(file, node)
				})
				addRemove(&p, Fix{
					ID:          fmt.Sprintf("remove:type:%s:%d", k, t.Line()),
					Description: fmt.Sprintf("remover <type name=%q> de %s (linha %d)", name, k, t.Line()),
					FixGroup:    "remove:" + RuleDuplicate,
				}, func(b *fixBatch) error {
					return b.removeNode(file, node)
				})
				fs.add(p)
			} else {
				first[lower(name)] = seen{fs.key(tf), t.Line()}
			}
			if limits != nil {
				fs.checkLimits(tf, t, name, limits, recordLimitHit)
			}
			fs.checkTypeInvariants(tf, t, name, addFix, addRemove)
		}
	}
	if limits != nil {
		fs.checkLimitsUser(limits, recordLimitHit)
	}

	// limites desconhecidos: um problema por valor (com a contagem), nao um por tipo
	for _, k := range unknownOrder {
		h := unknown[k]
		msg := fmt.Sprintf("%s %q nao existe em %s (usado por %d tipo(s), ex.: %s)", h.elem, h.value, h.where, h.count, strings.Join(h.examples, ", "))
		var target *ProblemTarget
		if lower(h.file) == limitsUserFile {
			target = &ProblemTarget{Screen: "definitions", Label: "Definições", Params: map[string]string{"q": h.value}}
		} else {
			target = &ProblemTarget{Screen: "types", Label: "Loot (types.xml)", Params: map[string]string{"q": h.value, "file": h.file}}
		}
		itemKey := fmt.Sprintf("%s:%s", h.elem, h.value)
		if h.user {
			itemKey = fmt.Sprintf("%s:user:%s", h.elem, h.value)
		}
		p := Problem{Rule: RuleLimits, Path: h.file, Line: h.line, Severity: "error", ItemKey: itemKey, Message: msg, Target: target}
		if !h.user {
			list, child, val := h.list, h.elem, h.value
			addFix(&p, Fix{
				ID:          fmt.Sprintf("%s:%s:%s", RuleLimits, h.elem, lower(h.value)),
				Description: fmt.Sprintf("acrescentar %s %q a %s", h.elem, h.value, limitsFile),
				FixGroup:    RuleLimits + ":" + h.elem,
			}, func(b *fixBatch) error {
				return b.addLimit(list, child, val)
			})
		}
		fs.add(p)
	}

	// 7. classes em spawnabletypes/randompresets fora de todos os tipos
	if len(first) > 0 {
		typeSet := first2set(first)
		for _, sf := range fs.ceFiles("spawnabletypes") {
			fs.checkClasses(sf, typeSet, func(n *xmlpatch.Node) bool { return n.Name == "type" || n.Name == "item" }, addRemove)
		}
		fs.checkClasses(randomPresetsFile, typeSet, func(n *xmlpatch.Node) bool { return n.Name == "item" }, addRemove)
	}

	// 8. eventos x pontos de spawn e grupos de eventos
	fs.checkEvents(addFix, addRemove)
	fs.checkEventGroups()

	// 9. clima (cfgweather.xml)
	fs.checkWeather()

	// 10. coordenadas fora do mundo
	if size, ok := s.worldSize(ctx, mapName(fs.inst)); ok {
		fs.checkCoords(eventSpawnsFile, size, addRemove)
		fs.checkCoords(playerSpawnsFile, size, addRemove)
	}

	// 11. itens de mods ativos sem entrada na economia
	if err := s.checkModItems(ctx, fs, first2set(first), addFix); err != nil {
		return nil, nil, err
	}

	// Preenche destino de deep-link padrao e fingerprint estavel (independente de numero de linha).
	chain := fs.resolveCE()
	pendingRows, err := s.Store.R.ListValidatorPendingRules(ctx, fs.inst.ID)
	if err != nil {
		return nil, nil, err
	}
	pendingByFP := make(map[string]dbq.ValidatorPendingRule, len(pendingRows))
	for _, pr := range pendingRows {
		pendingByFP[pr.Fingerprint] = pr
	}
	for i := range fs.probs {
		if fs.probs[i].Target == nil {
			fs.probs[i].Target = targetForPath(fs.probs[i].Path, fs.probs[i].Line, chain)
		}
		if fs.probs[i].Fingerprint == "" {
			fs.probs[i].Fingerprint = problemFingerprint(fs.probs[i].Rule, fs.probs[i].Path, fs.probs[i].ItemKey)
		}
		if fs.probs[i].Rule != RuleSyntax {
			if fs.probs[i].DeferGroup == "" {
				fs.probs[i].DeferGroup = problemDeferGroup(fs.probs[i])
			}
			if pr, ok := pendingByFP[fs.probs[i].Fingerprint]; ok {
				fs.probs[i].Deferred = true
				fs.probs[i].DeferredBy = pr.MarkedBy
				fs.probs[i].DeferredAt = pr.MarkedAt
				fs.probs[i].DeferReason = pr.Reason
			}
		}
	}

	sort.SliceStable(fs.probs, func(i, j int) bool {
		a, b := fs.probs[i], fs.probs[j]
		if (a.Severity == "error") != (b.Severity == "error") {
			return a.Severity == "error"
		}
		if a.Deferred != b.Deferred {
			return !a.Deferred
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.ItemKey < b.ItemKey
	})
	return fixes, fs.probs, nil
}

func typeTarget(file, name string, line int) *ProblemTarget {
	params := map[string]string{"q": name, "file": file}
	if line > 0 {
		params["line"] = strconv.Itoa(line)
	}
	return &ProblemTarget{Screen: "types", Label: "Loot (types.xml)", Params: params}
}

func targetForPath(rel string, line int, chain CEChain) *ProblemTarget {
	if strings.HasPrefix(rel, "@") {
		return &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce"}}
	}
	cl, err := ClassifyMissionConfig(rel, chain)
	if err != nil {
		return nil
	}
	lk := lower(cl.Path)
	if cl.Blocked {
		screen := cl.Editor
		if screen == "loot" {
			screen = "types"
		}
		params := map[string]string{}
		switch screen {
		case "types", "territories":
			params["file"] = cl.Path
		case "map":
			if lk == playerSpawnsFile {
				params["layer"] = "player"
			} else {
				params["layer"] = "event"
			}
		case "gameplay":
			params["raw"] = "1"
		}
		if line > 0 && screen == "types" {
			params["line"] = strconv.Itoa(line)
		}
		if len(params) == 0 {
			params = nil
		}
		return &ProblemTarget{Screen: screen, Label: cl.EditorLabel, Params: params}
	}
	if lk == playerSpawnsFile {
		return &ProblemTarget{Screen: "map", Label: "Spawns no mapa", Params: map[string]string{"layer": "player"}}
	}
	if cl.Allowed {
		return &ProblemTarget{Screen: "configs", Label: "Configs da missão", Params: map[string]string{"file": cl.Path}}
	}
	return nil
}

func first2set[T any](m map[string]T) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// mapName extrai o mapa da pasta de missao ativa (ex.: ord.<mapa>, dayzOffline.<mapa>),
// usando o template original como fallback quando a pasta ativa nao tem sufixo .<mapa>.
func mapName(inst dbq.Instance) string {
	for _, s := range []string{inst.MissionFolder, inst.MissionTemplate} {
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

func (fs *fileSet) checkLimits(tf string, t *xmlpatch.Node, typeName string, l *limitSets, hit func(limitHit)) {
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
				hit(limitHit{elem: sp.child, list: sp.list, value: v, where: limitsFile, file: fs.key(tf), line: n.Line(), examples: []string{typeName}})
			}
			if u, ok := n.Attr("user"); ok && u != "" && sp.users != nil && !sp.users[lower(u)] {
				hit(limitHit{elem: sp.child, list: sp.list, value: u, where: limitsUserFile + " (grupo user)", file: fs.key(tf), line: n.Line(), user: true, examples: []string{typeName}})
			}
		}
	}
}

// checkLimitsUser confere se os <usage name> e <value name> dentro de cfglimitsdefinitionuser.xml
// referenciam flags realmente definidas em cfglimitsdefinition.xml.
func (fs *fileSet) checkLimitsUser(l *limitSets, hit func(limitHit)) {
	u := fs.doc(limitsUserFile)
	if u == nil || u.Root == nil {
		return
	}
	type spec struct {
		list, child string
		names       map[string]bool
	}
	for _, sp := range []spec{
		{"usageflags", "usage", l.usage},
		{"valueflags", "value", l.value},
	} {
		parent := u.Root.Child(sp.list)
		if parent == nil {
			continue
		}
		for _, grp := range parent.ChildrenNamed("user") {
			gname, _ := grp.Attr("name")
			if gname == "" {
				gname = "user"
			}
			for _, n := range grp.ChildrenNamed(sp.child) {
				if v, ok := n.Attr("name"); ok && v != "" && !sp.names[lower(v)] {
					hit(limitHit{elem: sp.child, list: sp.list, value: v, where: limitsFile, file: limitsUserFile, line: n.Line(), examples: []string{"user:" + gname}})
				}
			}
		}
	}
}

// checkTypeInvariants valida as invariantes de um <type> (spec §13.5 / CR-002):
// nominal/min (>= 0 e min <= nominal quando nominal > 0), crafted="1" (aviso com autofix),
// lifetime > 0 (com valor padrao seguro sugerido), restock >= 0, quantmin/quantmax, cost em 0..100 e flags apenas 0 ou 1.
func (fs *fileSet) checkTypeInvariants(tf string, t *xmlpatch.Node, name string, addFix, addRemove fixAdder) {
	k := fs.key(tf)
	target := typeTarget(k, name, t.Line())
	remFix := Fix{
		ID:          fmt.Sprintf("remove:type:%s:%d", k, t.Line()),
		Description: fmt.Sprintf("remover <type name=%q> de %s", name, k),
		FixGroup:    "remove:type",
	}
	file, typeNode := tf, t
	remFn := func(b *fixBatch) error {
		return b.removeNode(file, typeNode)
	}
	mkProb := func(rule, itemKey string, line int, severity, msg string) Problem {
		p := Problem{Rule: rule, Path: k, Line: line, Severity: severity, ItemKey: itemKey, Message: msg, Target: target}
		addRemove(&p, remFix, remFn)
		return p
	}

	// nominal e min
	nom, minNode := t.Child("nominal"), t.Child("min")
	var nv, mv int
	var hasNom, hasMin bool
	if nom != nil {
		if v, err := strconv.Atoi(nom.Text()); err == nil {
			nv, hasNom = v, true
			if nv < 0 {
				p := mkProb(RuleTypeInvalid, name+":nominal", nom.Line(), "error", fmt.Sprintf("%s: nominal %d negativo (precisa ser >= 0)", name, nv))
				nNode := nom
				addFix(&p, Fix{
					ID:             fmt.Sprintf("%s:nominal:%s:%d", RuleTypeInvalid, k, t.Line()),
					Description:    fmt.Sprintf("definir nominal=0 em %s", name),
					FixGroup:       RuleTypeInvalid + ":nominal",
					SuggestedValue: "0",
				}, func(b *fixBatch) error {
					return b.setText(file, nNode, "0")
				})
				fs.add(p)
			}
		}
	}
	if minNode != nil {
		if v, err := strconv.Atoi(minNode.Text()); err != nil {
			fs.add(mkProb(RuleTypeInvalid, name+":min", minNode.Line(), "error", fmt.Sprintf("%s: min invalido %q (precisa ser inteiro >= 0)", name, minNode.Text())))
		} else {
			mv, hasMin = v, true
			if mv < 0 {
				p := mkProb(RuleTypeInvalid, name+":min", minNode.Line(), "error", fmt.Sprintf("%s: min %d negativo (precisa ser >= 0)", name, mv))
				mNode := minNode
				addFix(&p, Fix{
					ID:             fmt.Sprintf("%s:min:%s:%d", RuleTypeInvalid, k, t.Line()),
					Description:    fmt.Sprintf("definir min=0 em %s", name),
					FixGroup:       RuleTypeInvalid + ":min",
					SuggestedValue: "0",
				}, func(b *fixBatch) error {
					return b.setText(file, mNode, "0")
				})
				fs.add(p)
			}
		}
	}
	// nominal 0 desativa o item (o vanilla tem muitos com min 1): a regra so vale com nominal > 0
	if hasNom && hasMin && nv > 0 && mv > nv {
		p := mkProb(RuleMinNominal, name, minNode.Line(), "error", fmt.Sprintf("%s: min %d maior que nominal %d", name, mv, nv))
		node, val := minNode, nom.Text()
		addFix(&p, Fix{
			ID:             fmt.Sprintf("%s:%s:%s", RuleMinNominal, k, lower(name)),
			Description:    "igualar min a nominal (" + val + ")",
			FixGroup:       RuleMinNominal,
			SuggestedValue: val,
		}, func(b *fixBatch) error {
			return b.setText(file, node, val)
		})
		fs.add(p)
	}

	// crafted="1" com nominal > 0 ou min > 0 -> Aviso + autofix zerando nominal e min
	if fl := t.Child("flags"); fl != nil {
		for _, a := range fl.Attrs {
			v, _ := fl.Attr(a.Name)
			if v != "0" && v != "1" {
				fs.add(mkProb(RuleTypeInvalid, name+":flag:"+a.Name, fl.Line(), "error", fmt.Sprintf("%s: flag %s=%q invalida (apenas 0 ou 1)", name, a.Name, v)))
			}
		}
		if cv, ok := fl.Attr("crafted"); ok && cv == "1" {
			nomPos := hasNom && nv > 0
			minPos := hasMin && mv > 0
			if nomPos || minPos {
				p := mkProb(RuleCraftedSpawn, name, t.Line(), "warning",
					fmt.Sprintf("%s: item crafted=\"1\" com nominal=%d e min=%d (itens craftados nao devem spawnar no mapa)", name, nv, mv))
				nNode, mNode := nom, minNode
				fixNom, fixMin := nomPos, minPos
				addFix(&p, Fix{
					ID:          fmt.Sprintf("%s:%s:%s", RuleCraftedSpawn, k, lower(name)),
					Description: "zerar nominal e min de " + name,
					FixGroup:    RuleCraftedSpawn,
				}, func(b *fixBatch) error {
					if fixNom && nNode != nil {
						if err := b.setText(file, nNode, "0"); err != nil {
							return err
						}
					}
					if fixMin && mNode != nil {
						if err := b.setText(file, mNode, "0"); err != nil {
							return err
						}
					}
					return nil
				})
				fs.add(p)
			}
		}
	}

	// lifetime > 0 (propoe valor padrao seguro via xmlpatch no rascunho)
	if lt := t.Child("lifetime"); lt != nil {
		if v, err := strconv.Atoi(lt.Text()); err != nil || v <= 0 {
			p := mkProb(RuleTypeInvalid, name+":lifetime", lt.Line(), "error", fmt.Sprintf("%s: lifetime invalido %q (precisa ser > 0)", name, lt.Text()))
			ltNode := lt
			addFix(&p, Fix{
				ID:             fmt.Sprintf("%s:lifetime:%s:%d", RuleTypeInvalid, k, t.Line()),
				Description:    fmt.Sprintf("definir lifetime=%s (padrao seguro) em %s", defaultSafeLifetime, name),
				FixGroup:       RuleTypeInvalid + ":lifetime",
				SuggestedValue: defaultSafeLifetime,
			}, func(b *fixBatch) error {
				return b.setText(file, ltNode, defaultSafeLifetime)
			})
			fs.add(p)
		}
	}

	// restock >= 0
	if rs := t.Child("restock"); rs != nil {
		if v, err := strconv.Atoi(rs.Text()); err != nil || v < 0 {
			p := mkProb(RuleTypeInvalid, name+":restock", rs.Line(), "error", fmt.Sprintf("%s: restock invalido %q (precisa ser >= 0)", name, rs.Text()))
			if err == nil && v < 0 {
				rNode := rs
				addFix(&p, Fix{
					ID:             fmt.Sprintf("%s:restock:%s:%d", RuleTypeInvalid, k, t.Line()),
					Description:    fmt.Sprintf("definir restock=0 em %s", name),
					FixGroup:       RuleTypeInvalid + ":restock",
					SuggestedValue: "0",
				}, func(b *fixBatch) error {
					return b.setText(file, rNode, "0")
				})
			}
			fs.add(p)
		}
	}

	// quantmin / quantmax: ambos -1 ou ambos em 0..100 com quantmin <= quantmax
	qminNode, qmaxNode := t.Child("quantmin"), t.Child("quantmax")
	switch {
	case qminNode != nil && qmaxNode != nil:
		qmin, e1 := strconv.Atoi(qminNode.Text())
		qmax, e2 := strconv.Atoi(qmaxNode.Text())
		switch {
		case e1 != nil || e2 != nil:
			fs.add(mkProb(RuleTypeInvalid, name+":quant", qminNode.Line(), "error",
				fmt.Sprintf("%s: quantmin=%q / quantmax=%q invalidos (precisam ser inteiros)", name, qminNode.Text(), qmaxNode.Text())))
		case qmin == -1 && qmax == -1:
			// valido: sem quantidade
		case qmin == -1 || qmax == -1:
			p := mkProb(RuleTypeInvalid, name+":quant", qminNode.Line(), "error",
				fmt.Sprintf("%s: quantmin (%d) e quantmax (%d) devem ser ambos -1 ou ambos entre 0 e 100", name, qmin, qmax))
			qn, qx := qminNode, qmaxNode
			addFix(&p, Fix{
				ID:             fmt.Sprintf("%s:quant_reset:%s:%d", RuleTypeInvalid, k, t.Line()),
				Description:    fmt.Sprintf("definir quantmin=-1 e quantmax=-1 em %s", name),
				FixGroup:       RuleTypeInvalid + ":quant_reset",
				SuggestedValue: "-1",
			}, func(b *fixBatch) error {
				if err := b.setText(file, qn, "-1"); err != nil {
					return err
				}
				return b.setText(file, qx, "-1")
			})
			fs.add(p)
		case qmin < 0 || qmin > 100 || qmax < 0 || qmax > 100:
			fs.add(mkProb(RuleTypeInvalid, name+":quant", qminNode.Line(), "error",
				fmt.Sprintf("%s: quantmin (%d) e quantmax (%d) fora da faixa 0..100", name, qmin, qmax)))
		case qmin > qmax:
			p := mkProb(RuleTypeInvalid, name+":quant", qminNode.Line(), "error",
				fmt.Sprintf("%s: quantmin (%d) maior que quantmax (%d)", name, qmin, qmax))
			qn, val := qminNode, strconv.Itoa(qmax)
			addFix(&p, Fix{
				ID:             fmt.Sprintf("%s:quant_order:%s:%d", RuleTypeInvalid, k, t.Line()),
				Description:    fmt.Sprintf("igualar quantmin a quantmax (%s) em %s", val, name),
				FixGroup:       RuleTypeInvalid + ":quant_order",
				SuggestedValue: val,
			}, func(b *fixBatch) error {
				return b.setText(file, qn, val)
			})
			fs.add(p)
		}
	case qminNode != nil:
		if v, err := strconv.Atoi(qminNode.Text()); err != nil || (v != -1 && (v < 0 || v > 100)) {
			fs.add(mkProb(RuleTypeInvalid, name+":quantmin", qminNode.Line(), "error",
				fmt.Sprintf("%s: quantmin invalido %q (precisa ser -1 ou 0..100)", name, qminNode.Text())))
		}
	case qmaxNode != nil:
		if v, err := strconv.Atoi(qmaxNode.Text()); err != nil || (v != -1 && (v < 0 || v > 100)) {
			fs.add(mkProb(RuleTypeInvalid, name+":quantmax", qmaxNode.Line(), "error",
				fmt.Sprintf("%s: quantmax invalido %q (precisa ser -1 ou 0..100)", name, qmaxNode.Text())))
		}
	}

	// cost em 0..100
	if c := t.Child("cost"); c != nil {
		if v, err := strconv.Atoi(c.Text()); err != nil || v < 0 || v > 100 {
			p := mkProb(RuleTypeInvalid, name+":cost", c.Line(), "error", fmt.Sprintf("%s: cost invalido %q (precisa estar em 0..100)", name, c.Text()))
			if err == nil {
				clamped := "0"
				if v > 100 {
					clamped = "100"
				}
				cNode := c
				addFix(&p, Fix{
					ID:             fmt.Sprintf("%s:cost:%s:%d", RuleTypeInvalid, k, t.Line()),
					Description:    fmt.Sprintf("ajustar cost para %s em %s", clamped, name),
					FixGroup:       RuleTypeInvalid + ":cost",
					SuggestedValue: clamped,
				}, func(b *fixBatch) error {
					return b.setText(file, cNode, clamped)
				})
			}
			fs.add(p)
		}
	}
}

func (fs *fileSet) checkClasses(rel string, types map[string]bool, match func(*xmlpatch.Node) bool, addRemove fixAdder) {
	d := fs.doc(rel)
	if d == nil {
		return
	}
	seen := map[string]bool{}
	isPresets := lower(rel) == randomPresetsFile
	for _, n := range d.Find(match) {
		name, _ := n.Attr("name")
		if name == "" || types[lower(name)] || seen[lower(name)] {
			continue
		}
		seen[lower(name)] = true
		var target *ProblemTarget
		if isPresets {
			owner := ""
			for cur := n.Parent; cur != nil; cur = cur.Parent {
				if cur.Name == "cargo" || cur.Name == "attachments" {
					owner, _ = cur.Attr("name")
					break
				}
			}
			q := owner
			if q == "" {
				q = name
			}
			target = &ProblemTarget{Screen: "presets", Label: "Presets", Params: map[string]string{"q": q, "item": name}}
		} else {
			owner := ""
			for cur := n; cur != nil; cur = cur.Parent {
				if cur.Name == "type" {
					owner, _ = cur.Attr("name")
					break
				}
			}
			q := owner
			if q == "" {
				q = name
			}
			target = &ProblemTarget{Screen: "attachments", Label: "Anexos e cargas", Params: map[string]string{"q": q, "item": name}}
		}
		p := Problem{
			Rule: RuleUnknownClass, Path: rel, Line: n.Line(), Severity: "warning",
			ItemKey: name,
			Message: fmt.Sprintf("classe %q nao aparece em nenhum arquivo de tipos", name),
			Target:  target,
		}
		file, node := rel, n
		addRemove(&p, Fix{
			ID:          fmt.Sprintf("remove:class:%s:%d", fs.key(rel), n.Line()),
			Description: fmt.Sprintf("remover <%s name=%q> de %s", n.Name, name, rel),
			FixGroup:    "remove:" + RuleUnknownClass,
		}, func(b *fixBatch) error {
			return b.removeNode(file, node)
		})
		fs.add(p)
	}
}

// isNonEventGroupRef identifica nomes de entidades de infectados/animais que nao sao grupos em cfgeventgroups.xml.
func isNonEventGroupRef(name string) bool {
	n := lower(strings.TrimSpace(name))
	for _, prefix := range []string{"zmbm", "zmbf", "animal", "infected", "ambient"} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

// isTerritoryEvent: eventos de animais e infectados nascem pelos territorios (env/*.xml), nao pelo cfgeventspawns.
func isTerritoryEvent(name string, ev *xmlpatch.Node) bool {
	if isNonEventGroupRef(name) {
		return true
	}
	if ch := ev.Child("children"); ch != nil {
		for _, c := range ch.ChildrenNamed("child") {
			if t, _ := c.Attr("type"); isNonEventGroupRef(t) {
				return true
			}
		}
	}
	return false
}

func (fs *fileSet) checkEvents(addFix, addRemove fixAdder) {
	sp := fs.doc(eventSpawnsFile)
	if sp == nil || sp.Root == nil {
		return
	}
	type evDoc struct {
		path string
		doc  *xmlpatch.Doc
	}
	var evDocs []evDoc
	for _, ef := range fs.ceFiles("events") {
		if d := fs.doc(ef); d != nil && d.Root != nil {
			evDocs = append(evDocs, evDoc{path: ef, doc: d})
		}
	}
	if len(evDocs) == 0 {
		return
	}
	spawns := map[string]bool{}
	for _, e := range sp.Root.ChildrenNamed("event") {
		if n, _ := e.Attr("name"); n != "" {
			spawns[lower(n)] = true
		}
	}
	events := map[string]bool{}
	for _, ed := range evDocs {
		for _, e := range ed.doc.Root.ChildrenNamed("event") {
			name, _ := e.Attr("name")
			if name == "" {
				continue
			}
			events[lower(name)] = true
			pos := e.Child("position")
			active := e.Child("active")
			nom := e.Child("nominal")
			if pos == nil || pos.Text() != "fixed" || (active != nil && active.Text() == "0") || (nom != nil && nom.Text() == "0") {
				continue
			}
			if !spawns[lower(name)] && !isTerritoryEvent(name, e) {
				fs.add(Problem{
					Rule: RuleEventNoSpawn, Path: ed.path, Line: e.Line(), Severity: "warning",
					ItemKey: name,
					Message: fmt.Sprintf("evento %q (position fixed) sem pontos em %s", name, eventSpawnsFile),
					Target:  &ProblemTarget{Screen: "events", Label: "Eventos", Params: map[string]string{"q": name}},
				})
			}
		}
	}
	for _, e := range sp.Root.ChildrenNamed("event") {
		name, _ := e.Attr("name")
		if name == "" || events[lower(name)] {
			continue
		}
		p := Problem{
			Rule: RuleOrphanSpawn, Path: eventSpawnsFile, Line: e.Line(), Severity: "warning",
			ItemKey: name,
			Message: fmt.Sprintf("pontos de spawn do evento %q, que nao existe em %s", name, eventsFile),
			Target:  &ProblemTarget{Screen: "map", Label: "Spawns no mapa", Params: map[string]string{"layer": "event", "event": name}},
		}
		node := e
		addFix(&p, Fix{
			ID:          RuleOrphanSpawn + ":" + lower(name),
			Description: "remover os pontos orfaos de " + name,
			FixGroup:    RuleOrphanSpawn,
		}, func(b *fixBatch) error {
			return b.removeNode(eventSpawnsFile, node)
		})
		addRemove(&p, Fix{
			ID:          fmt.Sprintf("remove:event_spawn:%s:%d", eventSpawnsFile, e.Line()),
			Description: fmt.Sprintf("remover pontos do evento %q em %s", name, eventSpawnsFile),
			FixGroup:    "remove:" + RuleOrphanSpawn,
		}, func(b *fixBatch) error {
			return b.removeNode(eventSpawnsFile, node)
		})
		fs.add(p)
	}
}

// checkEventGroups valida referencias de grupo em cfgeventspawns.xml contra cfgeventgroups.xml (spec §13.5 / CR-002).
// Ignora padroes de infectados e animais (ZmbM*, ZmbF*, Animal*, Infected*, Ambient*) sem gerar falsos positivos.
func (fs *fileSet) checkEventGroups() {
	sp := fs.doc(eventSpawnsFile)
	if sp == nil || sp.Root == nil {
		return
	}
	eg := fs.doc(eventGroupsFile)
	if fs.bad[fs.key(eventGroupsFile)] {
		return
	}
	groups := map[string]bool{}
	if eg != nil && eg.Root != nil {
		for _, g := range eg.Root.ChildrenNamed("group") {
			if n, _ := g.Attr("name"); n != "" {
				groups[lower(n)] = true
			}
		}
	}
	reported := map[string]bool{}
	checkRef := func(evName, ref string, line int) {
		ref = strings.TrimSpace(ref)
		if ref == "" || isNonEventGroupRef(ref) || groups[lower(ref)] {
			return
		}
		rk := lower(evName) + "|" + lower(ref)
		if reported[rk] {
			return
		}
		reported[rk] = true
		fs.add(Problem{
			Rule: RuleEventGroupMissing, Path: eventSpawnsFile, Line: line, Severity: "warning",
			ItemKey: evName + ":" + ref,
			Message: fmt.Sprintf("evento %q referencia grupo %q inexistente em %s", evName, ref, eventGroupsFile),
			Target:  &ProblemTarget{Screen: "map", Label: "Spawns no mapa", Params: map[string]string{"layer": "event", "event": evName}},
		})
	}
	for _, ev := range sp.Root.ChildrenNamed("event") {
		evName, _ := ev.Attr("name")
		for _, pos := range ev.ChildrenNamed("pos") {
			if g, ok := pos.Attr("group"); ok && g != "" {
				checkRef(evName, g, pos.Line())
			}
		}
		for _, g := range ev.ChildrenNamed("group") {
			if gn, ok := g.Attr("name"); ok && gn != "" {
				checkRef(evName, gn, g.Line())
			}
		}
	}
}

// checkWeather valida limites, timelimits, changelimits, thresholds e storm em cfgweather.xml (spec §13.5 / CR-002).
func (fs *fileSet) checkWeather() {
	w := fs.doc(weatherFile)
	if w == nil || w.Root == nil {
		return
	}
	weatherTarget := func(channel, field string) *ProblemTarget {
		params := map[string]string{"channel": channel}
		if field != "" {
			params["field"] = field
		}
		return &ProblemTarget{Screen: "weather", Label: "Clima", Params: params}
	}
	parseFloat := func(chName string, n *xmlpatch.Node, attr string) (float64, bool, bool) {
		raw, ok := n.Attr(attr)
		if !ok {
			return 0, false, true
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			field := n.Name
			if chName == "storm" {
				field = ""
			}
			itemKey := chName + "." + n.Name + "." + attr
			if chName == "storm" {
				itemKey = "storm." + attr
			}
			fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: n.Line(), Severity: "error",
				ItemKey: itemKey,
				Message: fmt.Sprintf("%s: atributo %s=%q invalido (precisa ser numero)", n.Name, attr, raw),
				Target:  weatherTarget(chName, field)})
			return 0, true, false
		}
		return v, true, true
	}
	checkRange := func(chName string, n *xmlpatch.Node, hasLo bool, lo float64, hasHi bool, hi float64) {
		if n == nil {
			return
		}
		minV, hasMin, okMin := parseFloat(chName, n, "min")
		maxV, hasMax, okMax := parseFloat(chName, n, "max")
		if !okMin || !okMax {
			return
		}
		checkBound := func(attr string, v float64) {
			if (hasLo && v < lo) || (hasHi && v > hi) {
				var faixa string
				switch {
				case hasLo && hasHi:
					faixa = fmt.Sprintf("[%.2f, %.2f]", lo, hi)
				case hasLo:
					faixa = fmt.Sprintf(">= %.2f", lo)
				default:
					faixa = fmt.Sprintf("<= %.2f", hi)
				}
				fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: n.Line(), Severity: "error",
					ItemKey: chName + "." + n.Name + "." + attr,
					Message: fmt.Sprintf("%s.%s: %s=%g fora da faixa permitida (%s)", chName, n.Name, attr, v, faixa),
					Target:  weatherTarget(chName, n.Name)})
			}
		}
		if hasMin {
			checkBound("min", minV)
		}
		if hasMax {
			checkBound("max", maxV)
		}
		if hasMin && hasMax && minV > maxV {
			fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: n.Line(), Severity: "error",
				ItemKey: chName + "." + n.Name + ".min_gt_max",
				Message: fmt.Sprintf("%s.%s: min (%g) maior que max (%g)", chName, n.Name, minV, maxV),
				Target:  weatherTarget(chName, n.Name)})
		}
	}

	type chanSpec struct {
		name               string
		limHasLo, limHasHi bool
		limLo, limHi       float64
		chgHasLo, chgHasHi bool
		chgLo, chgHi       float64
		thrHasLo, thrHasHi bool
		thrLo, thrHi       float64
	}
	const piBound = math.Pi + 0.01
	specs := []chanSpec{
		{"overcast", true, true, 0, 1, true, true, 0, 1, true, true, 0, 1},
		{"fog", true, true, 0, 1, true, true, 0, 1, true, true, 0, 1},
		{"rain", true, true, 0, 1, true, true, 0, 1, true, true, 0, 1},
		{"snowfall", true, true, 0, 1, true, true, 0, 1, true, true, 0, 1},
		{"windMagnitude", true, false, 0, 0, true, false, 0, 0, true, false, 0, 0},
		{"windDirection", true, true, -piBound, piBound, false, false, 0, 0, false, false, 0, 0},
	}
	for _, sp := range specs {
		ch := w.Root.Child(sp.name)
		if ch == nil {
			continue
		}
		checkRange(sp.name, ch.Child("limits"), sp.limHasLo, sp.limLo, sp.limHasHi, sp.limHi)
		checkRange(sp.name, ch.Child("timelimits"), true, 0, false, 0)
		checkRange(sp.name, ch.Child("changelimits"), sp.chgHasLo, sp.chgLo, sp.chgHasHi, sp.chgHi)
		if thr := ch.Child("thresholds"); thr != nil {
			checkRange(sp.name, thr, sp.thrHasLo, sp.thrLo, sp.thrHasHi, sp.thrHi)
			if endV, hasEnd, okEnd := parseFloat(sp.name, thr, "end"); hasEnd && okEnd && endV < 0 {
				fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: thr.Line(), Severity: "error",
					ItemKey: sp.name + ".thresholds.end",
					Message: fmt.Sprintf("%s.thresholds: end=%g negativo (precisa ser >= 0)", sp.name, endV),
					Target:  weatherTarget(sp.name, "thresholds")})
			}
		}
	}
	if st := w.Root.Child("storm"); st != nil {
		for _, attr := range []string{"density", "threshold"} {
			if v, has, ok := parseFloat("storm", st, attr); has && ok && (v < 0 || v > 1) {
				fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: st.Line(), Severity: "error",
					ItemKey: "storm." + attr,
					Message: fmt.Sprintf("storm: %s=%g fora da faixa [0, 1]", attr, v),
					Target:  weatherTarget("storm", "")})
			}
		}
		if v, has, ok := parseFloat("storm", st, "timeout"); has && ok && v < 0 {
			fs.add(Problem{Rule: RuleWeatherInvalid, Path: weatherFile, Line: st.Line(), Severity: "error",
				ItemKey: "storm.timeout",
				Message: fmt.Sprintf("storm: timeout=%g negativo (precisa ser >= 0)", v),
				Target:  weatherTarget("storm", "")})
		}
	}
}

func (fs *fileSet) checkCoords(rel string, size float64, addRemove fixAdder) {
	d := fs.doc(rel)
	if d == nil {
		return
	}
	coordTarget := func(n *xmlpatch.Node, xs, zs string) (*ProblemTarget, string) {
		params := map[string]string{"x": xs, "z": zs}
		scope := ""
		if lower(rel) == playerSpawnsFile {
			params["layer"] = "player"
			for cur := n.Parent; cur != nil; cur = cur.Parent {
				if cur.Name == "fresh" || cur.Name == "hop" || cur.Name == "travel" {
					params["section"] = cur.Name
					scope = cur.Name
					break
				}
			}
		} else {
			params["layer"] = "event"
			for cur := n.Parent; cur != nil; cur = cur.Parent {
				if cur.Name == "event" {
					if evName, _ := cur.Attr("name"); evName != "" {
						params["event"] = evName
						scope = evName
					}
					break
				}
			}
		}
		return &ProblemTarget{Screen: "map", Label: "Spawns no mapa", Params: params}, scope
	}
	coordCounts := map[string]int{}
	for _, n := range d.Find(func(n *xmlpatch.Node) bool { return n.Name == "pos" }) {
		xs, okx := n.Attr("x")
		zs, okz := n.Attr("z")
		if !okx || !okz {
			continue
		}
		x, e1 := strconv.ParseFloat(xs, 64)
		z, e2 := strconv.ParseFloat(zs, 64)
		var msg string
		switch {
		case e1 != nil || e2 != nil:
			msg = fmt.Sprintf("coordenada invalida x=%q z=%q", xs, zs)
		case x < 0 || z < 0 || x > size || z > size:
			msg = fmt.Sprintf("coordenada x=%s z=%s fora do mapa (0..%.0f)", xs, zs, size)
		default:
			continue
		}
		target, scope := coordTarget(n, xs, zs)
		baseKey := xs + "," + zs
		if scope != "" {
			baseKey = scope + ":" + baseKey
		}
		lk := lower(baseKey)
		coordCounts[lk]++
		itemKey := baseKey
		if coordCounts[lk] > 1 {
			itemKey = fmt.Sprintf("%s#%d", baseKey, coordCounts[lk])
		}
		p := Problem{Rule: RuleOutOfWorld, Path: rel, Line: n.Line(), Severity: "error", ItemKey: itemKey, Message: msg, Target: target}
		file, node := rel, n
		addRemove(&p, Fix{
			ID:          fmt.Sprintf("remove:pos:%s:%d", fs.key(rel), n.Line()),
			Description: fmt.Sprintf("remover coordenada invalida (linha %d) de %s", n.Line(), rel),
			FixGroup:    "remove:" + RuleOutOfWorld,
		}, func(b *fixBatch) error {
			return b.removeNode(file, node)
		})
		fs.add(p)
	}
}

// ---------------- correcoes ----------------

type pendingRemoval struct {
	file string
	node *xmlpatch.Node
}

type pendingTextEdit struct {
	file string
	node *xmlpatch.Node
	text string
}

type pendingAppend struct {
	file   string
	parent *xmlpatch.Node
	frags  []string
	seen   map[string]bool
}

type pendingLimit struct {
	child string
	value string
}

// fixBatch junta as edicoes das correcoes escolhidas, um editor por arquivo.
type fixBatch struct {
	fs          *fileSet
	editors     map[string]*xmlpatch.Editor
	order       []string
	created     map[string][]byte // arquivos novos
	regs        map[string]string // registros novos em cfgeconomycore: path -> tipo
	limits      map[string][]pendingLimit
	limitSeen   map[string]bool
	limitOrder  []string
	removedSet  map[*xmlpatch.Node]bool
	removals    []pendingRemoval
	textEdits   map[*xmlpatch.Node]pendingTextEdit
	textOrder   []*xmlpatch.Node
	appends     map[*xmlpatch.Node]*pendingAppend
	appendOrder []*xmlpatch.Node
}

func (b *fixBatch) removeNode(rel string, node *xmlpatch.Node) error {
	if node == nil {
		return nil
	}
	if _, err := b.editor(rel); err != nil {
		return err
	}
	if b.removedSet == nil {
		b.removedSet = map[*xmlpatch.Node]bool{}
	}
	if b.removedSet[node] {
		return nil
	}
	b.removedSet[node] = true
	b.removals = append(b.removals, pendingRemoval{file: rel, node: node})
	return nil
}

func (b *fixBatch) setText(rel string, node *xmlpatch.Node, text string) error {
	if node == nil {
		return nil
	}
	if _, err := b.editor(rel); err != nil {
		return err
	}
	if b.textEdits == nil {
		b.textEdits = map[*xmlpatch.Node]pendingTextEdit{}
	}
	if _, exists := b.textEdits[node]; !exists {
		b.textOrder = append(b.textOrder, node)
	}
	b.textEdits[node] = pendingTextEdit{file: rel, node: node, text: text}
	return nil
}

// appendChild acumula fragmentos a inserir no mesmo no pai para coalescer num unico AppendChild
// por pai (evitando xmlpatch.ErrOverlap em tags vazias como <types/> ou <usageflags/>).
func (b *fixBatch) appendChild(rel string, parent *xmlpatch.Node, fragment string) error {
	if parent == nil || fragment == "" {
		return nil
	}
	if _, err := b.editor(rel); err != nil {
		return err
	}
	if b.appends == nil {
		b.appends = map[*xmlpatch.Node]*pendingAppend{}
	}
	pa, exists := b.appends[parent]
	if !exists {
		pa = &pendingAppend{file: rel, parent: parent, seen: map[string]bool{}}
		b.appends[parent] = pa
		b.appendOrder = append(b.appendOrder, parent)
	}
	if pa.seen[fragment] {
		return nil
	}
	pa.seen[fragment] = true
	pa.frags = append(pa.frags, fragment)
	return nil
}

func (b *fixBatch) hasRemovedAncestor(node *xmlpatch.Node) bool {
	for cur := node.Parent; cur != nil; cur = cur.Parent {
		if b.removedSet[cur] {
			return true
		}
	}
	return false
}

func (b *fixBatch) flushNodeEdits() error {
	for _, r := range b.removals {
		if b.hasRemovedAncestor(r.node) {
			continue
		}
		e, err := b.editor(r.file)
		if err != nil {
			return err
		}
		e.Remove(r.node)
	}
	for _, node := range b.textOrder {
		if b.removedSet[node] || b.hasRemovedAncestor(node) {
			continue
		}
		te := b.textEdits[node]
		e, err := b.editor(te.file)
		if err != nil {
			return err
		}
		e.SetText(te.node, te.text)
	}
	return nil
}

func (b *fixBatch) flushAppends() error {
	for _, parent := range b.appendOrder {
		if b.removedSet[parent] || b.hasRemovedAncestor(parent) {
			continue
		}
		pa := b.appends[parent]
		if len(pa.frags) == 0 {
			continue
		}
		e, err := b.editor(pa.file)
		if err != nil {
			return err
		}
		e.AppendChild(pa.parent, strings.Join(pa.frags, "\n"))
	}
	return nil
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
	if _, err := b.editor(economyCore); err != nil {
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
				if err := b.appendChild(economyCore, target, f); err != nil {
					return err
				}
			}
			continue
		}
		frag := fmt.Sprintf("<ce folder=\"%s\">\n    %s\n</ce>", xmlpatch.EscapeAttr(folder, '"'), strings.Join(files, "\n    "))
		if err := b.appendChild(economyCore, d.Root, frag); err != nil {
			return err
		}
	}
	return nil
}

// addLimit acrescenta <child name=v/> a lista de cfglimitsdefinition.xml (coalescido no flushLimits).
func (b *fixBatch) addLimit(list, child, v string) error {
	if _, err := b.editor(limitsFile); err != nil {
		return err
	}
	if b.limits == nil {
		b.limits = map[string][]pendingLimit{}
		b.limitSeen = map[string]bool{}
	}
	dk := list + "|" + child + "|" + lower(v)
	if b.limitSeen[dk] {
		return nil
	}
	b.limitSeen[dk] = true
	if _, ok := b.limits[list]; !ok {
		b.limitOrder = append(b.limitOrder, list)
	}
	b.limits[list] = append(b.limits[list], pendingLimit{child: child, value: v})
	return nil
}

func (b *fixBatch) flushLimits() error {
	if len(b.limits) == 0 {
		return nil
	}
	if _, err := b.editor(limitsFile); err != nil {
		return err
	}
	d := b.fs.doc(limitsFile)
	for _, list := range b.limitOrder {
		items := b.limits[list]
		var frags []string
		for _, it := range items {
			frags = append(frags, fmt.Sprintf(`<%s name="%s"/>`, it.child, xmlpatch.EscapeAttr(it.value, '"')))
		}
		if parent := d.Root.Child(list); parent != nil {
			for _, frag := range frags {
				if err := b.appendChild(limitsFile, parent, frag); err != nil {
					return err
				}
			}
			continue
		}
		block := fmt.Sprintf("<%s>\n    %s\n</%s>", list, strings.Join(frags, "\n    "), list)
		if err := b.appendChild(limitsFile, d.Root, block); err != nil {
			return err
		}
	}
	return nil
}

// ApplyFixes aplica as correcoes escolhidas (pelos ids devolvidos em Validate) como alteracoes do
// rascunho, sem tocar no disco (spec §13.5). Devolve o draft_rev novo e os arquivos alterados.
func (s *Service) ApplyFixes(ctx context.Context, id string, ids []string, expectRev int64, by string) (int64, []string, error) {
	return s.applyFixes(ctx, id, ids, "", expectRev, by)
}

// ApplyFixGroup aplica em lote atomico todas as correcoes nao pendentes pertencentes ao mesmo
// grupo de equivalencia (fix_group), sem tocar no disco e evitando xmlpatch.ErrOverlap.
func (s *Service) ApplyFixGroup(ctx context.Context, id, fixGroup string, expectRev int64, by string) (int64, []string, error) {
	fixGroup = strings.TrimSpace(fixGroup)
	if fixGroup == "" {
		return 0, nil, cli.Codef(cli.ExitUsage, "fix_group obrigatorio")
	}
	return s.applyFixes(ctx, id, nil, fixGroup, expectRev, by)
}

func (s *Service) applyFixes(ctx context.Context, id string, ids []string, fixGroup string, expectRev int64, by string) (int64, []string, error) {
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
	fixes, probs, err := s.validate(ctx, fs)
	if err != nil {
		return 0, nil, err
	}
	selected := append([]string(nil), ids...)
	if fixGroup != "" {
		matched := 0
		for _, p := range probs {
			if p.Deferred {
				continue
			}
			if p.Fix != nil && p.Fix.FixGroup == fixGroup {
				selected = append(selected, p.Fix.ID)
				matched++
			}
			if p.Remove != nil && p.Remove.FixGroup == fixGroup {
				selected = append(selected, p.Remove.ID)
				matched++
			}
		}
		if matched == 0 {
			return 0, nil, cli.Codef(cli.ExitConflict, "content: nenhuma correcao disponivel para o grupo %q (revalide)", fixGroup)
		}
	}
	b := &fixBatch{fs: fs, editors: map[string]*xmlpatch.Editor{}, created: map[string][]byte{}}
	seenID := map[string]bool{}
	for _, fid := range selected {
		if seenID[fid] {
			continue
		}
		seenID[fid] = true
		f, ok := fixes[fid]
		if !ok {
			return 0, nil, cli.Codef(cli.ExitConflict, "content: correcao %q nao se aplica mais (revalide)", fid)
		}
		if err := f(b); err != nil {
			return 0, nil, err
		}
	}
	if err := b.flushRegs(); err != nil {
		return 0, nil, err
	}
	if err := b.flushLimits(); err != nil {
		return 0, nil, err
	}
	if err := b.flushNodeEdits(); err != nil {
		return 0, nil, err
	}
	if err := b.flushAppends(); err != nil {
		return 0, nil, err
	}
	out := map[string][]byte{}
	for _, k := range b.order {
		if b.editors[k].Len() == 0 {
			continue
		}
		data, err := b.editors[k].Apply()
		if err != nil {
			if errors.Is(err, xmlpatch.ErrOverlap) {
				return 0, nil, cli.Codef(cli.ExitConflict, "content: conflito ao combinar edicoes em %s (%v)", k, err)
			}
			return 0, nil, err
		}
		out[k] = data
	}
	for k, data := range b.created {
		out[k] = data
	}
	if len(out) == 0 {
		return expectRev, []string{}, nil
	}
	return s.saveBatch(ctx, id, out, expectRev, by)
}

// ---------------- regras pendentes ----------------

// ListDeferredProblems devolve todas as regras marcadas como pendentes para a instancia.
func (s *Service) ListDeferredProblems(ctx context.Context, id string) ([]ValidatorPendingRule, error) {
	if _, err := s.instance(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.Store.R.ListValidatorPendingRules(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]ValidatorPendingRule, 0, len(rows))
	for _, r := range rows {
		out = append(out, ValidatorPendingRule{
			Fingerprint: r.Fingerprint,
			Rule:        r.Rule,
			FilePath:    r.FilePath,
			ItemKey:     r.ItemKey,
			Reason:      r.Reason,
			MarkedBy:    r.MarkedBy,
			MarkedAt:    r.MarkedAt,
		})
	}
	return out, nil
}

// DeferProblem marca um problema atual do validador como pendente na instancia para permitir
// publicacao controlada. Erros de sintaxe XML/JSON (RuleSyntax) sao sempre recusados (ExitUsage).
func (s *Service) DeferProblem(ctx context.Context, id string, req DeferProblemRequest, by string) (ValidatorPendingRule, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return ValidatorPendingRule{}, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return ValidatorPendingRule{}, err
	}
	fp := strings.TrimSpace(req.Fingerprint)
	if fp == "" {
		return ValidatorPendingRule{}, cli.Codef(cli.ExitUsage, "fingerprint obrigatorio")
	}
	if strings.EqualFold(strings.TrimSpace(req.Rule), RuleSyntax) {
		return ValidatorPendingRule{}, cli.Codef(cli.ExitUsage, "erros de sintaxe (%s) nao podem ser marcados como pendentes", RuleSyntax)
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 500 {
		return ValidatorPendingRule{}, cli.Codef(cli.ExitUsage, "motivo excede 500 caracteres")
	}

	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return ValidatorPendingRule{}, err
	}
	_, probs, err := s.validate(ctx, fs)
	if err != nil {
		return ValidatorPendingRule{}, err
	}
	var found *Problem
	for i := range probs {
		if probs[i].Fingerprint == fp {
			found = &probs[i]
			break
		}
	}
	if found == nil {
		return ValidatorPendingRule{}, cli.Codef(cli.ExitConflict, "content: problema %q nao encontrado na validacao atual (revalide)", fp)
	}
	if found.Rule == RuleSyntax {
		return ValidatorPendingRule{}, cli.Codef(cli.ExitUsage, "erros de sintaxe (%s) nao podem ser marcados como pendentes", RuleSyntax)
	}

	now := s.now().UnixMilli()
	if err := s.Store.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  id,
		Fingerprint: fp,
		Rule:        found.Rule,
		FilePath:    found.Path,
		ItemKey:     found.ItemKey,
		Reason:      reason,
		MarkedBy:    by,
		MarkedAt:    now,
	}); err != nil {
		return ValidatorPendingRule{}, fmt.Errorf("content: marcando regra pendente: %w", err)
	}
	return ValidatorPendingRule{
		Fingerprint: fp,
		Rule:        found.Rule,
		FilePath:    found.Path,
		ItemKey:     found.ItemKey,
		Reason:      reason,
		MarkedBy:    by,
		MarkedAt:    now,
	}, nil
}

// DeferProblems marca um lote de problemas atuais do validador como pendentes na instancia,
// de forma 100% atomica (por defer_group, lista de fingerprints ou lista explicita de itens).
// Se qualquer item do lote for erro de sintaxe XML/JSON (RuleSyntax), todo o lote e rejeitado
// com ExitUsage (HTTP 400) sem persistir nenhuma linha.
func (s *Service) DeferProblems(ctx context.Context, id string, req DeferProblemsRequest, by string) (DeferProblemsResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return DeferProblemsResult{}, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return DeferProblemsResult{}, err
	}

	deferGroup := strings.TrimSpace(req.DeferGroup)
	hasGroup := deferGroup != ""
	hasFPs := len(req.Fingerprints) > 0
	hasItems := len(req.Items) > 0
	selectors := 0
	for _, has := range []bool{hasGroup, hasFPs, hasItems} {
		if has {
			selectors++
		}
	}
	if selectors == 0 {
		return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "informe defer_group, fingerprints ou items")
	}
	if selectors > 1 {
		return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "informe apenas um seletor: defer_group, fingerprints ou items")
	}

	batchReason := strings.TrimSpace(req.Reason)
	if len(batchReason) > 500 {
		return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "motivo excede 500 caracteres")
	}
	if hasGroup && strings.EqualFold(deferGroup, RuleSyntax) {
		return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "erros de sintaxe (%s) nao podem ser marcados como pendentes", RuleSyntax)
	}

	type requestedEntry struct {
		fp     string
		reason string
	}
	var requested []requestedEntry
	if hasFPs {
		seen := map[string]bool{}
		for _, raw := range req.Fingerprints {
			fp := strings.TrimSpace(raw)
			if fp == "" {
				return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "fingerprint vazio na lista de pendencias")
			}
			if seen[fp] {
				continue
			}
			seen[fp] = true
			requested = append(requested, requestedEntry{fp: fp, reason: batchReason})
		}
	} else if hasItems {
		seen := map[string]bool{}
		for _, it := range req.Items {
			if strings.EqualFold(strings.TrimSpace(it.Rule), RuleSyntax) {
				return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "erros de sintaxe (%s) nao podem ser marcados como pendentes", RuleSyntax)
			}
			r := strings.TrimSpace(it.Reason)
			if len(r) > 500 {
				return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "motivo excede 500 caracteres")
			}
			if r == "" {
				r = batchReason
			}
			fp := strings.TrimSpace(it.Fingerprint)
			if fp == "" {
				rule := strings.TrimSpace(it.Rule)
				filePath := strings.TrimSpace(it.FilePath)
				if rule == "" || filePath == "" {
					return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "item de pendencia exige fingerprint ou rule e file_path")
				}
				fp = problemFingerprint(rule, filePath, it.ItemKey)
			}
			if seen[fp] {
				continue
			}
			seen[fp] = true
			requested = append(requested, requestedEntry{fp: fp, reason: r})
		}
	}

	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return DeferProblemsResult{}, err
	}
	_, probs, err := s.validate(ctx, fs)
	if err != nil {
		return DeferProblemsResult{}, err
	}

	type targetEntry struct {
		prob   Problem
		reason string
	}
	var targets []targetEntry
	if hasGroup {
		seen := map[string]bool{}
		for _, p := range probs {
			if p.Rule == RuleSyntax || p.DeferGroup != deferGroup {
				continue
			}
			if seen[p.Fingerprint] {
				continue
			}
			seen[p.Fingerprint] = true
			r := batchReason
			if r == "" && p.Deferred && p.DeferReason != "" {
				r = p.DeferReason
			}
			targets = append(targets, targetEntry{prob: p, reason: r})
		}
		if len(targets) == 0 {
			return DeferProblemsResult{}, cli.Codef(cli.ExitConflict, "content: nenhum problema disponivel para o grupo %q (revalide)", deferGroup)
		}
	} else {
		probsByFP := make(map[string]Problem, len(probs))
		for _, p := range probs {
			if _, exists := probsByFP[p.Fingerprint]; !exists {
				probsByFP[p.Fingerprint] = p
			}
		}
		// Primeiro passo: rejeita com 400 (ExitUsage) se QUALQUER item do lote for erro de sintaxe.
		for _, item := range requested {
			if p, ok := probsByFP[item.fp]; ok && p.Rule == RuleSyntax {
				return DeferProblemsResult{}, cli.Codef(cli.ExitUsage, "erros de sintaxe (%s) nao podem ser marcados como pendentes", RuleSyntax)
			}
		}
		targets = make([]targetEntry, 0, len(requested))
		for _, item := range requested {
			p, ok := probsByFP[item.fp]
			if !ok {
				return DeferProblemsResult{}, cli.Codef(cli.ExitConflict, "content: problema %q nao encontrado na validacao atual (revalide)", item.fp)
			}
			r := item.reason
			if r == "" && p.Deferred && p.DeferReason != "" {
				r = p.DeferReason
			}
			targets = append(targets, targetEntry{prob: p, reason: r})
		}
	}

	now := s.now().UnixMilli()
	deferred := make([]ValidatorPendingRule, 0, len(targets))
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		for _, t := range targets {
			if err := q.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
				InstanceID:  id,
				Fingerprint: t.prob.Fingerprint,
				Rule:        t.prob.Rule,
				FilePath:    t.prob.Path,
				ItemKey:     t.prob.ItemKey,
				Reason:      t.reason,
				MarkedBy:    by,
				MarkedAt:    now,
			}); err != nil {
				return err
			}
			deferred = append(deferred, ValidatorPendingRule{
				Fingerprint: t.prob.Fingerprint,
				Rule:        t.prob.Rule,
				FilePath:    t.prob.Path,
				ItemKey:     t.prob.ItemKey,
				Reason:      t.reason,
				MarkedBy:    by,
				MarkedAt:    now,
			})
		}
		return nil
	})
	if err != nil {
		return DeferProblemsResult{}, fmt.Errorf("content: marcando regras pendentes em lote: %w", err)
	}
	return DeferProblemsResult{
		DeferGroup: deferGroup,
		Count:      len(deferred),
		Deferred:   deferred,
	}, nil
}

// UndeferProblem remove a marcacao de pendente de um problema na instancia.
func (s *Service) UndeferProblem(ctx context.Context, id, fingerprint string) (bool, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return false, err
	}
	defer leave()

	if _, err := s.instance(ctx, id); err != nil {
		return false, err
	}
	fp := strings.TrimSpace(fingerprint)
	if fp == "" {
		return false, cli.Codef(cli.ExitUsage, "fingerprint obrigatorio")
	}
	n, err := s.Store.W.DeleteValidatorPendingRule(ctx, dbq.DeleteValidatorPendingRuleParams{
		InstanceID:  id,
		Fingerprint: fp,
	})
	if err != nil {
		return false, fmt.Errorf("content: desmarcando regra pendente: %w", err)
	}
	return n > 0, nil
}

// UndeferProblems remove atomicamente a marcacao de pendente para um conjunto de problemas
// selecionados por defer_group, fingerprints ou fingerprint unitario.
func (s *Service) UndeferProblems(ctx context.Context, id string, req UndeferProblemsRequest) (UndeferProblemsResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return UndeferProblemsResult{}, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return UndeferProblemsResult{}, err
	}

	singleFP := strings.TrimSpace(req.Fingerprint)
	deferGroup := strings.TrimSpace(req.DeferGroup)
	hasSingle := singleFP != ""
	hasGroup := deferGroup != ""
	hasFPs := len(req.Fingerprints) > 0
	selectors := 0
	for _, has := range []bool{hasSingle, hasGroup, hasFPs} {
		if has {
			selectors++
		}
	}
	if selectors == 0 {
		return UndeferProblemsResult{}, cli.Codef(cli.ExitUsage, "informe defer_group ou fingerprints")
	}
	if selectors > 1 {
		return UndeferProblemsResult{}, cli.Codef(cli.ExitUsage, "informe apenas um seletor: defer_group, fingerprints ou fingerprint")
	}

	var targetFPs []string
	switch {
	case hasSingle:
		targetFPs = []string{singleFP}
	case hasFPs:
		seen := map[string]bool{}
		for _, raw := range req.Fingerprints {
			fp := strings.TrimSpace(raw)
			if fp == "" {
				return UndeferProblemsResult{}, cli.Codef(cli.ExitUsage, "fingerprint vazio na lista de desmarcacao")
			}
			if seen[fp] {
				continue
			}
			seen[fp] = true
			targetFPs = append(targetFPs, fp)
		}
	case hasGroup:
		fs, err := s.newFileSet(ctx, inst)
		if err != nil {
			return UndeferProblemsResult{}, err
		}
		_, probs, err := s.validate(ctx, fs)
		if err != nil {
			return UndeferProblemsResult{}, err
		}
		seen := map[string]bool{}
		for _, p := range probs {
			if p.Rule == RuleSyntax || !p.Deferred || p.DeferGroup != deferGroup {
				continue
			}
			if seen[p.Fingerprint] {
				continue
			}
			seen[p.Fingerprint] = true
			targetFPs = append(targetFPs, p.Fingerprint)
		}
	}

	removed := []string{}
	if len(targetFPs) > 0 {
		err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
			for _, fp := range targetFPs {
				n, err := q.DeleteValidatorPendingRule(ctx, dbq.DeleteValidatorPendingRuleParams{
					InstanceID:  id,
					Fingerprint: fp,
				})
				if err != nil {
					return err
				}
				if n > 0 {
					removed = append(removed, fp)
				}
			}
			return nil
		})
		if err != nil {
			return UndeferProblemsResult{}, fmt.Errorf("content: desmarcando regras pendentes em lote: %w", err)
		}
	}
	return UndeferProblemsResult{
		DeferGroup:          deferGroup,
		RemovedCount:        len(removed),
		RemovedFingerprints: removed,
	}, nil
}
