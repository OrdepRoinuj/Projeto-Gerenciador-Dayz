package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

// DefaultMaxConcurrentUploads limita uploads simultaneos de conteudo bruto e imagens de mapa (M4).
const DefaultMaxConcurrentUploads = 4

var errUploadBusy = errors.New("limite de uploads simultaneos atingido; tente novamente em instantes")

func (s *Server) acquireUploadSlot() (func(), bool) {
	s.uploadSemOnce.Do(func() {
		n := s.MaxConcurrentUploads
		if n <= 0 {
			n = DefaultMaxConcurrentUploads
		}
		s.uploadSem = make(chan struct{}, n)
	})
	select {
	case s.uploadSem <- struct{}{}:
		return func() { <-s.uploadSem }, true
	default:
		return nil, false
	}
}

func parseIfMatchDraftRev(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, cli.Codef(cli.ExitPrecondition, "cabecalho If-Match obrigatorio com o draft_rev atual")
	}
	if strings.HasPrefix(s, "W/") || strings.HasPrefix(s, "w/") {
		s = strings.TrimSpace(s[2:])
	}
	s = strings.Trim(s, `"`)
	rev, err := strconv.ParseInt(s, 10, 64)
	if err != nil || rev < 0 {
		return 0, cli.Codef(cli.ExitUsage, "cabecalho If-Match invalido: informe um draft_rev numerico")
	}
	return rev, nil
}

// ContentControl e o Editor de Conteudo [F3] visto pela API.
type ContentControl interface {
	Status(ctx context.Context, id string) (content.Status, error)
	Read(ctx context.Context, id, rel string) (content.File, error)
	Save(ctx context.Context, id, rel string, data []byte, expectRev int64, by string) (int64, error)
	Drop(ctx context.Context, id, rel string, expectRev int64, by string) (int64, error)
	Discard(ctx context.Context, id string) (int64, error)
	Validate(ctx context.Context, id string) ([]content.Problem, error)
	DeferProblem(ctx context.Context, id string, req content.DeferProblemRequest, by string) (content.ValidatorPendingRule, error)
	DeferProblems(ctx context.Context, id string, req content.DeferProblemsRequest, by string) (content.DeferProblemsResult, error)
	UndeferProblem(ctx context.Context, id, fingerprint string) (bool, error)
	UndeferProblems(ctx context.Context, id string, req content.UndeferProblemsRequest) (content.UndeferProblemsResult, error)
	ListDeferredProblems(ctx context.Context, id string) ([]content.ValidatorPendingRule, error)
	EconomyHealth(ctx context.Context, id string) (content.EconomyHealthReport, error)
	Definitions(ctx context.Context, id string) (content.DefinitionsView, error)
	FindDefinitionUsages(ctx context.Context, id, kind, name string) (content.DefinitionUsages, error)
	AddDefinition(ctx context.Context, id string, req content.AddDefinitionRequest, by string) (content.DefinitionMutationResult, error)
	RenameDefinition(ctx context.Context, id string, req content.RenameDefinitionRequest, by string) (content.DefinitionMutationResult, error)
	DeleteDefinition(ctx context.Context, id string, req content.DeleteDefinitionRequest, by string) (content.DefinitionMutationResult, error)
	EconomyCore(ctx context.Context, id string) (content.EconomyCoreView, error)
	SaveEconomyCoreCE(ctx context.Context, id string, req content.EconomyCoreCERequest, by string) (content.EconomyCoreMutationResult, error)
	SaveRootClass(ctx context.Context, id string, req content.RootClassRequest, by string) (content.EconomyCoreMutationResult, error)
	SplitTypes(ctx context.Context, id string, req content.SplitTypesRequest, by string) (content.SplitTypesResult, error)
	ImportModTypes(ctx context.Context, id string, req content.ImportModTypesRequest, by string) (content.ImportModTypesResult, error)
	ListMissionConfigs(ctx context.Context, id string) (content.MissionConfigsList, error)
	ReadMissionConfig(ctx context.Context, id, relPath string) (content.MissionConfigFile, error)
	SaveMissionConfig(ctx context.Context, id string, req content.SaveMissionConfigRequest, by string) (content.SaveMissionConfigResult, error)
	Territories(ctx context.Context, id string) (content.TerritoriesView, error)
	SaveTerritoryZone(ctx context.Context, id string, req content.SaveTerritoryZoneRequest, by string) (content.TerritoryMutationResult, error)
	Publish(ctx context.Context, id, by string, restart bool) (content.PublishResult, error)
	Diff(ctx context.Context, id, rel string) (content.ThreeWay, error)
	History(ctx context.Context, id, rel string) ([]content.Revision, error)
	Revert(ctx context.Context, id, revisionID, batchID, by string) (int64, []string, error)
	ApplyFixes(ctx context.Context, id string, ids []string, expectRev int64, by string) (int64, []string, error)
	ApplyFixGroup(ctx context.Context, id, fixGroup string, expectRev int64, by string) (int64, []string, error)
	Catalog(ctx context.Context, id, q string) ([]content.Item, error)
	Types(ctx context.Context, id string) (content.TypesView, error)
	PatchTypes(ctx context.Context, id string, changes []content.TypeChange, expectRev int64, by string) (int64, []string, error)
	XMLTree(ctx context.Context, id, rel string) (content.XMLView, error)
	ApplyXMLOps(ctx context.Context, id, rel string, ops []content.XMLOp, expectRev int64, by string) (int64, error)
	JSONTree(ctx context.Context, id, rel string) (content.JSONView, error)
	ApplyJSONOps(ctx context.Context, id, rel string, ops []content.JSONOp, expectRev int64, by string) (int64, error)
	MapOf(ctx context.Context, id string) (string, error)
	Map(ctx context.Context, m string) (content.MapInfo, error)
	SetWorldSize(ctx context.Context, m string, size float64, by string) error
	SaveMapImage(ctx context.Context, m string, r io.Reader, by string) error
	MapImage(ctx context.Context, m string) (*os.File, string, error)
}

