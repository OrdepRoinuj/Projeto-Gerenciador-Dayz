package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
)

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
	mux.HandleFunc("POST /v1/service/restart", s.serviceRestart)
	mux.HandleFunc("POST /v1/service/stop", s.serviceStop)
	mux.HandleFunc("POST /v1/service/subsystems/{name}/start", s.subsystemStart)
	mux.HandleFunc("POST /v1/service/subsystems/{name}/stop", s.subsystemStop)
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
