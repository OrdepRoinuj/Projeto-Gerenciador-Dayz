package updates

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Chaves persistidas na tabela daemon_settings e limites seguros de frequencia.
const (
	SettingModCheckIntervalSec    = "mod_check_interval_sec"
	SettingServerCheckIntervalSec = "server_check_interval_sec"

	DefaultModCheckInterval    = 15 * time.Minute
	DefaultServerCheckInterval = 30 * time.Minute

	MinCheckInterval = time.Minute    // 60 s
	MaxCheckInterval = 24 * time.Hour // 86400 s

	ScopeAll    = "all"
	ScopeMods   = "mods"
	ScopeServer = "server"
)

// ErrCheckInProgress indica que ja existe uma verificacao em andamento para o escopo pedido.
var ErrCheckInProgress = errors.New("verificacao ja esta em andamento")

type skipAuditKey struct{}

// WithoutAudit retorna um contexto que evita auditoria duplicada quando o chamador (ex.: camada HTTP)
// registra o evento com ActorType e ActorIP completos.
func WithoutAudit(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipAuditKey{}, true)
}

func auditSkipped(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(skipAuditKey{}).(bool)
	return v
}

// CheckSummary resume o ultimo resultado de uma verificacao (sem segredos, ADR-05).
type CheckSummary struct {
	Status      string `json:"status"`                 // "ok" | "error"
	At          int64  `json:"at"`                     // epoch ms
	RequestedBy string `json:"requested_by,omitempty"` // "system" ou ator
	Checked     int    `json:"checked"`                // mods ou AppIDs verificados
	Enqueued    int    `json:"enqueued,omitempty"`     // downloads enfileirados (mods)
	Error       string `json:"error,omitempty"`        // mensagem resumida, sem credenciais
}

// ScheduleStatus descreve os intervalos efetivos e o estado atual das verificacoes.
type ScheduleStatus struct {
	ModCheckIntervalSec    int64         `json:"mod_check_interval_sec"`
	ServerCheckIntervalSec int64         `json:"server_check_interval_sec"`
	Paused                 bool          `json:"paused"`
	CheckingMods           bool          `json:"checking_mods"`
	CheckingServer         bool          `json:"checking_server"`
	LastModCheckAt         *int64        `json:"last_mod_check_at"`
	NextModCheckAt         *int64        `json:"next_mod_check_at"`
	LastServerCheckAt      *int64        `json:"last_server_check_at"`
	NextServerCheckAt      *int64        `json:"next_server_check_at"`
	LastModResult          *CheckSummary `json:"last_mod_result"`
	LastServerResult       *CheckSummary `json:"last_server_result"`
	UpdatedBy              string        `json:"updated_by,omitempty"`
	UpdatedAt              *int64        `json:"updated_at"`
}

// ForceCheckResult descreve o disparo assincrono de uma verificacao forcada.
type ForceCheckResult struct {
	Scope           string `json:"scope"`
	TriggeredMods   bool   `json:"triggered_mods"`
	TriggeredServer bool   `json:"triggered_server"`
	RequestedBy     string `json:"requested_by"`
}

func (s *Service) defaultModInterval() time.Duration {
	if s.Cfg != nil && s.Cfg.ModCheckInterval >= MinCheckInterval && s.Cfg.ModCheckInterval <= MaxCheckInterval {
		return s.Cfg.ModCheckInterval
	}
	return DefaultModCheckInterval
}

func (s *Service) defaultServerInterval() time.Duration {
	if s.Cfg != nil && s.Cfg.ServerCheckInterval >= MinCheckInterval && s.Cfg.ServerCheckInterval <= MaxCheckInterval {
		return s.Cfg.ServerCheckInterval
	}
	return DefaultServerCheckInterval
}

// LoadSchedule carrega os overrides de frequencia persistidos em daemon_settings,
// caindo nos valores de Config quando ausentes.
func (s *Service) LoadSchedule(ctx context.Context) error {
	s.init()
	modIv := s.defaultModInterval()
	srvIv := s.defaultServerInterval()
	var updatedBy string
	var updatedAt int64

	if s.Store != nil {
		rows, err := s.Store.R.ListDaemonSettings(ctx)
		if err != nil {
			return fmt.Errorf("updates: lendo daemon_settings: %w", err)
		}
		for _, r := range rows {
			switch r.Key {
			case SettingModCheckIntervalSec:
				if d, ok := parseStoredIntervalSec(r.Value); ok {
					modIv = d
					if r.UpdatedAt >= updatedAt {
						updatedAt = r.UpdatedAt
						updatedBy = r.UpdatedBy
					}
				}
			case SettingServerCheckIntervalSec:
				if d, ok := parseStoredIntervalSec(r.Value); ok {
					srvIv = d
					if r.UpdatedAt >= updatedAt {
						updatedAt = r.UpdatedAt
						updatedBy = r.UpdatedBy
					}
				}
			}
		}
	}

	s.mu.Lock()
	s.modInterval = modIv
	s.serverInterval = srvIv
	s.scheduleUpdatedBy = updatedBy
	s.scheduleUpdatedAt = updatedAt
	s.scheduleLoaded = true
	s.mu.Unlock()
	return nil
}