// JSONEdit e o corpo de POST .../content/json.
type JSONEdit struct {
	Path     string           `json:"path"`
	DraftRev int64            `json:"draft_rev"`
	Ops      []content.JSONOp `json:"ops"`
}

// MapSize e o corpo de PUT /v1/maps/{map}.
type MapSize struct {
	WorldSize float64 `json:"world_size"`
}

// XMLEdit e o corpo de POST .../content/xml.
type XMLEdit struct {
	Path     string          `json:"path"`
	DraftRev int64           `json:"draft_rev"`
	Ops      []content.XMLOp `json:"ops"`
}

// TypesPatch e o corpo de PATCH .../content/types.
type TypesPatch struct {
	DraftRev int64                `json:"draft_rev"`
	Changes  []content.TypeChange `json:"changes"`
}

// ContentFix e o corpo de POST .../content/fix.
type ContentFix struct {
	FixIDs   []string `json:"fix_ids"`
	FixGroup string   `json:"fix_group,omitempty"`
	DraftRev int64    `json:"draft_rev"`
}

// ValidatorDeferRequest e o corpo de POST .../content/validate/defer, suportando tanto o
// payload unitario existente (fingerprint) quanto marcacao em lote (defer_group, fingerprints ou items).
type ValidatorDeferRequest struct {
	Fingerprint  string                     `json:"fingerprint,omitempty"`
	Rule         string                     `json:"rule,omitempty"`
	FilePath     string                     `json:"file_path,omitempty"`
	ItemKey      string                     `json:"item_key,omitempty"`
	DeferGroup   string                     `json:"defer_group,omitempty"`
	Fingerprints []string                   `json:"fingerprints,omitempty"`
	Items        []content.DeferProblemItem `json:"items,omitempty"`
	Reason       string                     `json:"reason,omitempty"`
}

