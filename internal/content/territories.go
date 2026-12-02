package content

import (
	"context"
	"fmt"
	"math"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

const envConfigFile = "cfgenvironment.xml"

// TerritoryZone representa um elemento <zone .../> dentro de um <territory> em env/*_territories.xml.
type TerritoryZone struct {
	GroupIndex int     `json:"group_index"`
	ZoneIndex  int     `json:"zone_index"`
	Name       string  `json:"name"`
	SMin       int     `json:"smin"`
	SMax       int     `json:"smax"`
	DMin       int     `json:"dmin"`
	DMax       int     `json:"dmax"`
	X          float64 `json:"x"`
	Z          float64 `json:"z"`
	R          float64 `json:"r"`
	Line       int     `json:"line,omitempty"`
}

// TerritoryGroup representa um elemento <territory color="..."> em env/*_territories.xml.
type TerritoryGroup struct {
	Index    int             `json:"index"`
	ColorRaw string          `json:"color_raw,omitempty"`
	ColorHex string          `json:"color_hex"`
	Line     int             `json:"line,omitempty"`
	Zones    []TerritoryZone `json:"zones"`
}

// EnvTerritoryDef representa uma declaracao <territory type="..." name="..." behavior="..."> em cfgenvironment.xml.
type EnvTerritoryDef struct {
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Behavior string   `json:"behavior,omitempty"`
	Usables  []string `json:"usables"`
	Category string   `json:"category"` // "infected", "wolves", "bears", "fauna"
}

// TerritoryFile representa um arquivo env/*_territories.xml descoberto na missao ou no rascunho.
type TerritoryFile struct {
	Path       string           `json:"path"`
	Name       string           `json:"name"`
	Category   string           `json:"category"` // "infected", "wolves", "bears", "fauna"
	Registered bool             `json:"registered"`
	InDraft    bool             `json:"in_draft"`
	ColorHex   string           `json:"color_hex"`
	ZoneCount  int              `json:"zone_count"`
	Groups     []TerritoryGroup `json:"groups"`
	Warnings   []string         `json:"warnings,omitempty"`
}

// TerritoriesView e a resposta de leitura de Ambiente e Territorios (cfgenvironment.xml + env/*_territories.xml).
type TerritoriesView struct {
	DraftRev         int64             `json:"draft_rev"`
	World            string            `json:"world"`
	WorldSize        float64           `json:"world_size"`
	WorldSizeSource  string            `json:"world_size_source"`
	HasMapImage      bool              `json:"has_map_image"`
	HasEnvConfig     bool              `json:"has_env_config"`
	EnvConfigInDraft bool              `json:"env_config_in_draft"`
	Definitions      []EnvTerritoryDef `json:"definitions"`
	Files            []TerritoryFile   `json:"files"`
	Warnings         []string          `json:"warnings"`
}

// SaveTerritoryZoneRequest adiciona, edita ou remove um elemento <zone .../> em env/*_territories.xml no rascunho.
type SaveTerritoryZoneRequest struct {
	Action     string  `json:"action"` // "add", "update", "delete"
	File       string  `json:"file"`
	GroupIndex int     `json:"group_index"`
	ZoneIndex  int     `json:"zone_index"`
	Name       string  `json:"name"`
	SMin       int     `json:"smin"`
	SMax       int     `json:"smax"`
	DMin       int     `json:"dmin"`
	DMax       int     `json:"dmax"`
	X          float64 `json:"x"`
	Z          float64 `json:"z"`
	R          float64 `json:"r"`
	DraftRev   int64   `json:"draft_rev"`
}

// TerritoryMutationResult e o retorno de SaveTerritoryZone.
type TerritoryMutationResult struct {
	DraftRev   int64    `json:"draft_rev"`
	Files      []string `json:"files"`
	File       string   `json:"file"`
	Action     string   `json:"action"`
	GroupIndex int      `json:"group_index"`
	ZoneIndex  int      `json:"zone_index"`
}

type envConfigParsed struct {
	hasFile    bool
	files      []string          // caminhos relativos normalizados declarados em <territories><file path="..."/>
	registered map[string]bool   // lookup case-insensitive (lower(key))
	defs       []EnvTerritoryDef // declaracoes <territory ...>
	byUsable   map[string]EnvTerritoryDef
	warnings   []string
}

func parseEnvConfig(fs *fileSet) envConfigParsed {
	res := envConfigParsed{
		registered: map[string]bool{},
		byUsable:   map[string]EnvTerritoryDef{},
	}
	d := fs.doc(envConfigFile)
	if d == nil || d.Root == nil {
		if fs.bad[fs.key(envConfigFile)] {
			res.warnings = append(res.warnings, fmt.Sprintf("%s esta malformado", envConfigFile))
		} else {
			res.warnings = append(res.warnings, fmt.Sprintf("%s nao encontrado na missao", envConfigFile))
		}
		return res
	}
	res.hasFile = true

	var troot *xmlpatch.Node
	if lower(d.Root.Name) == "territories" {
		troot = d.Root
	} else {
		troot = d.Root.Child("territories")
	}
	if troot == nil {
		res.warnings = append(res.warnings, fmt.Sprintf("%s nao possui bloco <territories>", envConfigFile))
		return res
	}

	seen := map[string]bool{}
	addRegPath := func(raw string) {
		norm := normalizeEnvRelPath(raw)
		if norm == "" {
			return
		}
		clean, err := CleanRelPath(norm)
		if err != nil {
			res.warnings = append(res.warnings, fmt.Sprintf("%s referencia caminho invalido %q", envConfigFile, raw))
			return
		}
		lk := lower(clean)
		if !strings.HasPrefix(lk, "env/") || !strings.HasSuffix(lk, ".xml") {
			res.warnings = append(res.warnings, fmt.Sprintf("%s referencia arquivo fora de env/*.xml: %q", envConfigFile, raw))
			return
		}
		res.registered[lk] = true
		if !seen[lk] {
			seen[lk] = true
			res.files = append(res.files, clean)
		}
	}

	for _, fnode := range troot.ChildrenNamed("file") {
		if p, ok := fnode.Attr("path"); ok && strings.TrimSpace(p) != "" {
			addRegPath(p)
		}
	}

	for _, tnode := range troot.ChildrenNamed("territory") {
		typ, _ := tnode.Attr("type")
		name, _ := tnode.Attr("name")
		beh, _ := tnode.Attr("behavior")
		def := EnvTerritoryDef{
			Type:     strings.TrimSpace(typ),
			Name:     strings.TrimSpace(name),
			Behavior: strings.TrimSpace(beh),
			Usables:  []string{},
		}
		for _, fn := range tnode.ChildrenNamed("file") {
			if u, ok := fn.Attr("usable"); ok && strings.TrimSpace(u) != "" {
				usable := strings.TrimSpace(u)
				def.Usables = append(def.Usables, usable)
			}
			if p, ok := fn.Attr("path"); ok && strings.TrimSpace(p) != "" {
				addRegPath(p)
			}
		}
		def.Category = classifyTerritoryCategory(def.Name, def.Type, strings.Join(def.Usables, " "))
		res.defs = append(res.defs, def)
		for _, u := range def.Usables {
			uk := lower(strings.TrimSuffix(path.Base(strings.ReplaceAll(u, "\\", "/")), ".xml"))
			if uk != "" {
				if _, exists := res.byUsable[uk]; !exists {
					res.byUsable[uk] = def
				}
			}
		}
	}

	return res
}

func normalizeEnvRelPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\\", "/")
	s = strings.TrimLeft(s, "/")
	s = strings.TrimPrefix(s, "./")
	return s
}

