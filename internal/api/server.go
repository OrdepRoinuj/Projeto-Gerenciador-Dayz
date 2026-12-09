package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
)

// ActorHeader traz o usuario do SO que chamou a CLI. Na F1 o pipe so aceita Administrators,
// a conta de servico e o dono do daemon (ACL do pipe), entao o valor e registrado como informado.
const ActorHeader = "X-Ord-Actor"

// Lifecycle e o que a API usa do supervisor.
type Lifecycle interface {
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string, opt supervisor.StopOptions) error
	Relink(ctx context.Context, id string) (depot.RelinkResult, error)
	Restart(ctx context.Context, id string, opt supervisor.RestartOptions) error
	RCon(ctx context.Context, id, command string) (string, error)
}

// Server atende a API local.
type Server struct {
	Store    *store.Store
	Sup      Lifecycle
	Prov     Provisioning // opcional nos testes
	Jobs     JobControl
	Mods     ModControl
	Updates  UpdateControl // opcional nos testes (mod check / sync)
	Backups  BackupControl
	Settings SettingsControl
	Audit    *audit.Logger
	Auth     *auth.Service // [F2] API HTTP; nil = so o pipe local
	Log      *slog.Logger
	Version  string

	CORSOrigins  []string               // ORD_CORS_ORIGINS (so desenvolvimento)
	TrustedProxy string                 // ORD_TRUSTED_PROXY: none (padrao), cloudflare ou xff
	Web          fs.FS                  // build do ord-web (web.Dist()); nil = sem interface web
	Content      ContentControl         // [F3] editor de conteudo; opcional nos testes
	ContentMaxMB int                    // ORD_CONTENT_MAX_FILE_MB
	Service      ServiceControl         // [F2 / CR-001] controle de servico e subsistemas; opcional nos testes
	Policies     PolicyControl          // politicas operacionais nao sensiveis em daemon_settings; opcional nos testes
	SteamStream  *steamcmd.StreamBroker // opcional: streaming sanitizado do SteamCMD

	// ctx do daemon: as operacoes de ciclo de vida usam este contexto, nao o da requisicao,
	// para que fechar a CLI no meio de um start nao abandone a readiness.
	ctxOnce        sync.Once
	ctx            context.Context
	events         hub // WebSocket /api/events
	consoleClients atomic.Int32
}

// Handler e a API do pipe local: toda chamada e do Owner local (spec §3.4).
func (s *Server) Handler() http.Handler { return s.mux() }

// DefaultVersion e o fallback limpo de versao quando o binario nao recebe -ldflags.
const DefaultVersion = "v1.0.0-alpha"

func (s *Server) effectiveVersion() string {
	v := strings.TrimSpace(s.Version)
	if v == "" || strings.EqualFold(v, "dev") {
		return DefaultVersion
	}
	return v
}

// mux monta as rotas /v1, compartilhadas pelo pipe e pela API HTTP.
func (s *Server) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, Health{Version: s.effectiveVersion()})
	})
	mux.HandleFunc("GET /v1/instances", s.listInstances)
	mux.HandleFunc("GET /v1/instances/{id}", s.getInstance)
	mux.HandleFunc("POST /v1/instances/{id}/start", s.start)
	mux.HandleFunc("POST /v1/instances/{id}/stop", s.stop)
	mux.HandleFunc("POST /v1/instances/{id}/restart", s.restart)
	mux.HandleFunc("POST /v1/instances/{id}/relink", s.relink)
	mux.HandleFunc("GET /v1/audit/verify", s.verifyAudit)
	mux.HandleFunc("GET /v1/audit", s.listAudit)
	s.routesJobs(mux)
	s.routesOmega(mux)
	s.routesMods(mux)
	s.routesUpdates(mux)
	s.routesBackups(mux)
	s.routesSettings(mux)
	s.routesUsers(mux)
	s.routesContent(mux)
	s.routesService(mux)
	return mux
}

func (s *Server) bind(ctx context.Context) {
	s.ctxOnce.Do(func() {
		s.ctx = ctx
		if s.Log == nil {
			s.Log = slog.New(slog.DiscardHandler)
		}
	})
}

// Serve atende o pipe local em ln ate ctx acabar.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.bind(ctx)
	return s.serve(ctx, ln, s.Handler(), "", "")
}

// ServeRemote atende a API HTTP [F2] em ln (TLS direto quando cert e key sao informados).
func (s *Server) ServeRemote(ctx context.Context, ln net.Listener, certFile, keyFile string) error {
	s.bind(ctx)
	return s.serve(ctx, ln, s.RemoteHandler(), certFile, keyFile)
}

func (s *Server) serve(ctx context.Context, ln net.Listener, h http.Handler, certFile, keyFile string) error {
	hs := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	if certFile != "" {
		hs.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13}
	}
	errc := make(chan error, 1)
	go func() {
		if certFile != "" {
			errc <- hs.ServeTLS(ln, certFile, keyFile)
			return
		}
		errc <- hs.Serve(ln)
	}()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.Log.Warn("API encerrou com erro", "err", err)
		}
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func (s *Server) opCtx() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