// ValidatorUndeferResponse e a resposta de DELETE .../content/validate/defer/{fingerprint}.
type ValidatorUndeferResponse struct {
	Fingerprint string `json:"fingerprint"`
	Removed     bool   `json:"removed"`
}

// ContentPublish e o corpo de POST .../content/publish.
type ContentPublish struct {
	Restart bool `json:"restart"`
}

// ContentRevert e o corpo de POST .../content/revert.
type ContentRevert struct {
	RevisionID string `json:"revision_id,omitempty"`
	BatchID    string `json:"batch_id,omitempty"`
}

// ContentReverted e a resposta da reversao.
type ContentReverted struct {
	DraftRev int64    `json:"draft_rev"`
	Files    []string `json:"files"`
}

// ContentFile e a resposta de GET .../content/file.
type ContentFile struct {
	content.File
	Content string `json:"content"`
}

// ContentSave e o corpo de PUT .../content/file.
type ContentSave struct {
	Content  string `json:"content"`
	DraftRev int64  `json:"draft_rev"`
}

// DraftRev e a resposta das gravacoes no rascunho.
type DraftRev struct {
	DraftRev int64 `json:"draft_rev"`
}

func (s *Server) routesContent(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/instances/{id}/content", s.contentStatus)
	mux.HandleFunc("DELETE /v1/instances/{id}/content", s.contentDiscard)
	mux.HandleFunc("GET /v1/instances/{id}/content/file", s.contentRead)
	mux.HandleFunc("PUT /v1/instances/{id}/content/file", s.contentSave)
	mux.HandleFunc("DELETE /v1/instances/{id}/content/file", s.contentDrop)
	mux.HandleFunc("GET /v1/instances/{id}/content/validate", s.contentValidate)
	mux.HandleFunc("POST /v1/instances/{id}/content/validate/defer", s.contentValidateDefer)
	mux.HandleFunc("POST /v1/instances/{id}/content/validate/undefer", s.contentValidateUndeferBatch)
	mux.HandleFunc("DELETE /v1/instances/{id}/content/validate/defer/{fingerprint}", s.contentValidateUndefer)
	mux.HandleFunc("GET /v1/instances/{id}/content/health", s.contentHealth)
	mux.HandleFunc("GET /v1/instances/{id}/content/definitions", s.contentDefinitions)
	mux.HandleFunc("GET /v1/instances/{id}/content/definitions/usages", s.contentDefinitionUsages)
	mux.HandleFunc("POST /v1/instances/{id}/content/definitions/add", s.contentDefinitionAdd)
	mux.HandleFunc("POST /v1/instances/{id}/content/definitions/rename", s.contentDefinitionRename)
	mux.HandleFunc("POST /v1/instances/{id}/content/definitions/delete", s.contentDefinitionDelete)
	mux.HandleFunc("GET /v1/instances/{id}/content/economy-core", s.contentEconomyCore)
	mux.HandleFunc("POST /v1/instances/{id}/content/economy-core/ce", s.contentEconomyCoreCE)
	mux.HandleFunc("POST /v1/instances/{id}/content/economy-core/rootclasses", s.contentEconomyCoreRootClass)
	mux.HandleFunc("POST /v1/instances/{id}/content/economy-core/split", s.contentEconomyCoreSplit)
	mux.HandleFunc("POST /v1/instances/{id}/content/economy-core/mod-types", s.contentEconomyCoreModTypes)
	mux.HandleFunc("GET /v1/instances/{id}/content/configs", s.contentConfigsList)
	mux.HandleFunc("GET /v1/instances/{id}/content/configs/file", s.contentConfigRead)
	mux.HandleFunc("PUT /v1/instances/{id}/content/configs/file", s.contentConfigSave)
	mux.HandleFunc("GET /v1/instances/{id}/content/territories", s.contentTerritories)
	mux.HandleFunc("POST /v1/instances/{id}/content/territories/zone", s.contentTerritoryZone)
	mux.HandleFunc("POST /v1/instances/{id}/content/publish", s.contentPublish)
	mux.HandleFunc("GET /v1/instances/{id}/content/diff", s.contentDiff)
	mux.HandleFunc("GET /v1/instances/{id}/content/history", s.contentHistory)
	mux.HandleFunc("POST /v1/instances/{id}/content/revert", s.contentRevert)
	mux.HandleFunc("POST /v1/instances/{id}/content/fix", s.contentFix)
	mux.HandleFunc("GET /v1/instances/{id}/content/catalog", s.contentCatalog)
	mux.HandleFunc("GET /v1/instances/{id}/content/types", s.contentTypes)
	mux.HandleFunc("PATCH /v1/instances/{id}/content/types", s.contentPatchTypes)
	mux.HandleFunc("GET /v1/instances/{id}/content/xml", s.contentXML)
	mux.HandleFunc("POST /v1/instances/{id}/content/xml", s.contentXMLEdit)
	mux.HandleFunc("GET /v1/instances/{id}/content/json", s.contentJSON)
	mux.HandleFunc("POST /v1/instances/{id}/content/json", s.contentJSONEdit)
	mux.HandleFunc("GET /v1/instances/{id}/content/map", s.contentMap)
	mux.HandleFunc("GET /v1/maps/{map}", s.mapGet)
	mux.HandleFunc("PUT /v1/maps/{map}", s.mapPut)
	mux.HandleFunc("GET /v1/maps/{map}/image", s.mapImage)
	mux.HandleFunc("PUT /v1/maps/{map}/image", s.mapImagePut)
}

