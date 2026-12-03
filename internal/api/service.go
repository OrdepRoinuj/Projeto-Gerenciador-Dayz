package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// PolicyControl e o que a API usa das politicas operacionais nao sensiveis (store.OperationalPolicies).
type PolicyControl interface {
	Snapshot() store.OperationalPoliciesSnapshot
	Entries() []store.PolicyEntry
	Update(ctx context.Context, patch store.OperationalPoliciesPatch, actor string) (store.OperationalPoliciesSnapshot, []store.PolicyChange, error)
	Reset(ctx context.Context, keys ...string) (store.OperationalPoliciesSnapshot, []store.PolicyChange, error)
}

// ServicePolicyView descreve uma politica operacional nao sensivel retornada por /v1/service/config.
type ServicePolicyView struct {
	Key           string `json:"key"`
	Subsystem     string `json:"subsystem"`
	Value         int64  `json:"value"`
	DefaultValue  int64  `json:"default_value"`
	OverrideValue *int64 `json:"override_value"`
	Source        string `json:"source"` // "default" | "override"
	Min           int64  `json:"min"`
	Max           int64  `json:"max"`
	AllowZero     bool   `json:"allow_zero,omitempty"`
	UpdatedBy     string `json:"updated_by,omitempty"`
	UpdatedAt     *int64 `json:"updated_at"`
}

// ServiceConfigResponse e a resposta de GET e PUT /v1/service/config.
type ServiceConfigResponse struct {
	Policies []ServicePolicyView `json:"policies"`
}

// ServiceConfigUpdateRequest e o corpo estrito de PUT /v1/service/config.
type ServiceConfigUpdateRequest struct {
	ClientUpdateMaxDelaySec *int64   `json:"client_update_max_delay_sec,omitempty"`
	DepotKeepVersions       *int64   `json:"depot_keep_versions,omitempty"`
	LogRetentionDays        *int64   `json:"log_retention_days,omitempty"`
	WipeRetentionDays       *int64   `json:"wipe_retention_days,omitempty"`
	SteamCMDRetries         *int64   `json:"steamcmd_retries,omitempty"`
	Reset                   []string `json:"reset,omitempty"`
	ResetAll                bool     `json:"reset_all,omitempty"`
}

type policyAuditDiff struct {
	Prev       int64  `json:"prev"`
	Next       int64  `json:"next"`
	PrevSource string `json:"prev_source"`
	NextSource string `json:"next_source"`
}

// ServiceControl e o que a API usa do pacote internal/servicecontrol (spec §12.9).
type ServiceControl interface {
	Status(ctx context.Context) servicecontrol.Status
	RefreshDoctor(ctx context.Context) *servicecontrol.DoctorSummary
	SubsystemRequiresMFA(id string) (bool, error)
	StartSubsystem(id string) (servicecontrol.SubsystemState, error)
	StopSubsystem(id, actor string) (servicecontrol.SubsystemState, error)
	CanRestart() error
	CanStop() error
	ScheduleRestart() error
	ScheduleStop() error
}

// ServiceActionResponse e a resposta 202 Accepted de restart/stop do servico.
type ServiceActionResponse struct {
	Accepted bool   `json:"accepted"`
	Action   string `json:"action"`
	Message  string `json:"message"`
}

func (s *Server) routesService(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/service/status", s.serviceStatus)
	mux.HandleFunc("GET /v1/service/config", s.serviceConfigGet)
	mux.HandleFunc("PUT /v1/service/config", s.serviceConfigPut)
	mux.HandleFunc("POST /v1/service/restart", s.serviceRestart)
	mux.HandleFunc("POST /v1/service/stop", s.serviceStop)
	mux.HandleFunc("POST /v1/service/subsystems/{name}/start", s.subsystemStart)
	mux.HandleFunc("POST /v1/service/subsystems/{name}/stop", s.subsystemStop)
}

func (s *Server) policiesOrErr(w http.ResponseWriter) bool {
	if s.Policies == nil {
		writeErr(w, cli.Codef(cli.ExitError, "politicas operacionais indisponiveis"))
		return false
	}
	return true
}

func toServiceConfigResponse(entries []store.PolicyEntry) ServiceConfigResponse {
	views := make([]ServicePolicyView, 0, len(entries))
	for _, e := range entries {
		var ov *int64
		if e.Source == store.SourceOverride {
			v := e.Value
			ov = &v
		}
		var ts *int64
		if e.UpdatedAt != nil {
			v := *e.UpdatedAt
			ts = &v
		}
		views = append(views, ServicePolicyView{
			Key:           e.Key,
			Subsystem:     e.Subsystem,
			Value:         e.Value,
			DefaultValue:  e.DefaultValue,
			OverrideValue: ov,
			Source:        e.Source,
			Min:           e.Min,
			Max:           e.Max,
			AllowZero:     e.AllowZero,
			UpdatedBy:     e.UpdatedBy,
			UpdatedAt:     ts,
		})
	}
	return ServiceConfigResponse{Policies: views}
}

