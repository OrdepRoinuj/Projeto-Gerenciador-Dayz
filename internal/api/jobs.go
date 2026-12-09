package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Provisioning e o que a API usa para criar e implantar instancias.
type Provisioning interface {
	Create(ctx context.Context, req provision.CreateRequest) (provision.Created, error)
	Redeploy(ctx context.Context, id, requestedBy string) (string, error)
	Delete(ctx context.Context, id string, purge bool) (provision.Deleted, error)
}

// JobControl cancela e registra jobs da fila.
type JobControl interface {
	Cancel(ctx context.Context, id string) error
	Track(ctx context.Context, jobType, instanceID, requestedBy string, payload any, fn func(ctx context.Context) error) error
	BeginInstanceJob(ctx context.Context, jobType, instanceID, requestedBy string, payload any) (string, func(runErr error), error)
}

// Job e a representacao de um job da fila.
type Job struct {
	ID          string  `json:"id"`
	Queue       string  `json:"queue"`
	InstanceID  *string `json:"instance_id"`
	Type        string  `json:"type"`
	Status      string  `json:"status"`
	Priority    int64   `json:"priority"`
	Attempt     int64   `json:"attempt"`
	ProgressPct *int64  `json:"progress_pct"`
	WorkshopID  string  `json:"workshop_id,omitempty"`
	Repair      bool    `json:"repair,omitempty"`
	Error       *string `json:"error"`
	ExitCode    int     `json:"exit_code,omitempty"`
	RequestedBy string  `json:"requested_by"`
	CreatedAt   int64   `json:"created_at"`
	StartedAt   *int64  `json:"started_at"`
	FinishedAt  *int64  `json:"finished_at"`
}

// JobRef e a resposta de operacoes que enfileiram trabalho.
type JobRef struct {
	InstanceID string `json:"instance_id"`
	JobID      string `json:"job_id"`
}

func toJob(j dbq.Job) Job {
	out := Job{ID: j.ID, Queue: j.Queue, InstanceID: j.InstanceID, Type: j.JobType, Status: j.Status, Priority: j.Priority,
		Attempt: j.Attempt, ProgressPct: j.ProgressPct, Error: j.ErrorMessage, RequestedBy: j.RequestedBy,
		CreatedAt: j.CreatedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt}
	if j.JobType == "download_mod" && j.PayloadJson != "" {
		// Extrai apenas campos nao sensiveis de download_mod (ADR-05).
		var pl struct {
			WorkshopID string `json:"workshop_id"`
			Repair     bool   `json:"repair"`
		}
		if err := json.Unmarshal([]byte(j.PayloadJson), &pl); err == nil {
			out.WorkshopID = pl.WorkshopID
			out.Repair = pl.Repair
		}
	}
	return out
}

func (s *Server) routesJobs(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/instances", s.createInstance)
	mux.HandleFunc("POST /v1/instances/{id}/deploy", s.deployInstance)
	mux.HandleFunc("DELETE /v1/instances/{id}", s.deleteInstance)
	mux.HandleFunc("GET /v1/jobs", s.listJobs)
	mux.HandleFunc("GET /v1/jobs/{id}", s.getJob)
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", s.cancelJob)
}

// actorOf e o nome de quem pediu (requested_by de jobs e revisoes).
func actorOf(r *http.Request) string { return principalOf(r).Name }

func (s *Server) createInstance(w http.ResponseWriter, r *http.Request) {
	if s.Prov == nil {
		writeErr(w, cli.Codef(cli.ExitError, "provisionamento indisponivel"))
		return
	}
	var req provision.CreateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	req.RequestedBy = actorOf(r)
	res, err := s.Prov.Create(s.opCtx(), req)
	// Nunca a senha: so os campos que descrevem a instancia.
	s.record(r, req.ID, "instance.create", err, map[string]any{"map": req.Map, "template": req.Template, "branch": req.Branch,
		"admin_password_informed": req.AdminPassword != ""})
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, res.ID, "criacao")
	writeJSON(w, http.StatusAccepted, JobRef{InstanceID: res.ID, JobID: res.JobID})
}

