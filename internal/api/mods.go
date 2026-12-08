package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// ModControl e o que a API usa do gerenciador de mods.
type ModControl interface {
	Add(ctx context.Context, req mods.AddRequest) (mods.AddResult, error)
	Remove(ctx context.Context, instance, workshopID string) error
	Reorder(ctx context.Context, instance, modType string, ids []string) error
	Pin(ctx context.Context, instance, workshopID, version string) (string, error)
	Unpin(ctx context.Context, instance, workshopID string) error
	Versions(ctx context.Context, workshopID string) ([]dbq.ModVersion, error)
	ImportLocal(ctx context.Context, slug, path, name string) (string, string, error)
	Auth(ctx context.Context, user, password, guardCode string) (mods.AuthResult, error)
	DepotStatus(ctx context.Context) ([]mods.VersionInfo, error)
	GC(ctx context.Context, dryRun bool) ([]mods.VersionInfo, error)
	Collection(ctx context.Context, ref string) ([]mods.CollectionItem, bool, error)
	EnqueueUpdate(ctx context.Context, workshopID, requestedBy string) (mods.UpdateResult, error)
	EnqueuePendingUpdates(ctx context.Context, requestedBy string) (mods.PendingUpdatesResult, error)
	EnqueueRepair(ctx context.Context, workshopID, requestedBy string) (mods.RepairResult, error)
	ApplyInstanceMods(ctx context.Context, req mods.ApplyInstanceModsRequest) (mods.ApplyInstanceModsResult, error)
	DeleteMod(ctx context.Context, workshopID string) (mods.DeleteResult, error)
	DeleteModsBatch(ctx context.Context, workshopIDs []string, forceUnlink bool) (mods.DeleteBatchResult, error)
}

// UpdateControl e o que a API usa do servico de updates (ord mod check / sync e agendamento SteamCMD).
type UpdateControl interface {
	Check(ctx context.Context, slug string) ([]updates.ModCheck, error)
	Sync(ctx context.Context, id string, immediate bool, by string) (updates.SyncResult, error)
	ScheduleStatus(ctx context.Context) updates.ScheduleStatus
	UpdateSchedule(ctx context.Context, modInterval, serverInterval time.Duration, actor string) (updates.ScheduleStatus, error)
	ForceCheck(ctx context.Context, scope, actor string) (updates.ForceCheckResult, error)
}

// SyncRequest e o corpo de POST /v1/instances/{id}/mods/sync.
type SyncRequest struct {
	Immediate bool `json:"immediate"`
}

// ModVersion e uma versao publicada no deposito.
type ModVersion struct {
	WorkshopID  string        `json:"workshop_id"`
	Version     string        `json:"version"`
	Path        string        `json:"path"`
	SizeBytes   int64         `json:"size_bytes"`
	ContentHash string        `json:"content_hash"`
	BiKeys      []depot.BiKey `json:"bikeys"`
	Status      string        `json:"status"`
	InstalledAt int64         `json:"installed_at"`
}

// ReorderRequest e o corpo de POST /v1/instances/{id}/mods/reorder.
type ReorderRequest struct {
	Type string   `json:"type"`
	IDs  []string `json:"ids"`
}

// PinRequest e o corpo de POST .../pin.
type PinRequest struct {
	Version string `json:"version,omitempty"`
}

