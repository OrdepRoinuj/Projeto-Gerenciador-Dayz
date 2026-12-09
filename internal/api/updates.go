package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// MinUpdateDiskFreeBytes e o limiar minimo recomendado de espaco livre (5 GiB) na pre-checagem.
const MinUpdateDiskFreeBytes uint64 = 5 << 30

// queuePauser e satisfeito por *jobs.Queue para leitura sem mutacao do estado pausado da fila.
type queuePauser interface {
	Paused() bool
}

// UpdatePrecheckQueue descreve o estado da fila SteamCMD na pre-checagem de atualizacao (M4 / C10).
type UpdatePrecheckQueue struct {
	Paused        bool   `json:"paused"`
	Busy          bool   `json:"busy"`
	ActiveJobType string `json:"active_job_type"`
	QueuedCount   int    `json:"queued_count"`
}

// UpdatePrecheckRCon descreve a saude da conexao RCon sem vazar credenciais (ADR-05).
type UpdatePrecheckRCon struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// UpdatePrecheckDisk descreve o espaco disponivel no volume da instancia.
type UpdatePrecheckDisk struct {
	FreeBytes  uint64 `json:"free_bytes"`
	Sufficient bool   `json:"sufficient"`
	Warning    string `json:"warning"`
}

// UpdatePrecheck e a resposta de GET /v1/instances/{id}/updates/precheck.
type UpdatePrecheck struct {
	SteamCMDQueue UpdatePrecheckQueue `json:"steamcmd_queue"`
	RCon          UpdatePrecheckRCon  `json:"rcon"`
	Disk          UpdatePrecheckDisk  `json:"disk"`
	Ready         bool                `json:"ready"`
	Warnings      []string            `json:"warnings"`
}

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
	mux.HandleFunc("GET /v1/instances/{id}/updates/precheck", s.instanceUpdatePrecheck)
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

func sanitizeRConPrecheckErr(err error) string {
	switch {
	case errors.Is(err, rcon.ErrAuth):
		return "autenticacao RCon recusada"
	case errors.Is(err, rcon.ErrTimeout) || errors.Is(err, context.DeadlineExceeded):
		return "sem resposta RCon (timeout)"
	case errors.Is(err, rcon.ErrSessionLost):
		return "sessao RCon perdida"
	case errors.Is(err, rcon.ErrClosed):
		return "conexao RCon encerrada"
	default:
		return "RCon indisponivel"
	}
}

func (s *Server) instanceUpdatePrecheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Store == nil {
		writeErr(w, cli.Codef(cli.ExitError, "armazenamento indisponivel"))
		return
	}
	inst, err := s.Store.R.GetInstance(r.Context(), id)
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %s", supervisor.ErrNotFound, id))
		return
	}

	warnings := make([]string, 0)

	// 1. Fila SteamCMD (pausada, ativa/lote, enfileirados)
	var queueRes UpdatePrecheckQueue
	if qp, ok := s.Jobs.(queuePauser); ok {
		queueRes.Paused = qp.Paused()
	}
	activeJobs, err := s.Store.R.ListActiveJobs(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	runningCount := 0
	for _, j := range activeJobs {
		if j.Queue != jobs.QueueSteamCMD {
			continue
		}
		switch j.Status {
		case jobs.StatusRunning:
			runningCount++
			if queueRes.ActiveJobType == "" {
				queueRes.ActiveJobType = j.JobType
			}
		case jobs.StatusQueued:
			queueRes.QueuedCount++
		}
	}
	queueRes.Busy = runningCount > 0 || queueRes.QueuedCount > 0

	if queueRes.Paused {
		warnings = append(warnings, "Fila SteamCMD esta pausada; retome a fila antes de aplicar atualizacoes para evitar parada prematura da instancia.")
	} else if runningCount > 1 {
		warnings = append(warnings, fmt.Sprintf("Fila SteamCMD ocupada por lote em andamento (%s, %d jobs ativos; %d aguardando).", queueRes.ActiveJobType, runningCount, queueRes.QueuedCount))
	} else if runningCount == 1 {
		warnings = append(warnings, fmt.Sprintf("Fila SteamCMD ocupada (%s em andamento; %d job(s) aguardando).", queueRes.ActiveJobType, queueRes.QueuedCount))
	} else if queueRes.QueuedCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Fila SteamCMD possui %d job(s) aguardando execucao.", queueRes.QueuedCount))
	}

	// 2. Saude RCon (somente leitura, sem vazar credenciais - ADR-05)
	var rconRes UpdatePrecheckRCon
	switch inst.Status {
	case supervisor.StatusStopped, supervisor.StatusCrashed, supervisor.StatusCrashLoop:
		rconRes = UpdatePrecheckRCon{OK: true, Detail: "instancia parada (RCon nao necessario)"}
	case supervisor.StatusRunning:
		if s.Sup == nil {
			rconRes = UpdatePrecheckRCon{OK: false, Detail: "supervisor indisponivel"}
			warnings = append(warnings, "RCon indisponivel: supervisor nao configurado.")
		} else {
			pctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, rerr := s.Sup.RCon(pctx, id, "players")
			cancel()
			if rerr == nil {
				rconRes = UpdatePrecheckRCon{OK: true, Detail: "conectado"}
			} else {
				rconRes = UpdatePrecheckRCon{OK: false, Detail: sanitizeRConPrecheckErr(rerr)}
				warnings = append(warnings, "RCon indisponivel: a parada graciosa falhara e a atualizacao nao conseguira encerrar o servidor automaticamente.")
			}
		}
	default:
		rconRes = UpdatePrecheckRCon{OK: false, Detail: fmt.Sprintf("instancia em estado %s", inst.Status)}
		warnings = append(warnings, fmt.Sprintf("Instancia em estado %s; aguarde estabilizar antes de atualizar.", inst.Status))
	}

	// 3. Espaco em disco no volume da instancia (sem expor caminho interno - ADR-05)
	diskFn := diskFreeBytes
	if s.DiskFree != nil {
		diskFn = s.DiskFree
	}
	var diskRes UpdatePrecheckDisk
	freeBytes, derr := diskFn(inst.RootPath)
	if derr != nil {
		diskRes = UpdatePrecheckDisk{
			FreeBytes:  0,
			Sufficient: false,
			Warning:    "Nao foi possivel verificar o espaco livre no volume da instancia.",
		}
		warnings = append(warnings, diskRes.Warning)
	} else if freeBytes < MinUpdateDiskFreeBytes {
		wmsg := fmt.Sprintf("Espaco livre baixo no volume da instancia (%.1f GiB disponiveis; recomendado >= 5 GiB).", float64(freeBytes)/float64(1<<30))
		diskRes = UpdatePrecheckDisk{
			FreeBytes:  freeBytes,
			Sufficient: false,
			Warning:    wmsg,
		}
		warnings = append(warnings, wmsg)
	} else {
		diskRes = UpdatePrecheckDisk{
			FreeBytes:  freeBytes,
			Sufficient: true,
		}
	}

	out := UpdatePrecheck{
		SteamCMDQueue: queueRes,
		RCon:          rconRes,
		Disk:          diskRes,
		Ready:         !queueRes.Paused && rconRes.OK,
		Warnings:      warnings,
	}
	writeJSON(w, http.StatusOK, out)
}