func (s *Server) deployInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Prov == nil {
		writeErr(w, cli.Codef(cli.ExitError, "provisionamento indisponivel"))
		return
	}
	jobID, err := s.Prov.Redeploy(s.opCtx(), id, actorOf(r))
	s.record(r, id, "instance.deploy", err, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, JobRef{InstanceID: id, JobID: jobID})
}

func parseBoolQuery(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// deleteInstance exclui a instancia (parada). O registro de auditoria guarda o instance_id: e por
// ele que "ordd firewall sync" encontra e remove as regras da instancia excluida.
func (s *Server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Prov == nil {
		writeErr(w, cli.Codef(cli.ExitError, "provisionamento indisponivel"))
		return
	}
	q := r.URL.Query()
	purge := parseBoolQuery(q.Get("purge_files")) || parseBoolQuery(q.Get("purge"))
	if r.Body != nil && r.ContentLength != 0 {
		var body struct {
			PurgeFiles *bool `json:"purge_files"`
			Purge      *bool `json:"purge"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body)
		if err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
		if body.PurgeFiles != nil {
			purge = *body.PurgeFiles
		} else if body.Purge != nil {
			purge = *body.Purge
		}
	}
	res, err := s.Prov.Delete(s.opCtx(), id, purge)
	s.record(r, id, "instance.delete", err, map[string]any{
		"purge":          purge,
		"purge_files":    purge,
		"root":           res.Root,
		"cancelled_jobs": res.Cancelled,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// canSeeJob aplica o filtro de escopo RBAC a um job:
// - jobs vinculados a uma instancia (instance_id != ""): exige papel >= Viewer naquela instancia;
// - jobs globais sem instancia (instance_id == nil ou ""): exige papel global >= Viewer.
func canSeeJob(p auth.Principal, instanceID *string) bool {
	if instanceID != nil && *instanceID != "" {
		return p.CanSee(*instanceID)
	}
	return p.Global >= auth.RoleViewer
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	queue := r.URL.Query().Get("queue")
	if queue == "" {
		queue = "steamcmd"
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	p := principalOf(r)
	fetchLimit := limit
	if p.Global < auth.RoleViewer && fetchLimit < 500 {
		fetchLimit = 500
	}
	list, err := s.Store.R.ListRecentJobs(r.Context(), dbq.ListRecentJobsParams{Queue: queue, Limit: int64(fetchLimit)})
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]Job, 0, min(len(list), limit))
	for _, j := range list {
		if !canSeeJob(p, j.InstanceID) {
			continue
		}
		out = append(out, toJob(j))
		if len(out) >= limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.Store.R.GetJob(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "job %s nao existe", r.PathValue("id")))
		return
	}
	if !canSeeJob(principalOf(r), j.InstanceID) {
		instID := ""
		if j.InstanceID != nil {
			instID = *j.InstanceID
		}
		err := cli.Codef(cli.ExitAuth, "permissao insuficiente para visualizar este job")
		s.recordDenied(r, instID, "GET /v1/jobs/{id}", err)
		writeErr(w, err)
		return
	}
	out := toJob(j)
	if out.Status == "failed" {
		if code := s.jobExitCode(out.ID); code != 0 {
			out.ExitCode = code
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Jobs == nil {
		writeErr(w, cli.Codef(cli.ExitError, "fila indisponivel"))
		return
	}
	err := s.Jobs.Cancel(r.Context(), id)
	s.record(r, "", "job.cancel", err, map[string]any{"job_id": id})
	if err != nil {
		writeErr(w, err)
		return
	}
	j, _ := s.Store.R.GetJob(r.Context(), id)
	writeJSON(w, http.StatusOK, toJob(j))
}
