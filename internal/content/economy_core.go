package content

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Tipos de arquivo CE suportados em <ce><file type="..."/> do DayZ.
var validCEFileTypes = map[string]bool{
	"types":          true,
	"spawnabletypes": true,
	"globals":        true,
	"economy":        true,
	"events":         true,
	"messages":       true,
}

// RootClassEntry representa uma entrada <rootclass> dentro de <classes> em cfgeconomycore.xml.
type RootClassEntry struct {
	Name            string `json:"name"`
	ReportMemoryLOD string `json:"reportMemoryLOD,omitempty"`
	Act             string `json:"act,omitempty"`
	Line            int    `json:"line,omitempty"`
}

// EconomyCoreFileEntry descreve um <file> dentro de <ce folder="..."> em cfgeconomycore.xml.
type EconomyCoreFileEntry struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	InDraft   bool   `json:"in_draft"`
	ItemCount int    `json:"item_count,omitempty"`
	Line      int    `json:"line,omitempty"`
}

// EconomyCoreFolder representa um bloco <ce folder="..."> em cfgeconomycore.xml.
type EconomyCoreFolder struct {
	Folder string                 `json:"folder"`
	Line   int                    `json:"line,omitempty"`
	Files  []EconomyCoreFileEntry `json:"files"`
}

// EconomyCoreChainSummary resume a cadeia efetiva de ResolveCE para exibicao na tela Economy Core.
type EconomyCoreChainSummary struct {
	TotalTypes     int             `json:"total_types"`
	TypesFiles     []CEFile        `json:"types_files"`
	DuplicateCount int             `json:"duplicate_count"`
	OverrideCount  int             `json:"override_count"`
	Duplicates     []TypeDuplicate `json:"duplicates"`
	Overrides      []TypeOverride  `json:"overrides"`
}

// EconomyCoreModPendingProblem descreve um achado RuleModNoEconomy do Validador associado
// a um mod candidato, reutilizando exatamente o mesmo fingerprint de Validate/Publish.
type EconomyCoreModPendingProblem struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule"`
	FilePath    string `json:"file_path"`
	ItemKey     string `json:"item_key,omitempty"`
	DeferGroup  string `json:"defer_group,omitempty"`
	Deferred    bool   `json:"deferred"`
	DeferredBy  string `json:"deferred_by,omitempty"`
	DeferredAt  int64  `json:"deferred_at,omitempty"`
	DeferReason string `json:"defer_reason,omitempty"`
}

// EconomyCoreModCandidate representa um mod ativo com arquivos *types*.xml disponiveis para
// inclusao/consolidacao em um unico arquivo XML na Central Economy.
type EconomyCoreModCandidate struct {
	ModID           string                         `json:"mod_id"`
	ModName         string                         `json:"mod_name"`
	SourceFiles     []string                       `json:"source_files"`
	TotalItems      int                            `json:"total_items"`
	MissingItems    int                            `json:"missing_items"`
	TargetFolder    string                         `json:"target_folder"`
	SuggestedFile   string                         `json:"suggested_file"`
	RegisteredPath  string                         `json:"registered_path,omitempty"`
	Deferred        bool                           `json:"deferred"`
	DeferredCount   int                            `json:"deferred_count,omitempty"`
	DeferredBy      string                         `json:"deferred_by,omitempty"`
	DeferredAt      int64                          `json:"deferred_at,omitempty"`
	DeferReason     string                         `json:"defer_reason,omitempty"`
	DeferGroup      string                         `json:"defer_group,omitempty"`
	Fingerprints    []string                       `json:"fingerprints,omitempty"`
	PendingProblems []EconomyCoreModPendingProblem `json:"pending_problems,omitempty"`
}

// EconomyCoreView e a visao efetiva (disco + rascunho) de cfgeconomycore.xml.
type EconomyCoreView struct {
	DraftRev      int64                     `json:"draft_rev"`
	Exists        bool                      `json:"exists"`
	InDraft       bool                      `json:"in_draft"`
	RootClasses   []RootClassEntry          `json:"rootclasses"`
	CEFolders     []EconomyCoreFolder       `json:"ce_folders"`
	Chain         EconomyCoreChainSummary   `json:"chain"`
	ModCandidates []EconomyCoreModCandidate `json:"mod_candidates,omitempty"`
	Warnings      []string                  `json:"warnings"`
}

// EconomyCoreCERequest adiciona ou remove um <file> em <ce folder="..."> no rascunho.
type EconomyCoreCERequest struct {
	Action   string `json:"action"` // "add" ou "remove"
	Folder   string `json:"folder"`
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	DraftRev int64  `json:"draft_rev"`
}