func (s *Server) instanceView(ctx context.Context, id string) (Instance, error) {
	inst, err := s.Store.R.GetInstance(ctx, id)
	if err != nil {
		return Instance{}, fmt.Errorf("%w: %s", supervisor.ErrNotFound, id)
	}
	var cfg *dbq.InstanceServerCfg
	if c, err := s.Store.R.GetServerCfg(ctx, id); err == nil {
		cfg = &c
	}
	mods, err := s.Store.R.ListInstanceMods(ctx, id)
	if err != nil {
		return Instance{}, err
	}
	v := toInstance(inst, cfg, mods)
	if ls, ok := s.Sup.(liveSource); ok {
		if li, ok := ls.Live(id); ok {
			l := &Live{Players: li.Players, MaxPlayers: li.MaxPlayers, CPUPercent: math.Round(li.CPUPercent*10) / 10, PrivateMB: li.PrivateMB}
			if !li.At.IsZero() {
				l.At = li.At.UnixMilli()
			}
			if !li.MetricsAt.IsZero() {
				l.MetricsAt = li.MetricsAt.UnixMilli()
			}
			v.Runtime.Live = l
		}
	}
	if inst.RestartCron != nil && *inst.RestartCron != "" && inst.Status == "running" {
		if sched, err := cron.ParseStandard(*inst.RestartCron); err == nil {
			next := sched.Next(time.Now()).UnixMilli()
			v.Runtime.NextRestartAt = &next
		}
	}
	return v, nil
}