// LocalImport e o corpo de POST /v1/mods/local.
type LocalImport struct {
	Slug string `json:"slug"`
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// LocalImported e a resposta do import.
type LocalImported struct {
	WorkshopID string `json:"workshop_id"`
	Version    string `json:"version"`
}

// SteamAuth e o corpo de POST /v1/steam/auth. A senha e o codigo so existem em memoria.
type SteamAuth struct {
	User      string `json:"user"`
	Password  string `json:"password"`
	GuardCode string `json:"guard_code,omitempty"`
}

func (s *Server) routesMods(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/instances/{id}/mods", s.addMod)
	mux.HandleFunc("PUT /v1/instances/{id}/mods", s.applyInstanceMods)
	mux.HandleFunc("DELETE /v1/instances/{id}/mods/{mod}", s.removeMod)
	mux.HandleFunc("POST /v1/instances/{id}/mods/reorder", s.reorderMods)
	mux.HandleFunc("POST /v1/instances/{id}/mods/{mod}/pin", s.pinMod)
	mux.HandleFunc("DELETE /v1/instances/{id}/mods/{mod}/pin", s.unpinMod)
	mux.HandleFunc("GET /v1/mods/{mod}/versions", s.modVersions)
	mux.HandleFunc("POST /v1/mods/local", s.importLocal)
	mux.HandleFunc("POST /v1/steam/auth", s.steamAuth)
	mux.HandleFunc("GET /v1/depot", s.depotStatus)
	mux.HandleFunc("GET /v1/workshop/{ref}/collection", s.collection)
	mux.HandleFunc("POST /v1/depot/gc", s.depotGC)
	mux.HandleFunc("POST /v1/mods/check", s.modCheck)
	mux.HandleFunc("POST /v1/mods/{mod}/update", s.updateMod)
	mux.HandleFunc("POST /v1/mods/update-pending", s.updatePendingMods)
	mux.HandleFunc("POST /v1/mods/{mod}/repair", s.repairMod)
	mux.HandleFunc("DELETE /v1/mods/{mod}", s.deleteDepotMod)
	mux.HandleFunc("POST /v1/mods/delete-batch", s.deleteDepotModsBatch)
	mux.HandleFunc("POST /v1/instances/{id}/mods/check", s.modCheck)
	mux.HandleFunc("POST /v1/instances/{id}/mods/sync", s.modSync)
}

func (s *Server) updatesOrErr(w http.ResponseWriter) bool {
	if s.Updates == nil {
		writeErr(w, cli.Codef(cli.ExitError, "servico de updates indisponivel"))
		return false
	}
	return true
}

// modCheck consulta a Steam Web API sem baixar: todos os mods em uso ou os de uma instancia.
func (s *Server) modCheck(w http.ResponseWriter, r *http.Request) {
	if !s.updatesOrErr(w) {
		return
	}
	out, err := s.Updates.Check(s.opCtx(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// modSync baixa as versoes novas da instancia e aplica com restart seguro.
func (s *Server) modSync(w http.ResponseWriter, r *http.Request) {
	if !s.updatesOrErr(w) {
		return
	}
	id := r.PathValue("id")
	var req SyncRequest
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	res, err := s.Updates.Sync(s.opCtx(), id, req.Immediate, actorOf(r))
	s.record(r, id, "mod.sync", err, map[string]any{"immediate": req.Immediate, "downloads": len(res.Downloads), "apply": res.Apply})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(v); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return false
	}
	return true
}

func (s *Server) modsOrErr(w http.ResponseWriter) bool {
	if s.Mods == nil {
		writeErr(w, cli.Codef(cli.ExitError, "gerenciamento de mods indisponivel"))
		return false
	}
	return true
}

func (s *Server) addMod(w http.ResponseWriter, r *http.Request) {
	var req mods.AddRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	req.Instance, req.RequestedBy = r.PathValue("id"), actorOf(r)
	res, err := s.Mods.Add(s.opCtx(), req)
	s.record(r, req.Instance, "mod.add", err, map[string]any{"ref": req.Ref, "type": req.Type})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, req.Instance, "mod add "+res.WorkshopID)
	status := http.StatusOK
	if res.JobID != "" {
		status = http.StatusAccepted
	}
	writeJSON(w, status, res)
}

func (s *Server) applyInstanceMods(w http.ResponseWriter, r *http.Request) {
	var req mods.ApplyInstanceModsRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	req.Instance, req.RequestedBy = r.PathValue("id"), actorOf(r)
	res, err := s.Mods.ApplyInstanceMods(s.opCtx(), req)
	s.record(r, req.Instance, "mod.apply", err, map[string]any{
		"added":     res.Added,
		"removed":   res.Removed,
		"updated":   res.Updated,
		"downloads": len(res.Downloads),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if res.Added+res.Removed+res.Updated > 0 {
		s.revision(r, req.Instance, fmt.Sprintf("mods apply (+%d -%d ~%d)", res.Added, res.Removed, res.Updated))
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) removeMod(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	id, mod := r.PathValue("id"), r.PathValue("mod")
	err := s.Mods.Remove(s.opCtx(), id, mod)
	s.record(r, id, "mod.remove", err, map[string]any{"workshop_id": mod})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, id, "mod remove "+mod)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) reorderMods(w http.ResponseWriter, r *http.Request) {
	var req ReorderRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	err := s.Mods.Reorder(s.opCtx(), id, req.Type, req.IDs)
	s.record(r, id, "mod.reorder", err, map[string]any{"type": req.Type, "ids": req.IDs})
	if err == nil {
		s.revision(r, id, "mod reorder "+req.Type)
	}
	s.respondInstance(w, r, id, err)
}

func (s *Server) pinMod(w http.ResponseWriter, r *http.Request) {
	var req PinRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id, mod := r.PathValue("id"), r.PathValue("mod")
	v, err := s.Mods.Pin(s.opCtx(), id, mod, req.Version)
	s.record(r, id, "mod.pin", err, map[string]any{"workshop_id": mod, "version": v})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, id, "mod pin "+mod+" "+v)
	writeJSON(w, http.StatusOK, PinRequest{Version: v})
}

func (s *Server) unpinMod(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	id, mod := r.PathValue("id"), r.PathValue("mod")
	err := s.Mods.Unpin(s.opCtx(), id, mod)
	s.record(r, id, "mod.unpin", err, map[string]any{"workshop_id": mod})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, id, "mod unpin "+mod)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) modVersions(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	vs, err := s.Mods.Versions(r.Context(), r.PathValue("mod"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]ModVersion, 0, len(vs))
	for _, v := range vs {
		var keys []depot.BiKey
		_ = json.Unmarshal([]byte(v.BikeysJson), &keys)
		if keys == nil {
			keys = []depot.BiKey{}
		}
		out = append(out, ModVersion{WorkshopID: v.WorkshopID, Version: v.Version, Path: v.Path, SizeBytes: v.SizeBytes,
			ContentHash: v.ContentHash, BiKeys: keys, Status: v.Status, InstalledAt: v.InstalledAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) importLocal(w http.ResponseWriter, r *http.Request) {
	var req LocalImport
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id, v, err := s.Mods.ImportLocal(s.opCtx(), req.Slug, req.Path, req.Name)
	s.record(r, "", "mod.import_local", err, map[string]any{"slug": req.Slug, "workshop_id": id, "path": req.Path, "version": v})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, LocalImported{WorkshopID: id, Version: v})
}

func (s *Server) steamAuth(w http.ResponseWriter, r *http.Request) {
	var req SteamAuth
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	res, err := s.Mods.Auth(s.opCtx(), req.User, req.Password, req.GuardCode)
	// spec §3.6: a auditoria registra so o usuario.
	s.record(r, "", "steam.auth", err, map[string]any{"user": req.User})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// GCRequest e o corpo de POST /v1/depot/gc.
type GCRequest struct {
	DryRun bool `json:"dry_run"`
}

func (s *Server) depotStatus(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	st, err := s.Mods.DepotStatus(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) depotGC(w http.ResponseWriter, r *http.Request) {
	var req GCRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	removed, err := s.Mods.GC(s.opCtx(), req.DryRun)
	if !req.DryRun {
		s.record(r, "", "depot.gc", err, map[string]any{"removed": len(removed)})
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, removed)
}

func (s *Server) updateMod(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	modID := r.PathValue("mod")
	res, err := s.Mods.EnqueueUpdate(s.opCtx(), modID, actorOf(r))
	s.record(r, "", "mod.update", err, map[string]any{
		"workshop_id":  modID,
		"job_id":       res.JobID,
		"deduplicated": res.Deduplicated,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) updatePendingMods(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	res, err := s.Mods.EnqueuePendingUpdates(s.opCtx(), actorOf(r))
	s.record(r, "", "mod.update_pending", err, map[string]any{
		"enqueued":     len(res.Enqueued),
		"deduplicated": len(res.Deduplicated),
		"skipped":      len(res.Skipped),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	status := http.StatusOK
	if len(res.Enqueued)+len(res.Deduplicated) > 0 {
		status = http.StatusAccepted
	}
	writeJSON(w, status, res)
}

func (s *Server) repairMod(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	modID := r.PathValue("mod")
	res, err := s.Mods.EnqueueRepair(s.opCtx(), modID, actorOf(r))
	s.record(r, "", "mod.repair", err, map[string]any{
		"workshop_id":  modID,
		"job_id":       res.JobID,
		"deduplicated": res.Deduplicated,
		"promoted":     res.Promoted,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) deleteDepotMod(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	modID := r.PathValue("mod")
	res, err := s.Mods.DeleteMod(s.opCtx(), modID)
	s.record(r, "", "mod.delete", err, map[string]any{
		"workshop_id":      modID,
		"name":             res.Name,
		"source":           res.Source,
		"versions_removed": res.VersionsRemoved,
		"freed_bytes":      res.FreedBytes,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// DeleteModsBatchRequest e o corpo de POST /v1/mods/delete-batch.
type DeleteModsBatchRequest struct {
	WorkshopIDs []string `json:"workshop_ids"`
	ForceUnlink bool     `json:"force_unlink"`
}

// DeleteModsBatchConflictResponse e a resposta 409 quando todos os itens elegiveis do lote foram
// bloqueados por conflito (instancia ativa ou job download_mod em andamento).
type DeleteModsBatchConflictResponse struct {
	Error    string `json:"error"`
	ExitCode int    `json:"exit_code"`
	mods.DeleteBatchResult
}

func (s *Server) deleteDepotModsBatch(w http.ResponseWriter, r *http.Request) {
	var req DeleteModsBatchRequest
	if !s.modsOrErr(w) || !decode(w, r, &req) {
		return
	}
	res, err := s.Mods.DeleteModsBatch(s.opCtx(), req.WorkshopIDs, req.ForceUnlink)

	deletedIDs := make([]string, 0, res.Summary.Deleted)
	confirmIDs := make([]string, 0, res.Summary.RequiresConfirmation)
	blockedIDs := make([]string, 0, res.Summary.Blocked)
	notFoundIDs := make([]string, 0, res.Summary.NotFound)
	errorIDs := make([]string, 0, res.Summary.Errors)
	unlinkedSet := map[string]struct{}{}
	unlinkedInstances := make([]string, 0)
	firstBlockMsg := ""
	for _, it := range res.Items {
		switch it.Status {
		case mods.DeleteStatusDeleted:
			deletedIDs = append(deletedIDs, it.WorkshopID)
			for _, instID := range it.UnlinkedInstances {
				if _, ok := unlinkedSet[instID]; !ok {
					unlinkedSet[instID] = struct{}{}
					unlinkedInstances = append(unlinkedInstances, instID)
				}
			}
		case mods.DeleteStatusRequiresConfirmation:
			confirmIDs = append(confirmIDs, it.WorkshopID)
		case mods.DeleteStatusInstanceRunning, mods.DeleteStatusJobActive:
			blockedIDs = append(blockedIDs, it.WorkshopID)
			if firstBlockMsg == "" && it.Error != "" {
				firstBlockMsg = it.Error
			}
		case mods.DeleteStatusNotFound:
			notFoundIDs = append(notFoundIDs, it.WorkshopID)
		default:
			errorIDs = append(errorIDs, it.WorkshopID)
		}
	}

	requested := res.Summary.Requested
	if err != nil {
		requested = len(req.WorkshopIDs)
	}
	meta := map[string]any{
		"force_unlink":              req.ForceUnlink,
		"requested":                 requested,
		"deleted_ids":               deletedIDs,
		"unlinked_instances":        unlinkedInstances,
		"requires_confirmation_ids": confirmIDs,
		"blocked_ids":               blockedIDs,
		"not_found_ids":             notFoundIDs,
		"error_ids":                 errorIDs,
		"versions_removed":          res.Summary.VersionsRemoved,
		"freed_bytes":               res.Summary.FreedBytes,
		"junctions_removed":         res.Summary.JunctionsRemoved,
	}

	if err != nil {
		s.record(r, "", "mod.delete_batch", err, meta)
		writeErr(w, err)
		return
	}

	if res.Summary.Deleted == 0 && res.Summary.RequiresConfirmation == 0 && res.Summary.Blocked > 0 {
		msg := firstBlockMsg
		if len(blockedIDs) > 1 || msg == "" {
			msg = fmt.Sprintf("exclusao em lote bloqueada por conflito em %d mod(s)", len(blockedIDs))
		}
		conflictErr := cli.Codef(cli.ExitConflict, "%s", msg)
		s.record(r, "", "mod.delete_batch", conflictErr, meta)
		writeJSON(w, http.StatusConflict, DeleteModsBatchConflictResponse{
			Error:             msg,
			ExitCode:          cli.ExitConflict,
			DeleteBatchResult: res,
		})
		return
	}

	s.record(r, "", "mod.delete_batch", nil, meta)
	for _, instID := range unlinkedInstances {
		s.revision(r, instID, "mod delete-batch unlink")
	}
	writeJSON(w, http.StatusOK, res)
}

// CollectionResponse e a resposta de GET /v1/workshop/{ref}/collection.
type CollectionResponse struct {
	IsCollection bool                  `json:"is_collection"`
	Items        []mods.CollectionItem `json:"items"`
}

func (s *Server) collection(w http.ResponseWriter, r *http.Request) {
	if !s.modsOrErr(w) {
		return
	}
	items, ok, err := s.Mods.Collection(r.Context(), r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []mods.CollectionItem{}
	}
	writeJSON(w, http.StatusOK, CollectionResponse{IsCollection: ok, Items: items})
}