// RootClassRequest adiciona, atualiza ou remove um <rootclass> dentro de <classes> no rascunho.
type RootClassRequest struct {
	Action          string `json:"action"` // "add", "update", "delete"
	Name            string `json:"name"`
	ReportMemoryLOD string `json:"reportMemoryLOD,omitempty"`
	Act             string `json:"act,omitempty"`
	DraftRev        int64  `json:"draft_rev"`
}

// EconomyCoreMutationResult e o resultado de uma alteracao em cfgeconomycore.xml no rascunho.
type EconomyCoreMutationResult struct {
	DraftRev int64    `json:"draft_rev"`
	Files    []string `json:"files"`
}

// SplitTypesRequest move ou copia itens selecionados para um arquivo modular de tipos no rascunho.
type SplitTypesRequest struct {
	SourceFile   string   `json:"source_file"`
	Classnames   []string `json:"classnames"`
	TargetFolder string   `json:"target_folder"`
	TargetFile   string   `json:"target_file"`
	Mode         string   `json:"mode"` // "move" ou "copy"
	DraftRev     int64    `json:"draft_rev"`
}

// SplitTypesResult descreve o resultado atomico do Type Splitter no rascunho.
type SplitTypesResult struct {
	DraftRev   int64    `json:"draft_rev"`
	Files      []string `json:"files"`
	TargetPath string   `json:"target_path"`
	Mode       string   `json:"mode"`
	Count      int      `json:"count"`
}

// ImportModTypesRequest consolida os <type> de um mod ativo em um unico arquivo XML no rascunho
// e garante seu registro em cfgeconomycore.xml.
type ImportModTypesRequest struct {
	ModID        string `json:"mod_id"`
	TargetFolder string `json:"target_folder"`
	TargetFile   string `json:"target_file"`
	DraftRev     int64  `json:"draft_rev"`
}

// ImportModTypesResult descreve o resultado atomico da consolidacao de types de um mod no rascunho.
type ImportModTypesResult struct {
	DraftRev     int64    `json:"draft_rev"`
	Files        []string `json:"files"`
	TargetPath   string   `json:"target_path"`
	AddedCount   int      `json:"added_count"`
	SkippedCount int      `json:"skipped_count"`
	Merged       bool     `json:"merged"`
}

var protectedModImportFiles = map[string]bool{
	baseTypes:            true,
	economyCore:          true,
	limitsFile:           true,
	limitsUserFile:       true,
	eventsFile:           true,
	globalsFile:          true,
	economyFile:          true,
	messagesFile:         true,
	spawnableFile:        true,
	randomPresetsFile:    true,
	eventSpawnsFile:      true,
	eventGroupsFile:      true,
	weatherFile:          true,
	playerSpawnsFile:     true,
	"cfgenvironment.xml": true,
	"cfggameplay.json":   true,
}

func validateCEType(raw string) (string, error) {
	t := lower(strings.TrimSpace(raw))
	if !validCEFileTypes[t] {
		return "", cli.Codef(cli.ExitUsage, "tipo de arquivo CE invalido: %q (aceitos: types, spawnabletypes, globals, economy, events, messages)", raw)
	}
	return t, nil
}