func classifyTerritoryCategory(parts ...string) string {
	joined := lower(strings.Join(parts, " "))
	switch {
	case strings.Contains(joined, "zombie") || strings.Contains(joined, "infected") || strings.Contains(joined, "mummy"):
		return "infected"
	case strings.Contains(joined, "wolf") || strings.Contains(joined, "wolves"):
		return "wolves"
	case strings.Contains(joined, "bear"):
		return "bears"
	default:
		return "fauna"
	}
}

func categoryDefaultColor(cat string) string {
	switch cat {
	case "infected":
		return "#e11d48"
	case "wolves":
		return "#f59e0b"
	case "bears":
		return "#a855f7"
	default:
		return "#22c55e"
	}
}

// territoryColorHex converte o atributo color do DayZ (inteiro ARGB 32-bit decimal ou hex) em #rrggbb.
// Quando ausente, invalido ou preto puro (#000000), usa a cor padrao da categoria para visibilidade no mapa escuro.
func territoryColorHex(raw, cat string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return categoryDefaultColor(cat)
	}
	if strings.HasPrefix(s, "#") && len(s) == 7 {
		if _, err := strconv.ParseUint(s[1:], 16, 32); err == nil {
			hx := lower(s)
			if hx == "#000000" {
				return categoryDefaultColor(cat)
			}
			return hx
		}
	}
	var v uint64
	var err error
	if strings.HasPrefix(lower(s), "0x") {
		v, err = strconv.ParseUint(s[2:], 16, 64)
	} else {
		v, err = strconv.ParseUint(s, 10, 64)
	}
	if err != nil {
		return categoryDefaultColor(cat)
	}
	rgb := v & 0xFFFFFF
	if rgb == 0 {
		return categoryDefaultColor(cat)
	}
	return fmt.Sprintf("#%06x", rgb)
}