func (s *Service) ensureScheduleLoaded(ctx context.Context) {
	s.init()
	s.mu.Lock()
	loaded := s.scheduleLoaded
	s.mu.Unlock()
	if loaded {
		return
	}
	if err := s.LoadSchedule(ctx); err != nil {
		s.log().Warn("falha ao carregar daemon_settings; mantendo intervalos padrao", "err", err)
	}
}

func parseStoredIntervalSec(raw string) (time.Duration, bool) {
	sec, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	d := time.Duration(sec) * time.Second
	if d < MinCheckInterval || d > MaxCheckInterval {
		return 0, false
	}
	return d, true
}

func validateCheckInterval(name string, d time.Duration) error {
	if d < MinCheckInterval || d > MaxCheckInterval || d%time.Second != 0 {
		return cli.Codef(cli.ExitUsage, "%s deve estar entre %d e %d segundos inteiros", name, int(MinCheckInterval.Seconds()), int(MaxCheckInterval.Seconds()))
	}
	return nil
}

// ScheduleStatus devolve o snapshot atual do agendamento e das verificacoes.
func (s *Service) ScheduleStatus(ctx context.Context) ScheduleStatus {
	s.ensureScheduleLoaded(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scheduleStatusLocked()
}

func (s *Service) scheduleStatusLocked() ScheduleStatus {
	st := ScheduleStatus{
		ModCheckIntervalSec:    int64(s.modInterval / time.Second),
		ServerCheckIntervalSec: int64(s.serverInterval / time.Second),
		Paused:                 s.paused.Load(),
		CheckingMods:           s.checkingMods,
		CheckingServer:         s.checkingServer,
		UpdatedBy:              s.scheduleUpdatedBy,
	}
	if !s.lastModCheckAt.IsZero() {
		v := s.lastModCheckAt.UnixMilli()
		st.LastModCheckAt = &v
	}
	if !s.nextModCheckAt.IsZero() {
		v := s.nextModCheckAt.UnixMilli()
		st.NextModCheckAt = &v
	}
	if !s.lastServerCheckAt.IsZero() {
		v := s.lastServerCheckAt.UnixMilli()
		st.LastServerCheckAt = &v
	}
	if !s.nextServerCheckAt.IsZero() {
		v := s.nextServerCheckAt.UnixMilli()
		st.NextServerCheckAt = &v
	}
	if s.lastModResult != nil {
		cp := *s.lastModResult
		st.LastModResult = &cp
	}
	if s.lastServerResult != nil {
		cp := *s.lastServerResult
		st.LastServerResult = &cp
	}
	if s.scheduleUpdatedAt > 0 {
		v := s.scheduleUpdatedAt
		st.UpdatedAt = &v
	}
	return st
}

// UpdateSchedule valida, persiste os intervalos em daemon_settings, sinaliza o loop Run
// para resetar os timers a quente (sem reiniciar ordd nem tocar em DayZServer_x64.exe) e audita.
func (s *Service) UpdateSchedule(ctx context.Context, modInterval, serverInterval time.Duration, actor string) (ScheduleStatus, error) {
	s.ensureScheduleLoaded(ctx)
	actor = normalizeActor(actor)

	if err := validateCheckInterval(SettingModCheckIntervalSec, modInterval); err != nil {
		return ScheduleStatus{}, err
	}
	if err := validateCheckInterval(SettingServerCheckIntervalSec, serverInterval); err != nil {
		return ScheduleStatus{}, err
	}

	now := s.now()
	nowMs := now.UnixMilli()
	modSec := int64(modInterval / time.Second)
	srvSec := int64(serverInterval / time.Second)

	s.mu.Lock()
	prevModSec := int64(s.modInterval / time.Second)
	prevSrvSec := int64(s.serverInterval / time.Second)
	s.mu.Unlock()

	if s.Store != nil {
		err := s.Store.InTx(ctx, func(q *dbq.Queries) error {
			if err := q.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
				Key:       SettingModCheckIntervalSec,
				Value:     strconv.FormatInt(modSec, 10),
				UpdatedBy: actor,
				UpdatedAt: nowMs,
			}); err != nil {
				return err
			}
			return q.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
				Key:       SettingServerCheckIntervalSec,
				Value:     strconv.FormatInt(srvSec, 10),
				UpdatedBy: actor,
				UpdatedAt: nowMs,
			})
		})
		if err != nil {
			s.recordAudit(ctx, actor, "updates.schedule_update", audit.ResultFailure, map[string]any{
				"mod_check_interval_sec":         modSec,
				"server_check_interval_sec":      srvSec,
				"prev_mod_check_interval_sec":    prevModSec,
				"prev_server_check_interval_sec": prevSrvSec,
				"error":                          safeCheckError(err),
			})
			return ScheduleStatus{}, fmt.Errorf("updates: salvando agendamento: %w", err)
		}
	}

	s.mu.Lock()
	modChanged := s.modInterval != modInterval
	srvChanged := s.serverInterval != serverInterval
	s.modInterval = modInterval
	s.serverInterval = serverInterval
	s.scheduleUpdatedBy = actor
	s.scheduleUpdatedAt = nowMs
	s.scheduleLoaded = true
	if s.runCtx != nil {
		if modChanged || s.nextModCheckAt.IsZero() {
			s.nextModCheckAt = now.Add(modInterval)
		}
		if srvChanged || s.nextServerCheckAt.IsZero() {
			s.nextServerCheckAt = now.Add(serverInterval)
		}
	}
	st := s.scheduleStatusLocked()
	reconfigCh := s.reconfig
	s.mu.Unlock()

	select {
	case reconfigCh <- struct{}{}:
	default:
	}

	s.recordAudit(ctx, actor, "updates.schedule_update", audit.ResultSuccess, map[string]any{
		"mod_check_interval_sec":         modSec,
		"server_check_interval_sec":      srvSec,
		"prev_mod_check_interval_sec":    prevModSec,
		"prev_server_check_interval_sec": prevSrvSec,
	})
	return st, nil
}