// validateCEPath valida rigorosamente folder e name relativos a missao (sem path traversal,
// sem caminhos absolutos, sem separadores no nome do arquivo e exigindo extensao .xml).
func validateCEPath(rawFolder, rawName string) (folder, name, fullKey string, err error) {
	folder = strings.TrimSpace(rawFolder)
	if strings.ContainsRune(folder, '\\') {
		return "", "", "", bad("pasta %q nao pode conter '\\'", rawFolder)
	}
	folder = strings.TrimSuffix(folder, "/")
	if folder != "" {
		if _, err := CleanRelPath(folder); err != nil {
			return "", "", "", err
		}
	}

	name = strings.TrimSpace(rawName)
	if name == "" {
		return "", "", "", bad("nome do arquivo vazio")
	}
	if strings.ContainsAny(name, `/\`) {
		return "", "", "", bad("nome do arquivo %q nao pode conter separadores de pasta", rawName)
	}
	if _, err := CleanRelPath(name); err != nil {
		return "", "", "", err
	}
	if !strings.HasSuffix(lower(name), ".xml") {
		return "", "", "", cli.Codef(cli.ExitUsage, "arquivo CE %q deve ter extensao .xml", name)
	}

	combined := name
	if folder != "" {
		combined = folder + "/" + name
	}
	fullKey, err = CleanRelPath(combined)
	if err != nil {
		return "", "", "", err
	}
	return folder, name, fullKey, nil
}

// EconomyCore le cfgeconomycore.xml e a cadeia CE efetiva (disco + rascunho).
func (s *Service) EconomyCore(ctx context.Context, id string) (EconomyCoreView, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return EconomyCoreView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return EconomyCoreView{}, err
	}

	chain := fs.resolveCE()
	typesFiles := chain.FilesOfType("types")
	if typesFiles == nil {
		typesFiles = []CEFile{}
	}
	out := EconomyCoreView{
		RootClasses: []RootClassEntry{},
		CEFolders:   []EconomyCoreFolder{},
		Chain: EconomyCoreChainSummary{
			TotalTypes:     len(chain.Types),
			TypesFiles:     typesFiles,
			DuplicateCount: len(chain.Duplicates),
			OverrideCount:  len(chain.Overrides),
			Duplicates:     chain.Duplicates,
			Overrides:      chain.Overrides,
		},
		Warnings: []string{},
	}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}
	_, out.InDraft = fs.draft[fs.key(economyCore)]

	doc := fs.doc(economyCore)
	if doc == nil || doc.Root == nil {
		if fs.bad[fs.key(economyCore)] {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s esta malformado", economyCore))
		}
		cands, err := s.economyCoreModCandidates(ctx, fs, chain)
		if err != nil {
			return EconomyCoreView{}, err
		}
		out.ModCandidates = cands
		return out, nil
	}
	out.Exists = true

	if classes := doc.Root.Child("classes"); classes != nil {
		for _, rc := range classes.ChildrenNamed("rootclass") {
			name, _ := rc.Attr("name")
			if strings.TrimSpace(name) == "" {
				continue
			}
			lod, _ := rc.Attr("reportMemoryLOD")
			act, _ := rc.Attr("act")
			out.RootClasses = append(out.RootClasses, RootClassEntry{
				Name:            name,
				ReportMemoryLOD: lod,
				Act:             act,
				Line:            rc.Line(),
			})
		}
	}

	for _, ce := range doc.Root.ChildrenNamed("ce") {
		folder, _ := ce.Attr("folder")
		entry := EconomyCoreFolder{Folder: folder, Line: ce.Line(), Files: []EconomyCoreFileEntry{}}
		for _, f := range ce.ChildrenNamed("file") {
			fname, _ := f.Attr("name")
			if strings.TrimSpace(fname) == "" {
				continue
			}
			ftyp := lower(strings.TrimSpace(fileType(f)))
			rel := fs.key(ceJoinPath(folder, fname))
			_, inDraft := fs.draft[rel]
			fe := EconomyCoreFileEntry{
				Name:    fname,
				Type:    ftyp,
				Path:    rel,
				Exists:  fs.exists(rel),
				InDraft: inDraft,
				Line:    f.Line(),
			}
			if ftyp == "types" && fe.Exists {
				if td := fs.doc(rel); td != nil && td.Root != nil {
					fe.ItemCount = len(td.Root.ChildrenNamed("type"))
				}
			}
			entry.Files = append(entry.Files, fe)
		}
		out.CEFolders = append(out.CEFolders, entry)
	}

	cands, err := s.economyCoreModCandidates(ctx, fs, chain)
	if err != nil {
		return EconomyCoreView{}, err
	}
	out.ModCandidates = cands
	return out, nil
}

func (s *Service) economyCoreModCandidates(ctx context.Context, fs *fileSet, chain CEChain) ([]EconomyCoreModCandidate, error) {
	mfs, err := s.modTypesFiles(ctx, fs.inst)
	if err != nil {
		return nil, fmt.Errorf("content: listando mods para economy core: %w", err)
	}
	if len(mfs) == 0 {
		return nil, nil
	}
	pendingRows, err := s.Store.R.ListValidatorPendingRules(ctx, fs.inst.ID)
	if err != nil {
		return nil, fmt.Errorf("content: listando pendencias do validador: %w", err)
	}
	pendingByFP := make(map[string]dbq.ValidatorPendingRule, len(pendingRows))
	for _, pr := range pendingRows {
		pendingByFP[pr.Fingerprint] = pr
	}

	inMission := map[string]bool{}
	for _, rt := range chain.Types {
		if k := strings.ToLower(strings.TrimSpace(rt.Name)); k != "" {
			inMission[k] = true
		}
	}
	baseNames, ceTargets := fs.registeredCETypeTargets()
	usedPaths := fs.usedCEPaths("custom")

	groups := groupModTypesFiles(mfs)
	out := make([]EconomyCoreModCandidate, 0, len(groups))
	for _, mg := range groups {
		total, missing := collectModGroupItems(mg, inMission)
		if total == 0 {
			continue
		}
		srcFiles := make([]string, 0, len(mg.Files))
		for _, mf := range mg.Files {
			srcFiles = append(srcFiles, mf.Rel)
		}
		label := mg.ModName
		if label == "" {
			label = "@" + mg.ModID
		}
		cand := EconomyCoreModCandidate{
			ModID:        mg.ModID,
			ModName:      label,
			SourceFiles:  srcFiles,
			TotalItems:   total,
			MissingItems: len(missing),
			TargetFolder: "custom",
		}
		reg := findRegisteredModGroupTarget(fs, mg, baseNames, ceTargets)
		if reg != nil {
			cand.RegisteredPath = reg.path
			dir, base := path.Dir(reg.path), path.Base(reg.path)
			if dir == "." {
				dir = ""
			}
			cand.TargetFolder = dir
			cand.SuggestedFile = base
		} else {
			cand.SuggestedFile = resolveModFileName("custom", mg.ModName, mg.ModID, usedPaths)
		}

		// Enriquecimento de pendencias sincronizado com checkModItems / Validate / Publish.
		if len(missing) > 0 {
			var pendingProbs []EconomyCoreModPendingProblem
			if reg != nil {
				deferGroup := fmt.Sprintf("%s:insert:%s", RuleModNoEconomy, reg.path)
				cand.DeferGroup = deferGroup
				pendingProbs = make([]EconomyCoreModPendingProblem, 0, len(missing))
				for _, item := range missing {
					fp := problemFingerprint(RuleModNoEconomy, reg.path, item.name)
					pp := EconomyCoreModPendingProblem{
						Fingerprint: fp,
						Rule:        RuleModNoEconomy,
						FilePath:    reg.path,
						ItemKey:     item.name,
						DeferGroup:  deferGroup,
					}
					if pr, ok := pendingByFP[fp]; ok {
						pp.Deferred = true
						pp.DeferredBy = pr.MarkedBy
						pp.DeferredAt = pr.MarkedAt
						pp.DeferReason = pr.Reason
					}
					pendingProbs = append(pendingProbs, pp)
				}
			} else {
				modPath := modGroupPath(mg)
				deferGroup := RuleModNoEconomy + ":import"
				fp := problemFingerprint(RuleModNoEconomy, modPath, mg.ModID)
				cand.DeferGroup = deferGroup
				pp := EconomyCoreModPendingProblem{
					Fingerprint: fp,
					Rule:        RuleModNoEconomy,
					FilePath:    modPath,
					ItemKey:     mg.ModID,
					DeferGroup:  deferGroup,
				}
				if pr, ok := pendingByFP[fp]; ok {
					pp.Deferred = true
					pp.DeferredBy = pr.MarkedBy
					pp.DeferredAt = pr.MarkedAt
					pp.DeferReason = pr.Reason
				}
				pendingProbs = []EconomyCoreModPendingProblem{pp}
			}

			fps := make([]string, 0, len(pendingProbs))
			deferredCount := 0
			var latestAt int64
			var latestBy, latestReason string
			for _, pp := range pendingProbs {
				fps = append(fps, pp.Fingerprint)
				if pp.Deferred {
					deferredCount++
					if deferredCount == 1 || pp.DeferredAt >= latestAt {
						latestAt = pp.DeferredAt
						latestBy = pp.DeferredBy
						latestReason = pp.DeferReason
					}
				}
			}
			cand.PendingProblems = pendingProbs
			cand.Fingerprints = fps
			cand.DeferredCount = deferredCount
			cand.Deferred = len(pendingProbs) > 0 && deferredCount == len(pendingProbs)
			if deferredCount > 0 {
				cand.DeferredBy = latestBy
				cand.DeferredAt = latestAt
				cand.DeferReason = latestReason
			}
		}

		out = append(out, cand)
	}
	return out, nil
}

// SaveEconomyCoreCE adiciona ou remove um <file name="..." type="..."/> dentro de <ce folder="...">
// em cfgeconomycore.xml no rascunho via xmlpatch.
func (s *Service) SaveEconomyCoreCE(ctx context.Context, id string, req EconomyCoreCERequest, by string) (EconomyCoreMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	defer leave()

	action := lower(strings.TrimSpace(req.Action))
	if action != "add" && action != "remove" {
		return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "acao invalida: %q (use add ou remove)", req.Action)
	}
	folder, name, targetKey, err := validateCEPath(req.Folder, req.Name)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	var typ string
	if action == "add" {
		if typ, err = validateCEType(req.Type); err != nil {
			return EconomyCoreMutationResult{}, err
		}
	} else if strings.TrimSpace(req.Type) != "" {
		if typ, err = validateCEType(req.Type); err != nil {
			return EconomyCoreMutationResult{}, err
		}
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}

	editors := map[string]*xmlpatch.Editor{}
	created := map[string][]byte{}

	doc := fs.doc(economyCore)
	if action == "add" {
		if doc == nil {
			if fs.bad[fs.key(economyCore)] {
				return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			body := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<economycore>\n    <ce folder=\"%s\">\n        <file name=\"%s\" type=\"%s\"/>\n    </ce>\n</economycore>\n",
				xmlpatch.EscapeAttr(folder, '"'), xmlpatch.EscapeAttr(name, '"'), typ)
			created[fs.key(economyCore)] = []byte(body)
		} else {
			if doc.Root == nil {
				return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			// Rejeita registro duplicado do mesmo caminho e tipo
			for _, r := range fs.registered() {
				if fs.key(r.Path) == targetKey && lower(strings.TrimSpace(fileType(r.Node))) == typ {
					return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "arquivo %s (tipo %s) ja esta registrado em %s", targetKey, typ, economyCore)
				}
			}
			ed := doc.Edit()
			appendCEFile(ed, doc.Root, folder, name, typ)
			editors[fs.key(economyCore)] = ed
		}
	} else {
		if doc == nil || doc.Root == nil {
			return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", economyCore)
		}
		var matchedCE, matchedFile *xmlpatch.Node
		for _, ce := range doc.Root.ChildrenNamed("ce") {
			cf, _ := ce.Attr("folder")
			for _, f := range ce.ChildrenNamed("file") {
				fn, _ := f.Attr("name")
				if fs.key(ceJoinPath(cf, fn)) != targetKey {
					continue
				}
				if typ != "" && lower(strings.TrimSpace(fileType(f))) != typ {
					continue
				}
				matchedCE, matchedFile = ce, f
				break
			}
			if matchedFile != nil {
				break
			}
		}
		if matchedFile == nil {
			return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "registro %s nao encontrado em %s", targetKey, economyCore)
		}
		ed := doc.Edit()
		if len(matchedCE.Children) == 1 {
			ed.Remove(matchedCE)
		} else {
			ed.Remove(matchedFile)
		}
		editors[fs.key(economyCore)] = ed
	}

	outputs, err := s.applyPatchBatch(editors, created)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	return EconomyCoreMutationResult{DraftRev: rev, Files: files}, nil
}

func appendCEFile(ed *xmlpatch.Editor, root *xmlpatch.Node, folder, name, typ string) {
	fileFrag := fmt.Sprintf(`<file name="%s" type="%s"/>`, xmlpatch.EscapeAttr(name, '"'), xmlpatch.EscapeAttr(typ, '"'))
	normFolder := strings.Trim(strings.ReplaceAll(folder, `\`, "/"), "/")
	if normFolder == "." {
		normFolder = ""
	}
	for _, ce := range root.ChildrenNamed("ce") {
		f, _ := ce.Attr("folder")
		cf := strings.Trim(strings.ReplaceAll(f, `\`, "/"), "/")
		if cf == "." {
			cf = ""
		}
		if strings.EqualFold(cf, normFolder) {
			ed.AppendChild(ce, fileFrag)
			return
		}
	}
	ceFrag := fmt.Sprintf("<ce folder=\"%s\">\n    %s\n</ce>", xmlpatch.EscapeAttr(folder, '"'), fileFrag)
	ed.AppendChild(root, ceFrag)
}

func validateRootClassAttr(val, label string) (string, error) {
	val = strings.TrimSpace(val)
	if val == "" {
		return "", nil
	}
	if !defNameRe.MatchString(val) {
		return "", cli.Codef(cli.ExitUsage, "atributo %s invalido: %q", label, val)
	}
	return val, nil
}

// SaveRootClass adiciona, atualiza ou remove um <rootclass> dentro de <classes> em
// cfgeconomycore.xml no rascunho via xmlpatch, preservando o restante do arquivo byte a byte.
func (s *Service) SaveRootClass(ctx context.Context, id string, req RootClassRequest, by string) (EconomyCoreMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	defer leave()

	action := lower(strings.TrimSpace(req.Action))
	if action != "add" && action != "update" && action != "delete" {
		return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "acao invalida: %q (use add, update ou delete)", req.Action)
	}
	name, err := checkDefName(req.Name)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	lod, err := validateRootClassAttr(req.ReportMemoryLOD, "reportMemoryLOD")
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	act, err := validateRootClassAttr(req.Act, "act")
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}

	doc := fs.doc(economyCore)
	if doc == nil || doc.Root == nil {
		return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao pode ser editado (inexistente ou malformado)", economyCore)
	}

	classes := doc.Root.Child("classes")
	var existing *xmlpatch.Node
	if classes != nil {
		for _, rc := range classes.ChildrenNamed("rootclass") {
			if v, _ := rc.Attr("name"); strings.EqualFold(strings.TrimSpace(v), name) {
				existing = rc
				break
			}
		}
	}

	ed := doc.Edit()
	switch action {
	case "add":
		if existing != nil {
			return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "rootclass %q ja existe em %s", name, economyCore)
		}
		var attrs []string
		attrs = append(attrs, fmt.Sprintf(`name="%s"`, xmlpatch.EscapeAttr(name, '"')))
		if lod != "" {
			attrs = append(attrs, fmt.Sprintf(`reportMemoryLOD="%s"`, xmlpatch.EscapeAttr(lod, '"')))
		}
		if act != "" {
			attrs = append(attrs, fmt.Sprintf(`act="%s"`, xmlpatch.EscapeAttr(act, '"')))
		}
		frag := "<rootclass " + strings.Join(attrs, " ") + "/>"
		if classes != nil {
			ed.AppendChild(classes, frag)
		} else {
			ed.AppendChild(doc.Root, fmt.Sprintf("<classes>\n    %s\n</classes>", frag))
		}
	case "update":
		if existing == nil {
			return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "rootclass %q nao encontrado em %s", name, economyCore)
		}
		if lod != "" {
			ed.SetAttr(existing, "reportMemoryLOD", lod)
		} else if _, had := existing.Attr("reportMemoryLOD"); had {
			ed.RemoveAttr(existing, "reportMemoryLOD")
		}
		if act != "" {
			ed.SetAttr(existing, "act", act)
		} else if _, had := existing.Attr("act"); had {
			ed.RemoveAttr(existing, "act")
		}
	case "delete":
		if existing == nil {
			return EconomyCoreMutationResult{}, cli.Codef(cli.ExitUsage, "rootclass %q nao encontrado em %s", name, economyCore)
		}
		ed.Remove(existing)
	}

	outputs, err := s.applyPatchBatch(map[string]*xmlpatch.Editor{fs.key(economyCore): ed}, nil)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return EconomyCoreMutationResult{}, err
	}
	return EconomyCoreMutationResult{DraftRev: rev, Files: files}, nil
}

// dedentTypeBlock extrai o XML bruto de um <type>, removendo o recuo comum da linha de abertura
// das linhas subsequentes para reindentacao limpa ao criar ou anexar no destino.
func dedentTypeBlock(doc *xmlpatch.Doc, n *xmlpatch.Node) string {
	start, end := n.Span()
	raw := strings.ReplaceAll(string(doc.Src[start:end]), "\r\n", "\n")
	indent := doc.Indent(n)
	if indent == "" {
		return raw
	}
	lines := strings.Split(raw, "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = strings.TrimPrefix(lines[i], indent)
	}
	return strings.Join(lines, "\n")
}

func indentFragment(frag, indent, nl string) string {
	lines := strings.Split(strings.ReplaceAll(frag, "\r\n", "\n"), "\n")
	for i := range lines {
		if lines[i] != "" {
			lines[i] = indent + lines[i]
		}
	}
	return strings.Join(lines, nl)
}

// SplitTypes extrai (move ou copia) um conjunto de <type> de source_file para target_folder/target_file
// dentro do rascunho e registra automaticamente o destino em cfgeconomycore.xml via xmlpatch.
// Operacao 100% atomica em 2 fases via applyPatchBatch + saveBatch; nunca toca o disco.
func (s *Service) SplitTypes(ctx context.Context, id string, req SplitTypesRequest, by string) (SplitTypesResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return SplitTypesResult{}, err
	}
	defer leave()

	mode := lower(strings.TrimSpace(req.Mode))
	if mode != "move" && mode != "copy" {
		return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "modo invalido: %q (use move ou copy)", req.Mode)
	}
	srcKey, err := CleanRelPath(strings.TrimSpace(req.SourceFile))
	if err != nil {
		return SplitTypesResult{}, err
	}
	folder, name, targetKey, err := validateCEPath(req.TargetFolder, req.TargetFile)
	if err != nil {
		return SplitTypesResult{}, err
	}
	if srcKey == targetKey {
		return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "arquivo de destino deve ser diferente do arquivo de origem (%s)", srcKey)
	}
	if len(req.Classnames) == 0 {
		return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "selecione ao menos um item para o Type Splitter")
	}

	// Deduplica nomes solicitados mantendo a ordem
	wanted := make([]string, 0, len(req.Classnames))
	seenWanted := map[string]bool{}
	for _, raw := range req.Classnames {
		cn := strings.TrimSpace(raw)
		if cn == "" {
			continue
		}
		lk := lower(cn)
		if !seenWanted[lk] {
			seenWanted[lk] = true
			wanted = append(wanted, cn)
		}
	}
	if len(wanted) == 0 {
		return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "selecione ao menos um item valido para o Type Splitter")
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return SplitTypesResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return SplitTypesResult{}, err
	}

	srcDoc := fs.doc(srcKey)
	if srcDoc == nil || srcDoc.Root == nil || srcDoc.Root.Name != "types" {
		return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "arquivo de origem %s inexistente ou nao e um XML <types> valido", srcKey)
	}

	srcIndex := map[string]*xmlpatch.Node{}
	for _, t := range srcDoc.Root.ChildrenNamed("type") {
		if n, _ := t.Attr("name"); n != "" {
			lk := lower(strings.TrimSpace(n))
			if _, exists := srcIndex[lk]; !exists {
				srcIndex[lk] = t
			}
		}
	}

	nodes := make([]*xmlpatch.Node, 0, len(wanted))
	frags := make([]string, 0, len(wanted))
	for _, cn := range wanted {
		node, ok := srcIndex[lower(cn)]
		if !ok {
			return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "item %q nao encontrado em %s", cn, srcKey)
		}
		nodes = append(nodes, node)
		frags = append(frags, dedentTypeBlock(srcDoc, node))
	}

	editors := map[string]*xmlpatch.Editor{}
	created := map[string][]byte{}

	// 1. Destino: cria novo arquivo ou anexa via xmlpatch (rejeitando duplicatas existentes no destino)
	if fs.exists(targetKey) {
		dstDoc := fs.doc(targetKey)
		if dstDoc == nil || dstDoc.Root == nil || dstDoc.Root.Name != "types" {
			return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "arquivo de destino %s nao e um XML <types> valido", targetKey)
		}
		existingDst := map[string]bool{}
		for _, t := range dstDoc.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" {
				existingDst[lower(strings.TrimSpace(n))] = true
			}
		}
		for _, cn := range wanted {
			if existingDst[lower(cn)] {
				return SplitTypesResult{}, cli.Codef(cli.ExitConflict, "item %q ja existe no arquivo de destino %s", cn, targetKey)
			}
		}
		dstEd := dstDoc.Edit()
		for _, frag := range frags {
			dstEd.AppendChild(dstDoc.Root, frag)
		}
		editors[targetKey] = dstEd
	} else {
		nl := srcDoc.Newline
		if nl == "" {
			nl = "\n"
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + nl)
		b.WriteString("<types>" + nl)
		for _, frag := range frags {
			b.WriteString(indentFragment(frag, "    ", nl))
			b.WriteString(nl)
		}
		b.WriteString("</types>" + nl)
		created[targetKey] = []byte(b.String())
	}

	// 2. Origem: em modo "move", remove os blocos <type> selecionados via xmlpatch
	if mode == "move" {
		srcEd := srcDoc.Edit()
		for _, n := range nodes {
			srcEd.Remove(n)
		}
		editors[srcKey] = srcEd
	}

	// 3. Registro em cfgeconomycore.xml (sem duplicar se ja registrado)
	alreadyRegistered := false
	for _, r := range fs.registered() {
		if fs.key(r.Path) == targetKey && lower(strings.TrimSpace(fileType(r.Node))) == "types" {
			alreadyRegistered = true
			break
		}
	}
	if !alreadyRegistered {
		ecKey := fs.key(economyCore)
		ecDoc := fs.doc(economyCore)
		if ecDoc == nil {
			if fs.bad[ecKey] {
				return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			body := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<economycore>\n    <ce folder=\"%s\">\n        <file name=\"%s\" type=\"types\"/>\n    </ce>\n</economycore>\n",
				xmlpatch.EscapeAttr(folder, '"'), xmlpatch.EscapeAttr(name, '"'))
			created[ecKey] = []byte(body)
		} else {
			if ecDoc.Root == nil {
				return SplitTypesResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			ecEd := ecDoc.Edit()
			appendCEFile(ecEd, ecDoc.Root, folder, name, "types")
			editors[ecKey] = ecEd
		}
	}

	// 4. Fase atomica: gera todos os bytes em memoria e grava numa unica transacao SQLite
	outputs, err := s.applyPatchBatch(editors, created)
	if err != nil {
		return SplitTypesResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return SplitTypesResult{}, err
	}
	return SplitTypesResult{
		DraftRev:   rev,
		Files:      files,
		TargetPath: targetKey,
		Mode:       mode,
		Count:      len(nodes),
	}, nil
}

// ImportModTypes consolida todos os <type> dos arquivos *types*.xml de um mod ativo em um unico
// arquivo XML no rascunho (com nome editavel e validado), fazendo merge seguro sem duplicar
// classnames ja presentes e garantindo apenas um registro em cfgeconomycore.xml.
func (s *Service) ImportModTypes(ctx context.Context, id string, req ImportModTypesRequest, by string) (ImportModTypesResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	defer leave()

	modID := strings.TrimSpace(req.ModID)
	if modID == "" {
		return ImportModTypesResult{}, cli.Codef(cli.ExitUsage, "mod_id obrigatorio")
	}
	folder, name, targetKey, err := validateCEPath(req.TargetFolder, req.TargetFile)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	if protectedModImportFiles[strings.ToLower(targetKey)] {
		return ImportModTypesResult{}, cli.Codef(cli.ExitConflict, "arquivo protegido %s nao pode ser sobrescrito por importacao de mod", targetKey)
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return ImportModTypesResult{}, err
	}

	allMFs, err := s.modTypesFiles(ctx, inst)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	var modFiles []modTypesFile
	for _, mf := range allMFs {
		if mf.ModID == modID {
			modFiles = append(modFiles, mf)
		}
	}
	if len(modFiles) == 0 {
		return ImportModTypesResult{}, cli.Codef(cli.ExitUsage, "mod %q nao possui arquivos de tipos ativos nesta instancia", modID)
	}

	// Confere se o destino ja esta registrado em cfgeconomycore.xml com outro tipo.
	alreadyRegistered := false
	for _, r := range fs.registered() {
		if fs.key(r.Path) != targetKey {
			continue
		}
		ft := lower(strings.TrimSpace(fileType(r.Node)))
		if ft != "types" {
			return ImportModTypesResult{}, cli.Codef(cli.ExitConflict, "arquivo %s ja esta registrado como tipo %q em %s", targetKey, ft, economyCore)
		}
		alreadyRegistered = true
	}

	// Coleta classnames ja presentes na cadeia CE e no proprio arquivo de destino (se existir).
	chain := fs.resolveCE()
	existingNames := map[string]bool{}
	for _, rt := range chain.Types {
		if k := strings.ToLower(strings.TrimSpace(rt.Name)); k != "" {
			existingNames[k] = true
		}
	}

	var dstDoc *xmlpatch.Doc
	merged := false
	if fs.exists(targetKey) {
		dstDoc = fs.doc(targetKey)
		if dstDoc == nil || dstDoc.Root == nil || dstDoc.Root.Name != "types" {
			return ImportModTypesResult{}, cli.Codef(cli.ExitConflict, "arquivo de destino %s ja existe e nao e um XML <types> valido", targetKey)
		}
		for _, t := range dstDoc.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" {
				existingNames[strings.ToLower(strings.TrimSpace(n))] = true
			}
		}
		merged = true
	}

	var missingNames []string
	seenInMod := map[string]bool{}
	skipped := 0
	for _, mf := range modFiles {
		for _, t := range mf.Types {
			n := strings.TrimSpace(t.Name)
			if n == "" {
				continue
			}
			ln := strings.ToLower(n)
			if seenInMod[ln] {
				continue
			}
			seenInMod[ln] = true
			if existingNames[ln] {
				skipped++
				continue
			}
			missingNames = append(missingNames, n)
		}
	}

	if len(missingNames) == 0 && merged && alreadyRegistered {
		return ImportModTypesResult{}, cli.Codef(cli.ExitConflict, "todos os %d itens do mod ja constam na economia (%s)", skipped, targetKey)
	}

	toAdd, err := extractModTypeFragments(modFiles, missingNames)
	if err != nil {
		return ImportModTypesResult{}, err
	}

	editors := map[string]*xmlpatch.Editor{}
	created := map[string][]byte{}

	if merged {
		if len(toAdd) > 0 {
			dstEd := dstDoc.Edit()
			// Unica chamada AppendChild evita xmlpatch.ErrOverlap mesmo em <types/> vazio.
			dstEd.AppendChild(dstDoc.Root, strings.Join(toAdd, "\n"))
			editors[targetKey] = dstEd
		}
	} else {
		created[targetKey] = buildConsolidatedTypesXML(toAdd)
	}

	if !alreadyRegistered {
		ecKey := fs.key(economyCore)
		ecDoc := fs.doc(economyCore)
		if ecDoc == nil {
			if fs.bad[ecKey] {
				return ImportModTypesResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			body := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<economycore>\n    <ce folder=\"%s\">\n        <file name=\"%s\" type=\"types\"/>\n    </ce>\n</economycore>\n",
				xmlpatch.EscapeAttr(folder, '"'), xmlpatch.EscapeAttr(name, '"'))
			created[ecKey] = []byte(body)
		} else {
			if ecDoc.Root == nil {
				return ImportModTypesResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", economyCore)
			}
			ecEd := ecDoc.Edit()
			appendCEFile(ecEd, ecDoc.Root, folder, name, "types")
			editors[ecKey] = ecEd
		}
	}

	outputs, err := s.applyPatchBatch(editors, created)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	rev, files, err := s.saveBatch(ctx, id, outputs, req.DraftRev, by)
	if err != nil {
		return ImportModTypesResult{}, err
	}
	return ImportModTypesResult{
		DraftRev:     rev,
		Files:        files,
		TargetPath:   targetKey,
		AddedCount:   len(toAdd),
		SkippedCount: skipped,
		Merged:       merged,
	}, nil
}