func (s *Server) serviceConfigGet(w http.ResponseWriter, _ *http.Request) {
	if !s.policiesOrErr(w) {
		return
	}
	writeJSON(w, http.StatusOK, toServiceConfigResponse(s.Policies.Entries()))
}

func validateServiceConfigUpdate(req ServiceConfigUpdateRequest) (store.OperationalPoliciesPatch, []string, bool, error) {
	patch := store.OperationalPoliciesPatch{
		ClientUpdateMaxDelaySec: req.ClientUpdateMaxDelaySec,
		DepotKeepVersions:       req.DepotKeepVersions,
		LogRetentionDays:        req.LogRetentionDays,
		WipeRetentionDays:       req.WipeRetentionDays,
		SteamCMDRetries:         req.SteamCMDRetries,
	}
	updatedKeys := map[string]bool{}
	checkField := func(key string, ptr *int64) error {
		if ptr == nil {
			return nil
		}
		if err := store.ValidateOperationalPolicy(key, *ptr); err != nil {
			return err
		}
		updatedKeys[key] = true
		return nil
	}
	if err := checkField(store.PolicyClientUpdateMaxDelaySec, patch.ClientUpdateMaxDelaySec); err != nil {
		return patch, nil, false, err
	}
	if err := checkField(store.PolicyDepotKeepVersions, patch.DepotKeepVersions); err != nil {
		return patch, nil, false, err
	}
	if err := checkField(store.PolicyLogRetentionDays, patch.LogRetentionDays); err != nil {
		return patch, nil, false, err
	}
	if err := checkField(store.PolicyWipeRetentionDays, patch.WipeRetentionDays); err != nil {
		return patch, nil, false, err
	}
	if err := checkField(store.PolicySteamCMDRetries, patch.SteamCMDRetries); err != nil {
		return patch, nil, false, err
	}
	hasPatch := len(updatedKeys) > 0

	if req.ResetAll {
		if hasPatch || len(req.Reset) > 0 {
			return patch, nil, false, cli.Codef(cli.ExitUsage, "reset_all nao pode ser combinado com atualizacoes ou reset seletivo")
		}
		return patch, nil, false, nil
	}
	if !hasPatch && len(req.Reset) == 0 {
		return patch, nil, false, cli.Codef(cli.ExitUsage, "nenhuma politica operacional ou reset informado")
	}

	seenReset := make(map[string]bool, len(req.Reset))
	resetKeys := make([]string, 0, len(req.Reset))
	for _, k := range req.Reset {
		if !store.IsOperationalPolicyKey(k) {
			return patch, nil, false, cli.Codef(cli.ExitUsage, "politica operacional desconhecida em reset: %q", k)
		}
		if updatedKeys[k] {
			return patch, nil, false, cli.Codef(cli.ExitUsage, "chave %q nao pode ser atualizada e resetada na mesma requisicao", k)
		}
		if !seenReset[k] {
			seenReset[k] = true
			resetKeys = append(resetKeys, k)
		}
	}
	return patch, resetKeys, hasPatch, nil
}

func (s *Server) serviceConfigPut(w http.ResponseWriter, r *http.Request) {
	if !s.policiesOrErr(w) {
		return
	}
	var req ServiceConfigUpdateRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	patch, resetKeys, hasPatch, err := validateServiceConfigUpdate(req)
	if err != nil {
		writeErr(w, err)
		return
	}

	var allChanges []store.PolicyChange
	if req.ResetAll {
		_, changes, rerr := s.Policies.Reset(s.opCtx())
		if rerr != nil {
			s.record(r, "", "service.config.update", rerr, map[string]any{"reset_all": true})
			writeErr(w, rerr)
			return
		}
		allChanges = append(allChanges, changes...)
	} else {
		if hasPatch {
			_, changes, uerr := s.Policies.Update(s.opCtx(), patch, actorOf(r))
			if uerr != nil {
				s.record(r, "", "service.config.update", uerr, nil)
				writeErr(w, uerr)
				return
			}
			allChanges = append(allChanges, changes...)
		}
		if len(resetKeys) > 0 {
			_, changes, rerr := s.Policies.Reset(s.opCtx(), resetKeys...)
			if rerr != nil {
				s.record(r, "", "service.config.update", rerr, map[string]any{"reset": resetKeys})
				writeErr(w, rerr)
				return
			}
			allChanges = append(allChanges, changes...)
		}
	}

	changed := make(map[string]policyAuditDiff, len(allChanges))
	for _, ch := range allChanges {
		changed[ch.Key] = policyAuditDiff{
			Prev:       ch.PrevValue,
			Next:       ch.NextValue,
			PrevSource: ch.PrevSource,
			NextSource: ch.NextSource,
		}
	}
	meta := map[string]any{
		"changed":   changed,
		"reset_all": req.ResetAll,
	}
	if len(resetKeys) > 0 {
		meta["reset"] = resetKeys
	}
	s.record(r, "", "service.config.update", nil, meta)
	writeJSON(w, http.StatusOK, toServiceConfigResponse(s.Policies.Entries()))
}