// ForceCheck dispara uma verificacao assincrona sob demanda ("all", "mods" ou "server") com
// controle single-flight por escopo, vinculada ao ciclo de vida do servico e controlada por wg.
func (s *Service) ForceCheck(ctx context.Context, scope, actor string) (ForceCheckResult, error) {
	s.init()
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = ScopeAll
	}
	switch scope {
	case ScopeAll, ScopeMods, ScopeServer:
	default:
		return ForceCheckResult{}, cli.Codef(cli.ExitUsage, "escopo de verificacao invalido %q (use all, mods ou server)", scope)
	}
	actor = normalizeActor(actor)

	wantMods := scope == ScopeAll || scope == ScopeMods
	wantServer := scope == ScopeAll || scope == ScopeServer

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return ForceCheckResult{}, cli.Codef(cli.ExitPrecondition, "servico de atualizacoes esta encerrando")
	}
	triggerMods := wantMods && !s.checkingMods
	triggerServer := wantServer && !s.checkingServer
	if !triggerMods && !triggerServer {
		s.mu.Unlock()
		err := cli.WithCode(cli.ExitConflict, fmt.Errorf("%w (%s)", ErrCheckInProgress, scope))
		s.recordAudit(ctx, actor, "updates.check_forced", audit.ResultFailure, map[string]any{
			"scope": scope,
			"error": ErrCheckInProgress.Error(),
		})
		return ForceCheckResult{}, err
	}
	if triggerMods {
		s.checkingMods = true
	}
	if triggerServer {
		s.checkingServer = true
	}
	bctx := s.runCtx
	if bctx == nil {
		bctx = context.WithoutCancel(ctx)
	}
	goroutines := 0
	if triggerMods {
		goroutines++
	}
	if triggerServer {
		goroutines++
	}
	// s.wg.Add dentro de s.mu evita corrida com s.wg.Wait no encerramento de Run.
	s.wg.Add(goroutines)
	s.mu.Unlock()

	if triggerMods {
		s.publishForceCheck(steamcmd.KindStatus, fmt.Sprintf("verificacao forcada de mods iniciada por %s", actor))
		go func() {
			defer s.wg.Done()
			defer s.releaseCheck(true, false)
			if err := s.checkModsAs(bctx, actor); err != nil && bctx.Err() == nil {
				s.log().Warn("verificacao forcada de mods falhou", "actor", actor, "err", err)
				s.publishForceCheck(steamcmd.KindError, "verificacao forcada de mods falhou: "+safeCheckError(err))
				return
			}
			if bctx.Err() == nil {
				st := s.ScheduleStatus(bctx)
				checked, enqueued := 0, 0
				if st.LastModResult != nil {
					checked, enqueued = st.LastModResult.Checked, st.LastModResult.Enqueued
				}
				s.publishForceCheck(steamcmd.KindStatus, fmt.Sprintf("verificacao forcada de mods concluida: %d verificados, %d download(s) enfileirado(s)", checked, enqueued))
			}
		}()
	}
	if triggerServer {
		s.publishForceCheck(steamcmd.KindStatus, fmt.Sprintf("verificacao forcada do servidor iniciada por %s", actor))
		go func() {
			defer s.wg.Done()
			defer s.releaseCheck(false, true)
			if err := s.checkServerAs(bctx, actor, "force_check"); err != nil && bctx.Err() == nil {
				s.log().Warn("verificacao forcada do servidor falhou", "actor", actor, "err", err)
			}
		}()
	}

	s.recordAudit(ctx, actor, "updates.check_forced", audit.ResultSuccess, map[string]any{
		"scope":            scope,
		"triggered_mods":   triggerMods,
		"triggered_server": triggerServer,
	})
	return ForceCheckResult{
		Scope:           scope,
		TriggeredMods:   triggerMods,
		TriggeredServer: triggerServer,
		RequestedBy:     actor,
	}, nil
}