// liveSource e o supervisor real (os fakes dos testes podem nao implementar).
type liveSource interface {
	Live(id string) (supervisor.LiveInfo, bool)
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.R.ListInstances(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	p := principalOf(r)
	out := make([]Instance, 0, len(list))
	for _, i := range list {
		if !p.CanSee(i.ID) {
			continue
		}
		v, err := s.instanceView(r.Context(), i.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) {
	v, err := s.instanceView(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) record(r *http.Request, id, action string, opErr error, meta map[string]any) {
	if s.Audit == nil {
		return
	}
	res := audit.ResultSuccess
	if opErr != nil {
		res = audit.ResultFailure
		if meta == nil {
			meta = map[string]any{}
		}
		meta["error"] = opErr.Error()
	}
	s.recordResult(r, id, action, res, meta)
}

// recordResult grava a auditoria com o principal da requisicao (usuario, API key ou CLI local).
func (s *Server) recordResult(r *http.Request, id, action, res string, meta map[string]any) {
	if s.Audit == nil {
		return
	}
	p := principalOf(r)
	actorType := audit.ActorLocalCLI
	switch p.Kind {
	case auth.KindUser:
		actorType = audit.ActorUser
	case auth.KindAPIKey:
		actorType = audit.ActorAPIKey
	}
	name := p.Name
	if name == "" {
		name = "desconhecido"
	}
	actorIP := p.IP
	if actorIP == "" && p.Kind != auth.KindLocal {
		actorIP = s.clientIP(r)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.opCtx()), 5*time.Second)
	defer cancel()
	if err := s.Audit.Record(ctx, audit.Entry{ActorType: actorType, ActorID: name, ActorIP: actorIP,
		InstanceID: id, Action: action, Result: res, Metadata: meta}); err != nil {
		s.Log.Error("falha ao gravar auditoria", "action", action, "err", err)
	}
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Sup.Start(s.opCtx(), id)
	s.record(r, id, "instance.start", err, nil)
	s.respondInstance(w, r, id, err)
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req StopRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
			return
		}
	}
	if req.Force {
		if err := s.stepUp(r, principalOf(r)); err != nil {
			s.recordDenied(r, id, "instance.force_kill", err)
			writeErr(w, err)
			return
		}
	}
	if req.ForceAfterSec < 0 {
		writeErr(w, cli.Codef(cli.ExitUsage, "force_after_sec negativo"))
		return
	}
	err := s.Sup.Stop(s.opCtx(), id, supervisor.StopOptions{Force: req.Force, WarnMins: req.WarnMins, Reason: req.Reason,
		ForceAfter: time.Duration(req.ForceAfterSec) * time.Second})
	action := "instance.stop"
	if req.Force {
		action = "instance.force_kill"
	}
	s.record(r, id, action, err, map[string]any{"force": req.Force, "force_after_sec": req.ForceAfterSec})
	s.respondInstance(w, r, id, err)
}

func (s *Server) relink(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.Sup.Relink(s.opCtx(), id)
	meta := map[string]any{
		"created":    res.Summary.Created,
		"retargeted": res.Summary.Retargeted,
		"removed":    res.Summary.Removed,
		"kept":       res.Summary.Kept,
		"pending":    res.Summary.Pending,
	}
	s.record(r, id, "instance.relink", err, meta)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := RelinkResult{
		Changes: make([]LinkChange, 0, len(res.Changes)),
		Pending: make([]PendingLink, 0, len(res.Pending)),
		Summary: RelinkSummary{
			Created:    res.Summary.Created,
			Retargeted: res.Summary.Retargeted,
			Removed:    res.Summary.Removed,
			Kept:       res.Summary.Kept,
			Pending:    res.Summary.Pending,
		},
	}
	for _, c := range res.Changes {
		out.Changes = append(out.Changes, LinkChange{Link: c.Link, Action: c.Action, Target: c.Target})
	}
	for _, p := range res.Pending {
		out.Pending = append(out.Pending, PendingLink{WorkshopID: p.WorkshopID, Version: p.Version, Reason: p.Reason})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) respondInstance(w http.ResponseWriter, r *http.Request, id string, opErr error) {
	if opErr != nil {
		writeErr(w, opErr)
		return
	}
	v, err := s.instanceView(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) verifyAudit(w http.ResponseWriter, r *http.Request) {
	n, err := audit.Verify(r.Context(), s.Store)
	out := AuditVerify{Rows: n, OK: err == nil}
	if err != nil {
		out.Error = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

// AuditEvent e uma linha da auditoria (metadata_json nunca tem segredos).
type AuditEvent struct {
	ID         int64           `json:"id"`
	CreatedAt  int64           `json:"created_at"`
	ActorType  string          `json:"actor_type"`
	ActorID    string          `json:"actor_id"`
	ActorIP    string          `json:"actor_ip"`
	InstanceID *string         `json:"instance_id"`
	Action     string          `json:"action"`
	Result     string          `json:"result"`
	Metadata   json.RawMessage `json:"metadata"`
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	rows, err := s.Store.R.ListAuditFiltered(r.Context(), dbq.ListAuditFilteredParams{Action: q.Get("action"), Instance: q.Get("instance"),
		Actor: q.Get("actor"), Result: q.Get("result"), BeforeID: before, Lim: int64(limit)})
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]AuditEvent, 0, len(rows))
	for _, e := range rows {
		out = append(out, AuditEvent{ID: e.ID, CreatedAt: e.CreatedAt, ActorType: e.ActorType, ActorID: e.ActorID, ActorIP: e.ActorIp,
			InstanceID: e.InstanceID, Action: e.Action, Result: e.Result, Metadata: json.RawMessage(e.MetadataJson)})
	}
	writeJSON(w, http.StatusOK, out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := cli.Code(err)
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, supervisor.ErrNotFound):
		code, status = cli.ExitUsage, http.StatusNotFound
	case errors.Is(err, auth.ErrAuthBusy) || errors.Is(err, auth.ErrRateLimited) || errors.Is(err, auth.ErrMFALocked):
		code, status = cli.ExitAuth, http.StatusTooManyRequests
	case errors.Is(err, auth.ErrUnauthenticated):
		code, status = cli.ExitAuth, http.StatusUnauthorized
	case code == cli.ExitUsage:
		status = http.StatusBadRequest
	case code == cli.ExitAuth:
		status = http.StatusForbidden
	case code == cli.ExitConflict:
		status = http.StatusConflict
	case code == cli.ExitPrecondition:
		status = http.StatusPreconditionFailed
	case code == cli.ExitShutdownTimeout:
		status = http.StatusGatewayTimeout
	}
	writeJSON(w, status, Error{Message: err.Error(), ExitCode: code})
}

// writeErrDetails responde o erro com dados extras (o cliente recebe em Error.Details).
func writeErrDetails(w http.ResponseWriter, err error, details any) {
	rec := &statusRecorder{}
	writeErr(rec, err)
	var e Error
	_ = json.Unmarshal(rec.body, &e)
	e.Details, _ = json.Marshal(details)
	writeJSON(w, rec.status, e)
}

type statusRecorder struct {
	status int
	body   []byte
	h      http.Header
}

func (r *statusRecorder) Header() http.Header {
	if r.h == nil {
		r.h = http.Header{}
	}
	return r.h
}
func (r *statusRecorder) Write(b []byte) (int, error) {
	r.body = append(r.body, b...)
	return len(b), nil
}
func (r *statusRecorder) WriteHeader(s int) { r.status = s }

func (s *Server) restart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req RestartRequest
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	var warn []int
	if req.WarnMins != nil {
		warn = *req.WarnMins
	} else if inst, err := s.Store.R.GetInstance(r.Context(), id); err == nil {
		_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	}
	reason := req.Reason
	if reason == "" {
		reason = "manutencao"
	}
	run := func(ctx context.Context) error {
		return s.Sup.Restart(ctx, id, supervisor.RestartOptions{WarnMins: warn, Reason: reason})
	}
	var err error
	if s.Jobs != nil {
		err = s.Jobs.Track(s.opCtx(), "restart", id, actorOf(r), map[string]any{"reason": reason, "warn_mins": warn}, run)
	} else {
		err = run(s.opCtx())
	}
	s.record(r, id, "instance.restart", err, map[string]any{"reason": reason})
	s.respondInstance(w, r, id, err)
}