func territoryStem(rel string) string {
	base := path.Base(strings.ReplaceAll(rel, "\\", "/"))
	return strings.TrimSuffix(base, path.Ext(base))
}

func isTerritoryFileName(cleanRel string) bool {
	lk := lower(cleanRel)
	return strings.HasPrefix(lk, "env/") && strings.HasSuffix(lk, "_territories.xml")
}

func territoryGroupNodes(d *xmlpatch.Doc) []*xmlpatch.Node {
	if d == nil || d.Root == nil {
		return nil
	}
	if groups := d.Root.ChildrenNamed("territory"); len(groups) > 0 {
		return groups
	}
	return d.Find(func(n *xmlpatch.Node) bool { return n.Name == "territory" })
}

func parseIntAttr(n *xmlpatch.Node, name string) int {
	v, ok := n.Attr(name)
	if !ok {
		return 0
	}
	i, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		if f, ferr := strconv.ParseFloat(strings.TrimSpace(v), 64); ferr == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int(math.Round(f))
		}
		return 0
	}
	return i
}

func parseFloatAttr(n *xmlpatch.Node, name string) float64 {
	v, ok := n.Attr(name)
	if !ok {
		return 0
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// Territories le cfgenvironment.xml e todos os arquivos env/*_territories.xml do estado efetivo
// (disco + rascunho), junto aos metadados de mapa para calibracao do Leaflet CRS.Simple.
func (s *Service) Territories(ctx context.Context, id string) (TerritoriesView, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return TerritoriesView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return TerritoriesView{}, err
	}

	out := TerritoriesView{
		WorldSizeSource: "unknown",
		Definitions:     []EnvTerritoryDef{},
		Files:           []TerritoryFile{},
		Warnings:        []string{},
	}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}

	// Metadados do mapa / WorldSize
	world := mapName(inst)
	out.World = world
	if world != "" {
		if info, merr := s.Map(ctx, world); merr == nil {
			out.World = info.Map
			out.WorldSize = info.WorldSize
			out.WorldSizeSource = info.Source
			out.HasMapImage = info.HasImage
		} else if sz, ok := LookupWorldSize(world); ok {
			out.WorldSize = sz
			out.WorldSizeSource = "builtin"
		}
	} else if sz, ok := LookupWorldSize(inst.MissionFolder); ok {
		out.WorldSize = sz
		out.WorldSizeSource = "builtin"
	}

	_, out.EnvConfigInDraft = fs.draft[fs.key(envConfigFile)]
	envCfg := parseEnvConfig(fs)
	out.HasEnvConfig = envCfg.hasFile
	out.Definitions = append(out.Definitions, envCfg.defs...)
	out.Warnings = append(out.Warnings, envCfg.warnings...)

	// Descobrir arquivos: primeiro os registrados em cfgenvironment.xml (na ordem declarada),
	// depois quaisquer env/*_territories.xml encontrados no disco ou no rascunho.
	ordered := make([]string, 0, len(envCfg.files)+8)
	seen := map[string]bool{}
	addFile := func(clean string) {
		lk := lower(clean)
		if seen[lk] {
			return
		}
		// Se o rascunho marcou como removido, ignora
		if df, ok := fs.draft[fs.key(clean)]; ok && df.NewContent == nil {
			return
		}
		seen[lk] = true
		ordered = append(ordered, clean)
	}

	for _, rel := range envCfg.files {
		addFile(rel)
	}

	var extra []string
	if envDir, rerr := Resolve(fs.mission, "env"); rerr == nil {
		if entries, derr := os.ReadDir(envDir); derr == nil {
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				rel := path.Join("env", ent.Name())
				clean, cerr := CleanRelPath(rel)
				if cerr != nil || !isTerritoryFileName(clean) {
					continue
				}
				if !seen[lower(clean)] {
					extra = append(extra, clean)
				}
			}
		}
	}
	for k, df := range fs.draft {
		if df.NewContent == nil {
			continue
		}
		clean, cerr := CleanRelPath(k)
		if cerr != nil || !isTerritoryFileName(clean) {
			continue
		}
		if !seen[lower(clean)] {
			extra = append(extra, clean)
		}
	}
	sort.Strings(extra)
	for _, rel := range extra {
		addFile(rel)
	}

	if len(ordered) == 0 {
		out.Warnings = append(out.Warnings, "nenhum arquivo env/*_territories.xml encontrado na missao")
		return out, nil
	}

	for _, rel := range ordered {
		stem := territoryStem(rel)
		lk := lower(rel)
		def, hasDef := envCfg.byUsable[lower(stem)]
		cat := classifyTerritoryCategory(stem)
		label := stem
		if hasDef {
			if def.Category != "" {
				cat = def.Category
			}
			if def.Name != "" {
				label = def.Name
			}
		}

		_, inDraft := fs.draft[fs.key(rel)]
		tf := TerritoryFile{
			Path:       rel,
			Name:       label,
			Category:   cat,
			Registered: envCfg.registered[lk],
			InDraft:    inDraft,
			ColorHex:   categoryDefaultColor(cat),
			Groups:     []TerritoryGroup{},
		}

		d := fs.doc(rel)
		if d == nil || d.Root == nil {
			if fs.bad[fs.key(rel)] {
				tf.Warnings = append(tf.Warnings, fmt.Sprintf("%s esta malformado", rel))
			} else {
				tf.Warnings = append(tf.Warnings, fmt.Sprintf("%s nao encontrado na missao", rel))
			}
			out.Files = append(out.Files, tf)
			continue
		}

		groups := territoryGroupNodes(d)
		for gi, gnode := range groups {
			colorRaw, _ := gnode.Attr("color")
			colorHex := territoryColorHex(colorRaw, cat)
			if gi == 0 && colorHex != "" {
				tf.ColorHex = colorHex
			}
			grp := TerritoryGroup{
				Index:    gi,
				ColorRaw: colorRaw,
				ColorHex: colorHex,
				Line:     gnode.Line(),
				Zones:    []TerritoryZone{},
			}
			for zi, znode := range gnode.ChildrenNamed("zone") {
				zname, _ := znode.Attr("name")
				grp.Zones = append(grp.Zones, TerritoryZone{
					GroupIndex: gi,
					ZoneIndex:  zi,
					Name:       zname,
					SMin:       parseIntAttr(znode, "smin"),
					SMax:       parseIntAttr(znode, "smax"),
					DMin:       parseIntAttr(znode, "dmin"),
					DMax:       parseIntAttr(znode, "dmax"),
					X:          parseFloatAttr(znode, "x"),
					Z:          parseFloatAttr(znode, "z"),
					R:          parseFloatAttr(znode, "r"),
					Line:       znode.Line(),
				})
				tf.ZoneCount++
			}
			tf.Groups = append(tf.Groups, grp)
		}

		out.Files = append(out.Files, tf)
	}

	return out, nil
}

