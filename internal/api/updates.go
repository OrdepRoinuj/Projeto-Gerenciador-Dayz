package api

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// UpdateScheduleRequest e o corpo de PUT /v1/updates/schedule.
type UpdateScheduleRequest struct {
	ModCheckIntervalSec    *int64 `json:"mod_check_interval_sec"`
	ServerCheckIntervalSec *int64 `json:"server_check_interval_sec"`
}

// ForceCheckRequest e o corpo opcional de POST /v1/updates/check.
type ForceCheckRequest struct {
	Scope string `json:"scope"`
}

// ForceCheckResponse e a resposta 202 Accepted de POST /v1/updates/check.
type ForceCheckResponse struct {
	Accepted        bool                   `json:"accepted"`
	Scope           string                 `json:"scope"`
	TriggeredMods   bool                   `json:"triggered_mods"`
	TriggeredServer bool                   `json:"triggered_server"`
	RequestedBy     string                 `json:"requested_by"`
	Schedule        updates.ScheduleStatus `json:"schedule"`
}

func (s *Server) routesUpdates(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/updates/schedule", s.getUpdateSchedule)
	mux.HandleFunc("PUT /v1/updates/schedule", s.putUpdateSchedule)
	mux.HandleFunc("POST /v1/updates/check", s.forceUpdateCheck)
}

func (s *Server) getUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	if !s.updatesOrErr(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.Updates.ScheduleStatus(r.Context()))
}

func (s *Server) putUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	if !s.updatesOrErr(w) {
		return
	}
	var req UpdateScheduleRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	if req.ModCheckIntervalSec == nil || req.ServerCheckIntervalSec == nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "mod_check_interval_sec e server_check_interval_sec sao obrigatorios"))
		return
	}
	minSec := int64(updates.MinCheckInterval / time.Second)
	maxSec := int64(updates.MaxCheckInterval / time.Second)
	modSec := *req.ModCheckIntervalSec
	srvSec := *req.ServerCheckIntervalSec
	if modSec < minSec || modSec > maxSec {
		writeErr(w, cli.Codef(cli.ExitUsage, "mod_check_interval_sec deve estar entre %d e %d segundos", minSec, maxSec))
		return
	}
	if srvSec < minSec || srvSec > maxSec {
		writeErr(w, cli.Codef(cli.ExitUsage, "server_check_interval_sec deve estar entre %d e %d segundos", minSec, maxSec))
		return
	}

	prev := s.Updates.ScheduleStatus(r.Context())
	st, err := s.Updates.UpdateSchedule(
		updates.WithoutAudit(s.opCtx()),
		time.Duration(modSec)*time.Second,
		time.Duration(srvSec)*time.Second,
		actorOf(r),
	)
	s.record(r, "", "updates.schedule_update", err, map[string]any{
		"mod_check_interval_sec":         modSec,
		"server_check_interval_sec":      srvSec,
		"prev_mod_check_interval_sec":    prev.ModCheckIntervalSec,
		"prev_server_check_interval_sec": prev.ServerCheckIntervalSec,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) forceUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !s.updatesOrErr(w) {
		return
	}
	var req ForceCheckRequest
	if r.Body != nil && r.ContentLength != 0 {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if !decodeStrict(w, r, &req) {
				return
			}
		}
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = updates.ScopeAll
	}
	switch scope {
	case updates.ScopeAll, updates.ScopeMods, updates.ScopeServer:
	default:
		writeErr(w, cli.Codef(cli.ExitUsage, "escopo invalido %q (use all, mods ou server)", scope))
		return
	}

	res, err := s.Updates.ForceCheck(updates.WithoutAudit(s.opCtx()), scope, actorOf(r))
	s.record(r, "", "updates.check_forced", err, map[string]any{
		"scope":            scope,
		"triggered_mods":   res.TriggeredMods,
		"triggered_server": res.TriggeredServer,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, ForceCheckResponse{
		Accepted:        true,
		Scope:           res.Scope,
		TriggeredMods:   res.TriggeredMods,
		TriggeredServer: res.TriggeredServer,
		RequestedBy:     res.RequestedBy,
		Schedule:        s.Updates.ScheduleStatus(r.Context()),
	})
}
