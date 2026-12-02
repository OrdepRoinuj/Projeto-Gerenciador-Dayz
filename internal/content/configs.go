package content

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// ConfigBlockedError e retornado quando o operador tenta abrir ou salvar no editor bruto um arquivo
// que possui editor estruturado proprio (spec §13.8 / T-50).
type ConfigBlockedError struct {
	Path         string `json:"path"`
	Editor       string `json:"editor"`
	EditorLabel  string `json:"editor_label"`
	RedirectPath string `json:"redirect_path"` // contem ":slug" para substituicao pela instancia
}

func (e *ConfigBlockedError) Error() string {
	return fmt.Sprintf("content: %s possui editor estruturado proprio (%s); use %s", e.Path, e.EditorLabel, e.RedirectPath)
}

// ConfigClassification descreve a politica de acesso de um caminho relativo no editor de Configs da Missao.
type ConfigClassification struct {
	Path         string `json:"path"`
	Allowed      bool   `json:"allowed"`
	Format       string `json:"format,omitempty"` // "json" ou "xml" quando permitido
	Blocked      bool   `json:"blocked,omitempty"`
	Editor       string `json:"editor,omitempty"`
	EditorLabel  string `json:"editor_label,omitempty"`
	RedirectPath string `json:"redirect_path,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// MissionConfigEntry e um arquivo secundario elegivel listado em Configs da Missao.
type MissionConfigEntry struct {
	Path        string `json:"path"`
	DisplayName string `json:"display_name"`
	Format      string `json:"format"` // "json" ou "xml"
	InDraft     bool   `json:"in_draft"`
	SizeBytes   int64  `json:"size_bytes"`
}

// BlockedConfigRule descreve um arquivo conhecido que possui editor estruturado proprio.
type BlockedConfigRule struct {
	Path         string `json:"path"`
	Editor       string `json:"editor"`
	EditorLabel  string `json:"editor_label"`
	RedirectPath string `json:"redirect_path"`
}

// MissionConfigsList e a resposta de ListMissionConfigs.
type MissionConfigsList struct {
	DraftRev int64                `json:"draft_rev"`
	Files    []MissionConfigEntry `json:"files"`
	Blocked  []BlockedConfigRule  `json:"blocked"`
}

// MissionConfigFile e a resposta de ReadMissionConfig.
type MissionConfigFile struct {
	Path        string `json:"path"`
	DisplayName string `json:"display_name"`
	Format      string `json:"format"` // "json" ou "xml"
	Exists      bool   `json:"exists"`
	InDraft     bool   `json:"in_draft"`
	DraftRev    int64  `json:"draft_rev"`
	Content     string `json:"content"`
}

// SaveMissionConfigRequest salva um arquivo secundario JSON/XML no rascunho apos validacao estrita.
type SaveMissionConfigRequest struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	DraftRev int64  `json:"draft_rev"`
}

// SaveMissionConfigResult e o retorno de SaveMissionConfig.
type SaveMissionConfigResult struct {
	Path     string `json:"path"`
	Format   string `json:"format"`
	DraftRev int64  `json:"draft_rev"`
}

var blockedStaticConfigs = map[string]struct {
	editor, label, route string
}{
	"db/types.xml":                {"loot", "Loot (types.xml)", "/content/:slug/loot"},
	"db/events.xml":               {"events", "Eventos", "/content/:slug/events"},
	"db/globals.xml":              {"globals", "Globais", "/content/:slug/globals"},
	"cfgspawnabletypes.xml":       {"attachments", "Anexos e cargas", "/content/:slug/attachments"},
	"cfgrandompresets.xml":        {"presets", "Presets", "/content/:slug/presets"},
	"cfggameplay.json":            {"gameplay", "Gameplay", "/content/:slug/gameplay"},
	"cfgweather.xml":              {"weather", "Clima", "/content/:slug/weather"},
	"cfglimitsdefinition.xml":     {"definitions", "Definições", "/content/:slug/definitions"},
	"cfglimitsdefinitionuser.xml": {"definitions", "Definições", "/content/:slug/definitions"},
	"cfgeconomycore.xml":          {"economy-core", "Economy Core", "/content/:slug/economy-core"},
	"cfgeventspawns.xml":          {"map", "Spawns no mapa", "/content/:slug/map"},
	"cfgeventgroups.xml":          {"map", "Spawns no mapa", "/content/:slug/map"},
	"cfgenvironment.xml":          {"territories", "Territórios", "/content/:slug/territories"},
}

var forbiddenExactFiles = map[string]bool{
	"mapgroupproto.xml": true,
	"mapgrouppos.xml":   true,
	"areaflags.map":     true,
	"init.c":            true,
}

// ClassifyMissionConfig avalia de forma deterministica se relPath pode ser editado no editor bruto
// de Configs da Missao, se e bloqueado por possuir editor estruturado proprio, ou se esta fora de escopo.
func ClassifyMissionConfig(relPath string, ceChain CEChain) (ConfigClassification, error) {
	clean, err := CleanRelPath(strings.TrimSpace(relPath))
	if err != nil {
		return ConfigClassification{}, err
	}
	lk := lower(clean)

	// 1. Bloqueio de caminhos fora de escopo (profiles/, storage_*, arquivos binarios/mapa/script)
	for _, seg := range strings.Split(lk, "/") {
		if seg == "profiles" || strings.HasPrefix(seg, "storage_") {
			return ConfigClassification{Path: clean, Reason: fmt.Sprintf("%s esta fora do escopo do editor de configs", clean)}, nil
		}
	}
	if forbiddenExactFiles[lk] {
		return ConfigClassification{Path: clean, Reason: fmt.Sprintf("%s e gerenciado fora do editor bruto de configs", clean)}, nil
	}

	// 2. Bloqueio de arquivos que possuem editor estruturado proprio (estatico + cadeia CE + env/*_territories.xml)
	if rule, ok := blockedStaticConfigs[lk]; ok {
		return ConfigClassification{
			Path: clean, Blocked: true, Editor: rule.editor, EditorLabel: rule.label, RedirectPath: rule.route,
		}, nil
	}
	if strings.HasPrefix(lk, "env/") && strings.HasSuffix(lk, "_territories.xml") {
		return ConfigClassification{
			Path: clean, Blocked: true, Editor: "territories", EditorLabel: "Territórios", RedirectPath: "/content/:slug/territories",
		}, nil
	}
	for _, ceMap := range []struct {
		typ, editor, label, route string
	}{
		{"types", "loot", "Loot (types.xml)", "/content/:slug/loot"},
		{"events", "events", "Eventos", "/content/:slug/events"},
		{"globals", "globals", "Globais", "/content/:slug/globals"},
		{"spawnabletypes", "attachments", "Anexos e cargas", "/content/:slug/attachments"},
	} {
		for _, f := range ceChain.FilesOfType(ceMap.typ) {
			if lower(f.Path) == lk {
				return ConfigClassification{
					Path: clean, Blocked: true, Editor: ceMap.editor, EditorLabel: ceMap.label, RedirectPath: ceMap.route,
				}, nil
			}
		}
	}

	// 3. Apenas arquivos .json e .xml secundarios sao permitidos
	switch lower(path.Ext(lk)) {
	case ".json":
		return ConfigClassification{Path: clean, Allowed: true, Format: "json"}, nil
	case ".xml":
		return ConfigClassification{Path: clean, Allowed: true, Format: "xml"}, nil
	default:
		return ConfigClassification{Path: clean, Reason: fmt.Sprintf("extensao de %s nao suportada (apenas .json e .xml)", clean)}, nil
	}
}

func blockedRulesFor(chain CEChain) []BlockedConfigRule {
	seen := map[string]bool{}
	out := make([]BlockedConfigRule, 0, len(blockedStaticConfigs)+4)
	add := func(p, editor, label, route string) {
		lk := lower(p)
		if seen[lk] {
			return
		}
		seen[lk] = true
		out = append(out, BlockedConfigRule{Path: p, Editor: editor, EditorLabel: label, RedirectPath: route})
	}
	for p, r := range blockedStaticConfigs {
		add(p, r.editor, r.label, r.route)
	}
	for _, ceMap := range []struct {
		typ, editor, label, route string
	}{
		{"types", "loot", "Loot (types.xml)", "/content/:slug/loot"},
		{"events", "events", "Eventos", "/content/:slug/events"},
		{"globals", "globals", "Globais", "/content/:slug/globals"},
		{"spawnabletypes", "attachments", "Anexos e cargas", "/content/:slug/attachments"},
	} {
		for _, f := range chain.FilesOfType(ceMap.typ) {
			add(f.Path, ceMap.editor, ceMap.label, ceMap.route)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func configPolicyError(cl ConfigClassification) error {
	if cl.Blocked {
		return cli.WithCode(cli.ExitConflict, &ConfigBlockedError{
			Path:         cl.Path,
			Editor:       cl.Editor,
			EditorLabel:  cl.EditorLabel,
			RedirectPath: cl.RedirectPath,
		})
	}
	return cli.Codef(cli.ExitUsage, "%s", cl.Reason)
}

// ListMissionConfigs lista os arquivos secundarios JSON/XML elegiveis presentes no disco ou no rascunho.
func (s *Service) ListMissionConfigs(ctx context.Context, id string) (MissionConfigsList, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return MissionConfigsList{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return MissionConfigsList{}, err
	}
	chain := fs.resolveCE()

	out := MissionConfigsList{
		Files:   []MissionConfigEntry{},
		Blocked: blockedRulesFor(chain),
	}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}

	entries := map[string]MissionConfigEntry{}

	// 1. Caminha a pasta da missao no disco ignorando storage_* e profiles/
	_ = filepath.WalkDir(fs.mission, func(p string, d iofs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := lower(d.Name())
			if p != fs.mission && (name == "profiles" || strings.HasPrefix(name, "storage_")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(fs.mission, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		cl, err := ClassifyMissionConfig(relSlash, chain)
		if err != nil || !cl.Allowed {
			return nil
		}
		var size int64
		if fi, err := d.Info(); err == nil {
			size = fi.Size()
		}
		entries[cl.Path] = MissionConfigEntry{
			Path:        cl.Path,
			DisplayName: relSlash,
			Format:      cl.Format,
			SizeBytes:   size,
		}
		return nil
	})

	// 2. Sobrepoe arquivos do rascunho
	for k, df := range fs.draft {
		cl, err := ClassifyMissionConfig(k, chain)
		if err != nil || !cl.Allowed {
			continue
		}
		if df.NewContent == nil {
			delete(entries, cl.Path)
			continue
		}
		disp := cl.Path
		if prev, ok := entries[cl.Path]; ok && prev.DisplayName != "" {
			disp = prev.DisplayName
		}
		entries[cl.Path] = MissionConfigEntry{
			Path:        cl.Path,
			DisplayName: disp,
			Format:      cl.Format,
			InDraft:     true,
			SizeBytes:   int64(len(df.NewContent)),
		}
	}

	// Ordenacao: destaca os 4 secundarios principais da spec primeiro, depois ordem alfabetica
	priority := map[string]int{
		"cfgeffectarea.json":          1,
		"cfgundergroundtriggers.json": 2,
		"db/economy.xml":              3,
		"economy.xml":                 4,
		"cfgignorelist.xml":           5,
	}
	for _, e := range entries {
		out.Files = append(out.Files, e)
	}
	sort.Slice(out.Files, func(i, j int) bool {
		pi, pj := priority[lower(out.Files[i].Path)], priority[lower(out.Files[j].Path)]
		if pi != pj {
			if pi == 0 {
				return false
			}
			if pj == 0 {
				return true
			}
			return pi < pj
		}
		return out.Files[i].Path < out.Files[j].Path
	})

	return out, nil
}

// ReadMissionConfig le um arquivo secundario JSON/XML da missao (rascunho por cima do disco),
// bloqueando estritamente arquivos que possuem editor estruturado proprio (T-50).
func (s *Service) ReadMissionConfig(ctx context.Context, id, relPath string) (MissionConfigFile, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return MissionConfigFile{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return MissionConfigFile{}, err
	}
	cl, err := ClassifyMissionConfig(relPath, fs.resolveCE())
	if err != nil {
		return MissionConfigFile{}, err
	}
	if !cl.Allowed {
		return MissionConfigFile{}, configPolicyError(cl)
	}

	out := MissionConfigFile{
		Path:        cl.Path,
		DisplayName: strings.TrimSpace(relPath),
		Format:      cl.Format,
	}
	if p, err := diskPath(fs.mission, cl.Path); err == nil {
		if rel, err := filepath.Rel(fs.mission, p); err == nil {
			out.DisplayName = filepath.ToSlash(rel)
		}
	}
	_, out.InDraft = fs.draft[cl.Path]
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		out.DraftRev = d.DraftRev
	}
	b, ok := fs.read(cl.Path)
	if !ok {
		return MissionConfigFile{}, cli.Codef(cli.ExitUsage, "%s nao existe na missao nem no rascunho", cl.Path)
	}
	out.Exists = true
	out.Content = string(b)
	return out, nil
}

func offsetToLineCol(src []byte, off int64) (int, int) {
	if off < 0 {
		off = 0
	}
	if off > int64(len(src)) {
		off = int64(len(src))
	}
	line, col := 1, 1
	for i := int64(0); i < off; i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// validateStrictJSON valida sintaxe JSON completa sem reescrever o documento (rejeita vazio,
// JSON malformado e lixo apos o fim do documento).
func validateStrictJSON(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return cli.Codef(cli.ExitUsage, "JSON vazio")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var v any
	if err := dec.Decode(&v); err != nil {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			line, col := offsetToLineCol(raw, se.Offset)
			return cli.Codef(cli.ExitUsage, "JSON invalido na linha %d, coluna %d: %s", line, col, se.Error())
		}
		return cli.Codef(cli.ExitUsage, "JSON invalido: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return cli.Codef(cli.ExitUsage, "JSON invalido: conteudo extra apos o fim do documento")
	}
	return nil
}

// validateStrictXML valida sintaxe XML completa via xml.NewDecoder ate io.EOF, exigindo documento
// bem-formado com exatamente um elemento raiz.
func validateStrictXML(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return cli.Codef(cli.ExitUsage, "XML vazio")
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	roots := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var se *xml.SyntaxError
			if errors.As(err, &se) {
				return cli.Codef(cli.ExitUsage, "XML invalido na linha %d: %s", se.Line, se.Msg)
			}
			return cli.Codef(cli.ExitUsage, "XML invalido: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots > 1 {
					line, _ := dec.InputPos()
					return cli.Codef(cli.ExitUsage, "XML invalido na linha %d: multiplos elementos raiz", line)
				}
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				line, _ := dec.InputPos()
				return cli.Codef(cli.ExitUsage, "XML invalido na linha %d: texto fora do elemento raiz", line)
			}
		}
	}
	if roots == 0 {
		return cli.Codef(cli.ExitUsage, "XML invalido: nenhum elemento raiz encontrado")
	}
	return nil
}

// SaveMissionConfig valida o caminho, aplica o bloqueio de arquivos estruturados, valida a sintaxe
// JSON ou XML completa e grava o conteudo bruto exclusivamente no rascunho (nunca no disco).
func (s *Service) SaveMissionConfig(ctx context.Context, id string, req SaveMissionConfigRequest, by string) (SaveMissionConfigResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return SaveMissionConfigResult{}, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return SaveMissionConfigResult{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return SaveMissionConfigResult{}, err
	}
	cl, err := ClassifyMissionConfig(req.Path, fs.resolveCE())
	if err != nil {
		return SaveMissionConfigResult{}, err
	}
	if !cl.Allowed {
		return SaveMissionConfigResult{}, configPolicyError(cl)
	}

	raw := []byte(req.Content)
	switch cl.Format {
	case "json":
		if err := validateStrictJSON(raw); err != nil {
			return SaveMissionConfigResult{}, err
		}
	case "xml":
		if err := validateStrictXML(raw); err != nil {
			return SaveMissionConfigResult{}, err
		}
	}

	rev, _, err := s.saveBatch(ctx, id, map[string][]byte{cl.Path: raw}, req.DraftRev, by)
	if err != nil {
		return SaveMissionConfigResult{}, err
	}
	return SaveMissionConfigResult{Path: cl.Path, Format: cl.Format, DraftRev: rev}, nil
}