// contentJSON devolve um arquivo JSON da missao (telas Gameplay e Loadout).
func (s *Server) contentJSON(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.JSONTree(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentJSONEdit(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req JSONEdit
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	rev, err := s.Content.ApplyJSONOps(s.opCtx(), id, req.Path, req.Ops, req.DraftRev, actorOf(r))
	s.record(r, id, "content.json_edit", err, map[string]any{"path": req.Path, "ops": len(req.Ops)})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: rev})
}

// contentMap devolve o mapa da instancia com tamanho do mundo e imagem (tela Spawns no mapa).
func (s *Server) contentMap(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	m, err := s.Content.MapOf(r.Context(), r.PathValue("id"))
	if err == nil && m == "" {
		err = cli.Codef(cli.ExitUsage, "a instancia nao tem missao configurada")
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	info, err := s.Content.Map(r.Context(), m)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) mapGet(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	info, err := s.Content.Map(r.Context(), r.PathValue("map"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) mapPut(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req MapSize
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	m := r.PathValue("map")
	err := s.Content.SetWorldSize(s.opCtx(), m, req.WorldSize, actorOf(r))
	s.record(r, "", "map.world_size", err, map[string]any{"map": m, "world_size": req.WorldSize})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.mapGet(w, r)
}

func (s *Server) mapImage(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	f, ct, err := s.Content.MapImage(r.Context(), r.PathValue("map"))
	if err != nil {
		writeErr(w, err)
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (s *Server) mapImagePut(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	release, ok := s.acquireUploadSlot()
	if !ok {
		writeErr(w, errUploadBusy)
		return
	}
	defer release()
	m := r.PathValue("map")
	err := s.Content.SaveMapImage(s.opCtx(), m, http.MaxBytesReader(w, r.Body, content.MapImageMaxMB<<20), actorOf(r))
	s.record(r, "", "map.image", err, map[string]any{"map": m})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.mapGet(w, r)
}

// contentXML devolve a arvore de um arquivo XML da missao (telas Eventos, Anexos, Presets, Globais, Clima).
func (s *Server) contentXML(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.XMLTree(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentXMLEdit(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req XMLEdit
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	rev, err := s.Content.ApplyXMLOps(s.opCtx(), id, req.Path, req.Ops, req.DraftRev, actorOf(r))
	s.record(r, id, "content.xml_edit", err, map[string]any{"path": req.Path, "ops": len(req.Ops)})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: rev})
}

func (s *Server) contentTypes(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.Types(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentPatchTypes(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req TypesPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	names := make([]string, 0, len(req.Changes))
	for _, c := range req.Changes {
		names = append(names, c.Name)
	}
	rev, files, err := s.Content.PatchTypes(s.opCtx(), id, req.Changes, req.DraftRev, actorOf(r))
	s.record(r, id, "content.types_edit", err, map[string]any{"types": names, "files": files})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ContentReverted{DraftRev: rev, Files: files})
}

// contentFix aplica correcoes automaticas do validador ao rascunho (nunca ao disco, spec §13.5).
func (s *Server) contentFix(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req ContentFix
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	group := strings.TrimSpace(req.FixGroup)
	if group != "" && len(req.FixIDs) > 0 {
		writeErr(w, cli.Codef(cli.ExitUsage, "informe fix_ids ou fix_group, nao ambos"))
		return
	}
	var (
		rev   int64
		files []string
		err   error
	)
	if group != "" {
		rev, files, err = s.Content.ApplyFixGroup(s.opCtx(), id, group, req.DraftRev, actorOf(r))
	} else {
		rev, files, err = s.Content.ApplyFixes(s.opCtx(), id, req.FixIDs, req.DraftRev, actorOf(r))
	}
	meta := map[string]any{"fix_ids": req.FixIDs, "files": files}
	if group != "" {
		meta["fix_group"] = group
	}
	s.record(r, id, "content.fix", err, meta)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ContentReverted{DraftRev: rev, Files: files})
}

func (s *Server) contentCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	items, err := s.Content.Catalog(r.Context(), r.PathValue("id"), r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []content.Item{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) contentValidate(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	ps, err := s.Content.Validate(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if ps == nil {
		ps = []content.Problem{}
	}
	writeJSON(w, http.StatusOK, ps)
}

const auditMaxFingerprints = 50

func capAuditStrings(in []string, limit int) ([]string, bool) {
	if len(in) <= limit {
		return in, false
	}
	return in[:limit], true
}

func (s *Server) contentValidateDefer(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req ValidatorDeferRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	fp := strings.TrimSpace(req.Fingerprint)
	deferGroup := strings.TrimSpace(req.DeferGroup)
	hasSingle := fp != ""
	hasGroup := deferGroup != ""
	hasFPs := len(req.Fingerprints) > 0
	hasItems := len(req.Items) > 0

	selectors := 0
	for _, has := range []bool{hasSingle, hasGroup, hasFPs, hasItems} {
		if has {
			selectors++
		}
	}
	if selectors == 0 {
		err := cli.Codef(cli.ExitUsage, "informe fingerprint, defer_group, fingerprints ou items")
		s.record(r, id, "content.validator_defer", err, map[string]any{
			"batch": req.Fingerprints != nil || req.Items != nil,
		})
		writeErr(w, err)
		return
	}
	if selectors > 1 {
		err := cli.Codef(cli.ExitUsage, "informe apenas um seletor: fingerprint, defer_group, fingerprints ou items")
		s.record(r, id, "content.validator_defer", err, map[string]any{"batch": true})
		writeErr(w, err)
		return
	}

	if hasSingle {
		res, err := s.Content.DeferProblem(s.opCtx(), id, content.DeferProblemRequest{
			Fingerprint: fp,
			Rule:        req.Rule,
			FilePath:    req.FilePath,
			ItemKey:     req.ItemKey,
			Reason:      req.Reason,
		}, actorOf(r))
		resFP := res.Fingerprint
		if resFP == "" {
			resFP = fp
		}
		rule := res.Rule
		if rule == "" {
			rule = strings.TrimSpace(req.Rule)
		}
		s.record(r, id, "content.validator_defer", err, map[string]any{
			"fingerprint": resFP,
			"rule":        rule,
			"file_path":   res.FilePath,
			"item_key":    res.ItemKey,
			"reason":      res.Reason,
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	res, err := s.Content.DeferProblems(s.opCtx(), id, content.DeferProblemsRequest{
		DeferGroup:   deferGroup,
		Fingerprints: req.Fingerprints,
		Items:        req.Items,
		Reason:       req.Reason,
	}, actorOf(r))
	meta := map[string]any{
		"batch": true,
		"count": res.Count,
	}
	if deferGroup != "" {
		meta["defer_group"] = deferGroup
	}
	if reason := strings.TrimSpace(req.Reason); reason != "" {
		meta["reason"] = reason
	}
	if len(res.Deferred) > 0 {
		fps := make([]string, 0, len(res.Deferred))
		ruleSet := map[string]bool{}
		for _, d := range res.Deferred {
			fps = append(fps, d.Fingerprint)
			if d.Rule != "" {
				ruleSet[d.Rule] = true
			}
		}
		rules := make([]string, 0, len(ruleSet))
		for rl := range ruleSet {
			rules = append(rules, rl)
		}
		sort.Strings(rules)
		meta["rules"] = rules
		capped, truncated := capAuditStrings(fps, auditMaxFingerprints)
		meta["fingerprints"] = capped
		if truncated {
			meta["fingerprints_truncated"] = true
		}
	}
	s.record(r, id, "content.validator_defer", err, meta)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentValidateUndefer(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id := r.PathValue("id")
	fp := strings.TrimSpace(r.PathValue("fingerprint"))
	removed, err := s.Content.UndeferProblem(s.opCtx(), id, fp)
	s.record(r, id, "content.validator_undefer", err, map[string]any{
		"fingerprint": fp,
		"removed":     removed,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ValidatorUndeferResponse{Fingerprint: fp, Removed: removed})
}

func (s *Server) contentValidateUndeferBatch(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.UndeferProblemsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.UndeferProblems(s.opCtx(), id, req)
	meta := map[string]any{
		"batch":         true,
		"removed_count": res.RemovedCount,
	}
	if dg := strings.TrimSpace(req.DeferGroup); dg != "" {
		meta["defer_group"] = dg
	}
	if len(res.RemovedFingerprints) > 0 {
		capped, truncated := capAuditStrings(res.RemovedFingerprints, auditMaxFingerprints)
		meta["fingerprints"] = capped
		if truncated {
			meta["fingerprints_truncated"] = true
		}
	}
	s.record(r, id, "content.validator_undefer", err, meta)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// contentHealth devolve o relatorio somente leitura de Saude da Economia (spec §13.8 / CR-002).
func (s *Server) contentHealth(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	rep, err := s.Content.EconomyHealth(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) contentDefinitions(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.Definitions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentDefinitionUsages(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	q := r.URL.Query()
	res, err := s.Content.FindDefinitionUsages(r.Context(), r.PathValue("id"), q.Get("kind"), q.Get("name"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentDefinitionAdd(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.AddDefinitionRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.AddDefinition(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.definitions_add", err, map[string]any{
		"action": "add", "kind": req.Kind, "name": req.Name, "members": req.Members, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentDefinitionRename(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.RenameDefinitionRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.RenameDefinition(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.definitions_rename", err, map[string]any{
		"action": "rename", "kind": req.Kind, "old_name": req.OldName, "new_name": req.NewName,
		"update_usages": req.UpdateUsages, "updated_usages": res.UpdatedUsages, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentDefinitionDelete(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.DeleteDefinitionRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.DeleteDefinition(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.definitions_delete", err, map[string]any{
		"action": "delete", "kind": req.Kind, "name": req.Name,
		"force": req.Force, "remove_usages": req.RemoveUsages, "removed_usages": res.RemovedUsages, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentEconomyCore(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.EconomyCore(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentEconomyCoreCE(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.EconomyCoreCERequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.SaveEconomyCoreCE(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.economy_core_ce", err, map[string]any{
		"action": req.Action, "folder": req.Folder, "name": req.Name, "type": req.Type, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentEconomyCoreRootClass(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.RootClassRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.SaveRootClass(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.economy_core_rootclass", err, map[string]any{
		"action": req.Action, "name": req.Name, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentEconomyCoreSplit(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.SplitTypesRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.SplitTypes(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.types_split", err, map[string]any{
		"source_file": req.SourceFile, "target_path": res.TargetPath, "mode": req.Mode,
		"count": res.Count, "files": res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentEconomyCoreModTypes(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.ImportModTypesRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.ImportModTypes(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.economy_core_mod_types", err, map[string]any{
		"mod_id":        req.ModID,
		"target_folder": req.TargetFolder,
		"target_file":   req.TargetFile,
		"target_path":   res.TargetPath,
		"added_count":   res.AddedCount,
		"skipped_count": res.SkippedCount,
		"merged":        res.Merged,
		"files":         res.Files,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ConfigBlockedResponse e a resposta JSON 409 quando um arquivo possui editor estruturado proprio (T-50).
type ConfigBlockedResponse struct {
	Error        string `json:"error"`
	ExitCode     int    `json:"exit_code"`
	Blocked      bool   `json:"blocked"`
	Path         string `json:"path"`
	Editor       string `json:"editor"`
	EditorLabel  string `json:"editor_label"`
	RedirectPath string `json:"redirect_path"`
}

func writeConfigErr(w http.ResponseWriter, id string, err error) {
	var blocked *content.ConfigBlockedError
	if errors.As(err, &blocked) {
		redir := strings.ReplaceAll(blocked.RedirectPath, ":slug", id)
		writeJSON(w, http.StatusConflict, ConfigBlockedResponse{
			Error:        blocked.Error(),
			ExitCode:     cli.ExitConflict,
			Blocked:      true,
			Path:         blocked.Path,
			Editor:       blocked.Editor,
			EditorLabel:  blocked.EditorLabel,
			RedirectPath: redir,
		})
		return
	}
	writeErr(w, err)
}

func (s *Server) contentConfigsList(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.ListMissionConfigs(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentConfigRead(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id := r.PathValue("id")
	v, err := s.Content.ReadMissionConfig(r.Context(), id, r.URL.Query().Get("path"))
	if err != nil {
		writeConfigErr(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentConfigSave(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	limit := int64(50) << 20
	if s.ContentMaxMB > 0 {
		limit = int64(s.ContentMaxMB) << 20
	}
	var req content.SaveMissionConfigRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*limit+4096)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.SaveMissionConfig(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.config_save", err, map[string]any{
		"path": req.Path, "format": res.Format, "size": len(req.Content),
	})
	if err != nil {
		writeConfigErr(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentTerritories(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	v, err := s.Content.Territories(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) contentTerritoryZone(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req content.SaveTerritoryZoneRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Content.SaveTerritoryZone(s.opCtx(), id, req, actorOf(r))
	s.record(r, id, "content.territories_save", err, map[string]any{
		"file":        req.File,
		"action":      req.Action,
		"group_index": res.GroupIndex,
		"zone_index":  res.ZoneIndex,
		"name":        req.Name,
		"x":           req.X,
		"z":           req.Z,
		"r":           req.R,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// contentPublish publica pela fila instance (job content_publish, spec §13.3).
func (s *Server) contentPublish(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req ContentPublish
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	id, by := r.PathValue("id"), actorOf(r)
	var res content.PublishResult
	run := func(ctx context.Context) error {
		var err error
		res, err = s.Content.Publish(ctx, id, by, req.Restart)
		return err
	}
	var err error
	if s.Jobs != nil {
		err = s.Jobs.Track(s.opCtx(), "content_publish", id, by, req, run)
	} else {
		err = run(s.opCtx())
	}
	s.record(r, id, "content.publish", err, map[string]any{"batch_id": res.BatchID, "files": res.Files, "pending": res.Pending,
		"restart": req.Restart, "conflicts": res.Conflicts, "deferred_errors": res.DeferredErrors})
	if err != nil {
		writeErrDetails(w, err, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) contentDiff(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	tw, err := s.Content.Diff(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tw)
}

func (s *Server) contentHistory(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	h, err := s.Content.History(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) contentRevert(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	var req ContentRevert
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	rev, files, err := s.Content.Revert(s.opCtx(), id, req.RevisionID, req.BatchID, actorOf(r))
	s.record(r, id, "content.revert", err, map[string]any{"revision_id": req.RevisionID, "batch_id": req.BatchID, "files": files})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ContentReverted{DraftRev: rev, Files: files})
}

func (s *Server) contentOrErr(w http.ResponseWriter) bool {
	if s.Content == nil {
		writeErr(w, cli.Codef(cli.ExitError, "editor de conteudo indisponivel"))
		return false
	}
	return true
}

func (s *Server) contentStatus(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	st, err := s.Content.Status(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) contentRead(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	f, err := s.Content.Read(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ContentFile{File: f, Content: string(f.Content)})
}

func (s *Server) contentSave(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	release, ok := s.acquireUploadSlot()
	if !ok {
		writeErr(w, errUploadBusy)
		return
	}
	defer release()

	limit := int64(50) << 20
	if s.ContentMaxMB > 0 {
		limit = int64(s.ContentMaxMB) << 20
	}
	id, filePath := r.PathValue("id"), r.URL.Query().Get("path")

	ctRaw := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType := ""
	if ctRaw != "" {
		mt, _, err := mime.ParseMediaType(ctRaw)
		if err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "Content-Type invalido: %v", err))
			return
		}
		mediaType = strings.ToLower(mt)
	}

	var (
		data      []byte
		expectRev int64
		rawMode   bool
	)

	switch mediaType {
	case "application/octet-stream":
		rawMode = true
		rev, err := parseIfMatchDraftRev(r.Header.Get("If-Match"))
		if err != nil {
			writeErr(w, err)
			return
		}
		expectRev = rev
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeErr(w, fmt.Errorf("%w: arquivo excede o limite de %d MB", content.ErrPayloadTooLarge, limit>>20))
				return
			}
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
		if !utf8.Valid(b) {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: conteudo nao e UTF-8 valido"))
			return
		}
		data = b
	case "", "application/json":
		var req ContentSave
		// Compatibilidade controlada com clientes JSON: margem de 2x para escape JSON.
		rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*limit+4096))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeErr(w, fmt.Errorf("%w: arquivo excede o limite de %d MB", content.ErrPayloadTooLarge, limit>>20))
				return
			}
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
		if !utf8.Valid(rawBody) {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: conteudo nao e UTF-8 valido"))
			return
		}
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
		data = []byte(req.Content)
		expectRev = req.DraftRev
	default:
		writeJSON(w, http.StatusUnsupportedMediaType, Error{
			Message:  fmt.Sprintf("Content-Type %q nao suportado (use application/octet-stream ou application/json)", mediaType),
			ExitCode: cli.ExitUsage,
		})
		return
	}

	rev, err := s.Content.Save(s.opCtx(), id, filePath, data, expectRev, actorOf(r))
	s.record(r, id, "content.draft_save", err, map[string]any{"path": filePath, "size": len(data), "raw": rawMode})
	if err != nil {
		if rawMode && errors.Is(err, content.ErrStaleDraft) {
			writeErr(w, cli.WithCode(cli.ExitPrecondition, err))
			return
		}
		writeErr(w, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: rev})
}

func (s *Server) contentDrop(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id, path := r.PathValue("id"), r.URL.Query().Get("path")
	rev, _ := strconv.ParseInt(r.URL.Query().Get("draft_rev"), 10, 64)
	nrev, err := s.Content.Drop(s.opCtx(), id, path, rev, actorOf(r))
	s.record(r, id, "content.draft_drop", err, map[string]any{"path": path})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: nrev})
}

func (s *Server) contentDiscard(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id := r.PathValue("id")
	n, err := s.Content.Discard(s.opCtx(), id)
	s.record(r, id, "content.discard", err, map[string]any{"files": n})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