func (s *Service) publishForceCheck(kind, text string) {
	if s.Runner == nil || s.Runner.Stream == nil {
		return
	}
	s.Runner.Stream.Publish(steamcmd.StreamEvent{
		Kind:      kind,
		Operation: "force_check",
		Text:      text,
	})
}

func (s *Service) tryAcquireCheck(mods, server bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if (mods && s.checkingMods) || (server && s.checkingServer) {
		return false
	}
	if mods {
		s.checkingMods = true
	}
	if server {
		s.checkingServer = true
	}
	return true
}

func (s *Service) releaseCheck(mods, server bool) {
	s.mu.Lock()
	if mods {
		s.checkingMods = false
	}
	if server {
		s.checkingServer = false
	}
	s.mu.Unlock()
}

func (s *Service) recordModCheck(requestedBy string, checked, enqueued int, err error) {
	now := s.now()
	sum := &CheckSummary{
		Status:      "ok",
		At:          now.UnixMilli(),
		RequestedBy: requestedBy,
		Checked:     checked,
		Enqueued:    enqueued,
	}
	if err != nil {
		sum.Status = "error"
		sum.Error = safeCheckError(err)
	}
	s.mu.Lock()
	s.lastModCheckAt = now
	s.lastModResult = sum
	s.mu.Unlock()
}

func (s *Service) recordServerCheck(requestedBy string, checked int, err error) {
	now := s.now()
	sum := &CheckSummary{
		Status:      "ok",
		At:          now.UnixMilli(),
		RequestedBy: requestedBy,
		Checked:     checked,
	}
	if err != nil {
		sum.Status = "error"
		sum.Error = safeCheckError(err)
	}
	s.mu.Lock()
	s.lastServerCheckAt = now
	s.lastServerResult = sum
	s.mu.Unlock()
}

func (s *Service) recordAudit(ctx context.Context, actor, action, result string, meta map[string]any) {
	if s.Audit == nil || auditSkipped(ctx) {
		return
	}
	actorType := audit.ActorUser
	if actor == "" || actor == "system" {
		actor = "system"
		actorType = audit.ActorSystem
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Audit.Record(actx, audit.Entry{
		ActorType: actorType,
		ActorID:   actor,
		ActorIP:   "local",
		Action:    action,
		Result:    result,
		Metadata:  meta,
	}); err != nil {
		s.log().Error("falha ao auditar operacao de updates", "action", action, "err", err)
	}
}

func normalizeActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "system"
	}
	return actor
}

// safeCheckError resume erros para status/auditoria sem vazar linhas brutas ou segredos (ADR-05).
func safeCheckError(err error) string {
	if err == nil {
		return ""
	}
	var se *steamcmd.Error
	if errors.As(err, &se) {
		return fmt.Sprintf("steamcmd: %s", se.Code)
	}
	msg := strings.TrimSpace(err.Error())
	low := strings.ToLower(msg)
	for _, kw := range []string{"password", "passwd", "secret", "token", "bearer", "guard", "authorization", "cookie"} {
		if strings.Contains(low, kw) {
			return "falha interna na verificacao (detalhes omitidos)"
		}
	}
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}