func (s *Server) serviceOrErr(w http.ResponseWriter) bool {
	if s.Service == nil {
		writeErr(w, cli.Codef(cli.ExitError, "controle de servico indisponivel"))
		return false
	}
	return true
}

func (s *Server) serviceStatus(w http.ResponseWriter, r *http.Request) {
	if !s.serviceOrErr(w) {
		return
	}
	if r.URL.Query().Get("refresh_doctor") == "1" {
		_ = s.Service.RefreshDoctor(r.Context())
	}
	writeJSON(w, http.StatusOK, s.Service.Status(s.opCtx()))
}

func (s *Server) serviceRestart(w http.ResponseWriter, r *http.Request) {
	if !s.serviceOrErr(w) {
		return
	}
	if err := s.Service.CanRestart(); err != nil {
		s.record(r, "", "service.restart", err, nil)
		if errors.Is(err, servicecontrol.ErrUnsupportedMode) {
			writeErr(w, cli.Codef(cli.ExitPrecondition, "%v", err))
			return
		}
		writeErr(w, err)
		return
	}
	s.record(r, "", "service.restart", nil, nil)
	writeJSON(w, http.StatusAccepted, ServiceActionResponse{
		Accepted: true,
		Action:   "restart",
		Message:  "reinicio do ToxicLoopZDaemon agendado; as instancias DayZ continuam rodando",
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if err := s.Service.ScheduleRestart(); err != nil {
		if s.Log != nil {
			s.Log.Error("falha ao agendar restart-self apos HTTP 202", "err", err)
		} else {
			slog.Error("falha ao agendar restart-self apos HTTP 202", "err", err)
		}
	}
}

func (s *Server) serviceStop(w http.ResponseWriter, r *http.Request) {
	if !s.serviceOrErr(w) {
		return
	}
	if err := s.Service.CanStop(); err != nil {
		s.record(r, "", "service.stop", err, nil)
		if errors.Is(err, servicecontrol.ErrUnsupportedMode) {
			writeErr(w, cli.Codef(cli.ExitPrecondition, "%v", err))
			return
		}
		writeErr(w, err)
		return
	}
	s.record(r, "", "service.stop", nil, nil)
	writeJSON(w, http.StatusAccepted, ServiceActionResponse{
		Accepted: true,
		Action:   "stop",
		Message:  "parada do ToxicLoopZDaemon agendada; as instancias DayZ continuam rodando",
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if err := s.Service.ScheduleStop(); err != nil {
		if s.Log != nil {
			s.Log.Error("falha ao agendar parada do servico apos HTTP 202", "err", err)
		} else {
			slog.Error("falha ao agendar parada do servico apos HTTP 202", "err", err)
		}
	}
}

func (s *Server) subsystemStart(w http.ResponseWriter, r *http.Request) {
	if !s.serviceOrErr(w) {
		return
	}
	name := r.PathValue("name")
	st, err := s.Service.StartSubsystem(name)
	s.record(r, "", "service.subsystem.start", err, map[string]any{"subsystem": name})
	if err != nil {
		if errors.Is(err, servicecontrol.ErrUnknownSubsystem) {
			writeErr(w, cli.Codef(cli.ExitUsage, "%v", err))
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) subsystemStop(w http.ResponseWriter, r *http.Request) {
	if !s.serviceOrErr(w) {
		return
	}
	name := r.PathValue("name")
	reqMFA, err := s.Service.SubsystemRequiresMFA(name)
	if err != nil {
		if errors.Is(err, servicecontrol.ErrUnknownSubsystem) {
			writeErr(w, cli.Codef(cli.ExitUsage, "%v", err))
			return
		}
		writeErr(w, err)
		return
	}
	if reqMFA {
		// Exige TOTP em acesso remoto e rejeita API keys explicitamente via stepUp (spec §3.4, §12.9).
		if err := s.stepUp(r, principalOf(r)); err != nil {
			s.recordDenied(r, "", "POST /v1/service/subsystems/"+name+"/stop", err)
			writeErr(w, err)
			return
		}
	}
	st, err := s.Service.StopSubsystem(name, actorOf(r))
	s.record(r, "", "service.subsystem.stop", err, map[string]any{"subsystem": name})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
