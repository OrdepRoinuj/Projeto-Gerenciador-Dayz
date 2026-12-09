package api

import (
	"context"
	"net/http"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// BackupControl e o que a API usa do servico de backup.
type BackupControl interface {
	Create(ctx context.Context, id, kind, label string, online bool, by string) (backup.Backup, error)
	List(ctx context.Context, id string) ([]dbq.Backup, error)
	Restore(ctx context.Context, id, backupID, by string) (backup.Backup, error)
	Wipe(ctx context.Context, id, mode, by string) (backup.WipeResult, error)
	WipeUndo(ctx context.Context, id, by string) (backup.WipeResult, error)
	Cleanup(ctx context.Context, id string, cat backup.Categories, dryRun bool) (backup.CleanupResult, error)
}

// BackupRequest e o corpo de POST /v1/instances/{id}/backups.
type BackupRequest struct {
	Label  string `json:"label,omitempty"`
	Online bool   `json:"online,omitempty"`
}

// BackupItem e uma linha de "ord backup list".
type BackupItem struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Consistency string  `json:"consistency"`
	Label       *string `json:"label"`
	Path        string  `json:"path"`
	SizeBytes   int64   `json:"size_bytes"`
	SHA256      string  `json:"sha256"`
	CreatedBy   string  `json:"created_by"`
	CreatedAt   int64   `json:"created_at"`
}

// WipeRequest e o corpo de POST /v1/instances/{id}/wipe.
type WipeRequest struct {
	Mode string `json:"mode"`
}

// CleanupRequest e o corpo de POST /v1/instances/{id}/cleanup.
type CleanupRequest struct {
	Logs   bool `json:"logs,omitempty"`
	Dumps  bool `json:"dumps,omitempty"`
	Wipes  bool `json:"wipes,omitempty"`
	DryRun bool `json:"dry_run,omitempty"`
}

func (s *Server) routesBackups(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/instances/{id}/backups", s.createBackup)
	mux.HandleFunc("GET /v1/instances/{id}/backups", s.listBackups)
	mux.HandleFunc("POST /v1/instances/{id}/backups/{bid}/restore", s.restoreBackup)
	mux.HandleFunc("POST /v1/instances/{id}/wipe", s.wipe)
	mux.HandleFunc("POST /v1/instances/{id}/wipe-undo", s.wipeUndo)
	mux.HandleFunc("POST /v1/instances/{id}/cleanup", s.cleanup)
	mux.HandleFunc("GET /v1/instances/{id}/wipes", s.listWipes)
	mux.HandleFunc("GET /v1/instances/{id}/players", s.players)
}

func (s *Server) backupsOrErr(w http.ResponseWriter) bool {
	if s.Backups == nil {
		writeErr(w, cli.Codef(cli.ExitError, "backups indisponiveis"))
		return false
	}
	return true
}

func (s *Server) createBackup(w http.ResponseWriter, r *http.Request) {
	var req BackupRequest
	if !s.backupsOrErr(w) || (r.ContentLength != 0 && !decode(w, r, &req)) {
		return
	}
	id := r.PathValue("id")
	b, err := s.Backups.Create(s.opCtx(), id, backup.KindManual, req.Label, req.Online, actorOf(r))
	s.record(r, id, "backup.create", err, map[string]any{"online": req.Online, "label": req.Label})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	if !s.backupsOrErr(w) {
		return
	}
	list, err := s.Backups.List(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]BackupItem, 0, len(list))
	for _, b := range list {
		out = append(out, BackupItem{ID: b.ID, Kind: b.Kind, Consistency: b.Consistency, Label: b.Label, Path: b.Path,
			SizeBytes: b.SizeBytes, SHA256: b.Sha256, CreatedBy: b.CreatedBy, CreatedAt: b.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	if !s.backupsOrErr(w) {
		return
	}
	id, bid := r.PathValue("id"), r.PathValue("bid")
	pre, err := s.Backups.Restore(s.opCtx(), id, bid, actorOf(r))
	s.record(r, id, "backup.restore", err, map[string]any{"backup_id": bid, "pre_restore": pre.ID})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pre)
}

func (s *Server) wipe(w http.ResponseWriter, r *http.Request) {
	var req WipeRequest
	if !s.backupsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Backups.Wipe(s.opCtx(), id, req.Mode, actorOf(r))
	s.record(r, id, "instance.wipe", err, map[string]any{"mode": req.Mode, "snapshot": res.Path})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) wipeUndo(w http.ResponseWriter, r *http.Request) {
	if !s.backupsOrErr(w) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Backups.WipeUndo(s.opCtx(), id, actorOf(r))
	s.record(r, id, "instance.wipe_undo", err, map[string]any{"wipe_id": res.ID})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) cleanup(w http.ResponseWriter, r *http.Request) {
	var req CleanupRequest
	if !s.backupsOrErr(w) || (r.ContentLength != 0 && !decode(w, r, &req)) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Backups.Cleanup(s.opCtx(), id, backup.Categories{Logs: req.Logs, Dumps: req.Dumps, Wipes: req.Wipes}, req.DryRun)
	if !req.DryRun {
		s.record(r, id, "instance.cleanup", err, map[string]any{"removed": len(res.Items), "freed": res.Freed})
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// WipeItem e um snapshot de wipe (reversivel enquanto boots_after = 0 e nao desfeito).
type WipeItem struct {
	ID             string `json:"id"`
	Mode           string `json:"mode"`
	StorageRelPath string `json:"storage_rel_path"`
	Path           string `json:"path"`
	SizeBytes      int64  `json:"size_bytes"`
	BootsAfter     int64  `json:"boots_after"`
	UndoneAt       *int64 `json:"undone_at"`
	Undoable       bool   `json:"undoable"`
	CreatedBy      string `json:"created_by"`
	CreatedAt      int64  `json:"created_at"`
}

func (s *Server) listWipes(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.R.ListWipes(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]WipeItem, 0, len(list))
	latestCompletedSeen := false
	for _, x := range list {
		undoable := false
		if x.Status == backup.WipeStatusCompleted && !latestCompletedSeen {
			latestCompletedSeen = true
			undoable = x.BootsAfter == 0 && x.UndoneAt == nil
		}
		out = append(out, WipeItem{ID: x.ID, Mode: x.Mode, StorageRelPath: x.StorageRelPath, Path: x.Path, SizeBytes: x.SizeBytes,
			BootsAfter: x.BootsAfter, UndoneAt: x.UndoneAt, Undoable: undoable,
			CreatedBy: x.CreatedBy, CreatedAt: x.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// PlayersResponse e a lista de jogadores via RCon. IP e GUID so aparecem para Moderator ou acima.
type PlayersResponse struct {
	Players []rcon.Player `json:"players"`
	At      int64         `json:"at"`
}

func (s *Server) players(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	out, err := s.Sup.RCon(r.Context(), id, "players")
	if err != nil {
		writeErr(w, err)
		return
	}
	ps := rcon.ParsePlayers(out)
	if principalOf(r).RoleFor(id) < auth.RoleModerator {
		for i := range ps {
			ps[i].IP, ps[i].GUID = "", ""
		}
	}
	writeJSON(w, http.StatusOK, PlayersResponse{Players: ps, At: time.Now().UnixMilli()})
}