func validateTerritoryZoneInput(req SaveTerritoryZoneRequest) (string, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 {
		return "", cli.Codef(cli.ExitUsage, "nome da zona deve ter entre 1 e 128 caracteres")
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == '<' || r == '>' || r == '"' || r == '\'' {
			return "", cli.Codef(cli.ExitUsage, "nome da zona contem caractere invalido")
		}
	}
	if math.IsNaN(req.X) || math.IsInf(req.X, 0) || req.X < 0 {
		return "", cli.Codef(cli.ExitUsage, "coordenada x deve ser um numero >= 0")
	}
	if math.IsNaN(req.Z) || math.IsInf(req.Z, 0) || req.Z < 0 {
		return "", cli.Codef(cli.ExitUsage, "coordenada z deve ser um numero >= 0")
	}
	if math.IsNaN(req.R) || math.IsInf(req.R, 0) || req.R <= 0 {
		return "", cli.Codef(cli.ExitUsage, "raio r deve ser maior que 0")
	}
	if req.SMin < 0 || req.SMax < 0 {
		return "", cli.Codef(cli.ExitUsage, "smin e smax devem ser >= 0")
	}
	if req.SMin > req.SMax {
		return "", cli.Codef(cli.ExitUsage, "smin (%d) nao pode ser maior que smax (%d)", req.SMin, req.SMax)
	}
	if req.DMin < 0 || req.DMax < 0 {
		return "", cli.Codef(cli.ExitUsage, "dmin e dmax devem ser >= 0")
	}
	if req.DMin > req.DMax {
		return "", cli.Codef(cli.ExitUsage, "dmin (%d) nao pode ser maior que dmax (%d)", req.DMin, req.DMax)
	}
	return name, nil
}

func formatTerritoryFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatZoneTag(name string, req SaveTerritoryZoneRequest) string {
	return fmt.Sprintf(
		`<zone name="%s" smin="%d" smax="%d" dmin="%d" dmax="%d" x="%s" z="%s" r="%s"/>`,
		xmlpatch.EscapeAttr(name, '"'),
		req.SMin,
		req.SMax,
		req.DMin,
		req.DMax,
		formatTerritoryFloat(req.X),
		formatTerritoryFloat(req.Z),
		formatTerritoryFloat(req.R),
	)
}

func setAttrIfChanged(ed *xmlpatch.Editor, n *xmlpatch.Node, attr, value string) {
	if cur, ok := n.Attr(attr); ok && cur == value {
		return
	}
	ed.SetAttr(n, attr, value)
}

// SaveTerritoryZone adiciona, atualiza ou remove um elemento <zone .../> em env/*_territories.xml,
// preservando comentarios/formatacao byte a byte via xmlpatch e gravando exclusivamente no rascunho.
func (s *Service) SaveTerritoryZone(ctx context.Context, id string, req SaveTerritoryZoneRequest, by string) (TerritoryMutationResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return TerritoryMutationResult{}, err
	}
	defer leave()

	action := lower(strings.TrimSpace(req.Action))
	if action != "add" && action != "update" && action != "delete" {
		return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "acao invalida %q (use add, update ou delete)", req.Action)
	}

	clean, err := CleanRelPath(req.File)
	if err != nil {
		return TerritoryMutationResult{}, err
	}

	inst, err := s.instance(ctx, id)
	if err != nil {
		return TerritoryMutationResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return TerritoryMutationResult{}, err
	}

	// Politica estrita de caminho: apenas env/*_territories.xml ou arquivos env/*.xml declarados em cfgenvironment.xml
	envCfg := parseEnvConfig(fs)
	lk := lower(clean)
	if !strings.HasPrefix(lk, "env/") || !strings.HasSuffix(lk, ".xml") || (!isTerritoryFileName(clean) && !envCfg.registered[lk]) {
		return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "caminho %q fora do escopo de territorios (esperado env/*_territories.xml)", req.File)
	}

	var zoneName string
	if action == "add" || action == "update" {
		zoneName, err = validateTerritoryZoneInput(req)
		if err != nil {
			return TerritoryMutationResult{}, err
		}
	}

	d := fs.doc(clean)
	if d == nil || d.Root == nil {
		if fs.bad[fs.key(clean)] {
			return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "%s esta malformado", clean)
		}
		return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "%s nao encontrado na missao", clean)
	}

	groups := territoryGroupNodes(d)
	ed := d.Edit()
	outGroup := req.GroupIndex
	outZone := req.ZoneIndex

	switch action {
	case "add":
		zoneTag := formatZoneTag(zoneName, req)
		if len(groups) == 0 {
			if req.GroupIndex != 0 {
				return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de grupo %d invalido", req.GroupIndex)
			}
			outGroup = 0
			outZone = 0
			ed.AppendChild(d.Root, fmt.Sprintf("<territory color=\"4294901760\">\n    %s\n</territory>", zoneTag))
		} else {
			if req.GroupIndex < 0 || req.GroupIndex >= len(groups) {
				return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de grupo %d fora de 0..%d", req.GroupIndex, len(groups)-1)
			}
			grp := groups[req.GroupIndex]
			outGroup = req.GroupIndex
			outZone = len(grp.ChildrenNamed("zone"))
			ed.AppendChild(grp, zoneTag)
		}

	case "update":
		if req.GroupIndex < 0 || req.GroupIndex >= len(groups) {
			return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de grupo %d fora de 0..%d", req.GroupIndex, len(groups)-1)
		}
		zones := groups[req.GroupIndex].ChildrenNamed("zone")
		if req.ZoneIndex < 0 || req.ZoneIndex >= len(zones) {
			return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de zona %d fora de 0..%d", req.ZoneIndex, len(zones)-1)
		}
		zn := zones[req.ZoneIndex]
		setAttrIfChanged(ed, zn, "name", zoneName)
		setAttrIfChanged(ed, zn, "smin", strconv.Itoa(req.SMin))
		setAttrIfChanged(ed, zn, "smax", strconv.Itoa(req.SMax))
		setAttrIfChanged(ed, zn, "dmin", strconv.Itoa(req.DMin))
		setAttrIfChanged(ed, zn, "dmax", strconv.Itoa(req.DMax))
		setAttrIfChanged(ed, zn, "x", formatTerritoryFloat(req.X))
		setAttrIfChanged(ed, zn, "z", formatTerritoryFloat(req.Z))
		setAttrIfChanged(ed, zn, "r", formatTerritoryFloat(req.R))

	case "delete":
		if req.GroupIndex < 0 || req.GroupIndex >= len(groups) {
			return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de grupo %d fora de 0..%d", req.GroupIndex, len(groups)-1)
		}
		zones := groups[req.GroupIndex].ChildrenNamed("zone")
		if req.ZoneIndex < 0 || req.ZoneIndex >= len(zones) {
			return TerritoryMutationResult{}, cli.Codef(cli.ExitUsage, "indice de zona %d fora de 0..%d", req.ZoneIndex, len(zones)-1)
		}
		ed.Remove(zones[req.ZoneIndex])
	}

	if ed.Len() == 0 {
		rev := req.DraftRev
		if dr, derr := s.Store.R.GetDraft(ctx, id); derr == nil {
			if dr.DraftRev != req.DraftRev {
				return TerritoryMutationResult{}, cli.WithCode(cli.ExitConflict, ErrStaleDraft)
			}
			rev = dr.DraftRev
		}
		return TerritoryMutationResult{
			DraftRev:   rev,
			Files:      []string{},
			File:       clean,
			Action:     action,
			GroupIndex: outGroup,
			ZoneIndex:  outZone,
		}, nil
	}

	patched, err := ed.Apply()
	if err != nil {
		return TerritoryMutationResult{}, fmt.Errorf("content: aplicando patch em %s: %w", clean, err)
	}
	if _, err := xmlpatch.Parse(patched); err != nil {
		return TerritoryMutationResult{}, fmt.Errorf("content: XML resultante invalido em %s: %w", clean, err)
	}

	rev, files, err := s.saveBatch(ctx, id, map[string][]byte{clean: patched}, req.DraftRev, by)
	if err != nil {
		return TerritoryMutationResult{}, err
	}
	return TerritoryMutationResult{
		DraftRev:   rev,
		Files:      files,
		File:       clean,
		Action:     action,
		GroupIndex: outGroup,
		ZoneIndex:  outZone,
	}, nil
}
