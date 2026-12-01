// Package servicecontrol gerencia o status do daemon ToxicLoopZDaemon, o reinicio proprio
// destacado (restart-self) e o controle em memoria dos 5 subsistemas internos (spec §3.2, §12.9).
package servicecontrol

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sync"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
)

// MemoryBudgetMB e a meta de memoria privada do ordd (spec §2.2).
const MemoryBudgetMB = 40

// Erros de controle de subsistemas e servico.
var (
	ErrUnknownSubsystem = errors.New("servicecontrol: subsistema desconhecido")
	ErrUnsupportedMode  = errors.New("servicecontrol: operacao exige o daemon rodando como servico do SO")
)

// Subsystem representa um subsistema interno pausavel em memoria (estado volatil no boot).
type Subsystem struct {
	ID              string
	Name            string
	Description     string
	RequiresMFAStop bool
	SetPaused       func(bool)
	IsPaused        func() bool
}

// SubsystemState e a visao JSON de um subsistema em GET /v1/service/status.
type SubsystemState struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Description     string  `json:"description"`
	Status          string  `json:"status"` // "running" | "stopped"
	PausedSince     *int64  `json:"paused_since"`
	PausedBy        *string `json:"paused_by"`
	RequiresMFAStop bool    `json:"requires_mfa_stop"`
}

// ServiceInfo descreve o servico do SO (SCM no Windows).
type ServiceInfo struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	State     string `json:"state"`
	StartType string `json:"start_type"`
	Account   string `json:"account"`
	Binary    string `json:"binary"`
	Mode      string `json:"mode"` // "service" | "console"
}

// ProcessInfo descreve o processo ordd atual.
type ProcessInfo struct {
	PID            int     `json:"pid"`
	StartedAt      int64   `json:"started_at"`
	Version        string  `json:"version"`
	Commit         string  `json:"commit"`
	PrivateMB      float64 `json:"private_mb"`
	MemoryBudgetMB int     `json:"memory_budget_mb"`
}

// ListenersInfo descreve os listeners e integracoes ativos do daemon.
type ListenersInfo struct {
	NamedPipe         string `json:"named_pipe"`
	HTTPBind          string `json:"http_bind"`
	TLSEnabled        bool   `json:"tls_enabled"`
	WSClients         int    `json:"ws_clients"`
	DiscordConfigured bool   `json:"discord_configured"`
}

// DoctorSummary e o resumo cacheado do diagnostico (nunca bloqueia polls periodicos).
type DoctorSummary struct {
	OK        int   `json:"ok"`
	Warn      int   `json:"warn"`
	Error     int   `json:"error"`
	CheckedAt int64 `json:"checked_at"`
}

// Status e o payload canonico de GET /v1/service/status (CR-001 §2.1).
type Status struct {
	Service       ServiceInfo      `json:"service"`
	Process       ProcessInfo      `json:"process"`
	Listeners     ListenersInfo    `json:"listeners"`
	Subsystems    []SubsystemState `json:"subsystems"`
	DoctorSummary *DoctorSummary   `json:"doctor_summary"`
}

// Options configura o Controller.
type Options struct {
	Version           string
	Commit            string
	DataDir           string
	ConfigFile        string
	NamedPipe         string
	HTTPBind          string
	TLSEnabled        bool
	DiscordConfigured bool
	RunningAsService  bool
	Log               *slog.Logger
	WSClients         func() int
	DoctorTTL         time.Duration
	RunDoctor         func(ctx context.Context) DoctorSummary
	QueryService      func() (service.Status, error)
	SelfMemoryBytes   func() (uint64, error)
	SpawnRestart      func(exe string, pid int, dataDir, configFile string) error
	StopService       func() error
	CancelConsole     func() // fallback quando rodando em modo console
	ActionDelay       time.Duration
	Now               func() time.Time
	Subsystems        []Subsystem
}

type subMeta struct {
	spec        Subsystem
	pausedSince *int64
	pausedBy    *string
}

// Controller coordena o status do servico, o cache do doctor e o estado em memoria dos subsistemas.
type Controller struct {
	opt       Options
	log       *slog.Logger
	startedAt int64
	pid       int

	mu             sync.Mutex
	order          []string
	subs           map[string]*subMeta
	doctorCache    *DoctorSummary
	doctorUpdating bool
}

// New cria o Controller com todos os subsistemas ativos (running) no boot.
func New(opt Options) *Controller {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.QueryService == nil {
		opt.QueryService = service.Query
	}
	if opt.SelfMemoryBytes == nil {
		opt.SelfMemoryBytes = proc.SelfPrivateBytes
	}
	if opt.SpawnRestart == nil {
		opt.SpawnRestart = SpawnRestartSelf
	}
	if opt.StopService == nil {
		opt.StopService = service.Stop
	}
	if opt.DoctorTTL <= 0 {
		opt.DoctorTTL = 5 * time.Minute
	}
	if opt.ActionDelay <= 0 {
		opt.ActionDelay = 250 * time.Millisecond
	}
	c := &Controller{
		opt:       opt,
		log:       opt.Log.With("component", "servicecontrol"),
		startedAt: opt.Now().UnixMilli(),
		pid:       os.Getpid(),
		subs:      make(map[string]*subMeta, len(opt.Subsystems)),
	}
	for _, s := range opt.Subsystems {
		c.order = append(c.order, s.ID)
		c.subs[s.ID] = &subMeta{spec: s}
	}
	return c
}

// WarmDoctor dispara 1 execucao em background do doctor no boot para popular o cache inicial.
func (c *Controller) WarmDoctor(ctx context.Context) {
	if c.opt.RunDoctor == nil {
		return
	}
	c.triggerDoctorRefresh(ctx)
}

func (c *Controller) triggerDoctorRefresh(ctx context.Context) {
	if c.opt.RunDoctor == nil {
		return
	}
	c.mu.Lock()
	if c.doctorUpdating {
		c.mu.Unlock()
		return
	}
	c.doctorUpdating = true
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			c.doctorUpdating = false
			c.mu.Unlock()
		}()
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		sum := c.opt.RunDoctor(rctx)
		if sum.CheckedAt == 0 {
			sum.CheckedAt = c.opt.Now().UnixMilli()
		}
		c.mu.Lock()
		c.doctorCache = &sum
		c.mu.Unlock()
	}()
}

// RefreshDoctor atualiza o cache do doctor sob demanda (sincrono, com timeout).
func (c *Controller) RefreshDoctor(ctx context.Context) *DoctorSummary {
	if c.opt.RunDoctor == nil {
		return nil
	}
	sum := c.opt.RunDoctor(ctx)
	if sum.CheckedAt == 0 {
		sum.CheckedAt = c.opt.Now().UnixMilli()
	}
	c.mu.Lock()
	c.doctorCache = &sum
	c.mu.Unlock()
	cp := sum
	return &cp
}

// Status devolve o snapshot completo do daemon, listeners, subsistemas e resumo cacheado do doctor.
func (c *Controller) Status(ctx context.Context) Status {
	mode := "console"
	if c.opt.RunningAsService {
		mode = "service"
	}
	svcInfo := ServiceInfo{
		Name: service.Name,
		Mode: mode,
	}
	if st, err := c.opt.QueryService(); err == nil {
		svcInfo.Installed = st.Installed
		svcInfo.State = st.State
		svcInfo.StartType = st.StartType
		svcInfo.Account = st.Account
		svcInfo.Binary = st.Binary
	}
	if svcInfo.State == "" {
		if c.opt.RunningAsService {
			svcInfo.State = "running"
		} else {
			svcInfo.State = "console"
		}
	}

	var privMB float64
	if b, err := c.opt.SelfMemoryBytes(); err == nil {
		privMB = math.Round((float64(b)/(1<<20))*10) / 10
	}

	wsCount := 0
	if c.opt.WSClients != nil {
		wsCount = c.opt.WSClients()
	}

	c.mu.Lock()
	subs := make([]SubsystemState, 0, len(c.order))
	for _, id := range c.order {
		m := c.subs[id]
		paused := m.spec.IsPaused != nil && m.spec.IsPaused()
		st := "running"
		var since *int64
		var by *string
		if paused {
			st = "stopped"
			if m.pausedSince != nil {
				v := *m.pausedSince
				since = &v
			}
			if m.pausedBy != nil {
				v := *m.pausedBy
				by = &v
			}
		}
		subs = append(subs, SubsystemState{
			ID:              m.spec.ID,
			Name:            m.spec.Name,
			Description:     m.spec.Description,
			Status:          st,
			PausedSince:     since,
			PausedBy:        by,
			RequiresMFAStop: m.spec.RequiresMFAStop,
		})
	}
	var doc *DoctorSummary
	stale := false
	if c.doctorCache != nil {
		cp := *c.doctorCache
		doc = &cp
		if c.opt.Now().UnixMilli()-cp.CheckedAt > c.opt.DoctorTTL.Milliseconds() {
			stale = true
		}
	} else if c.opt.RunDoctor != nil {
		stale = true
	}
	c.mu.Unlock()

	if stale {
		c.triggerDoctorRefresh(ctx)
	}

	return Status{
		Service: svcInfo,
		Process: ProcessInfo{
			PID:            c.pid,
			StartedAt:      c.startedAt,
			Version:        c.opt.Version,
			Commit:         c.opt.Commit,
			PrivateMB:      privMB,
			MemoryBudgetMB: MemoryBudgetMB,
		},
		Listeners: ListenersInfo{
			NamedPipe:         c.opt.NamedPipe,
			HTTPBind:          c.opt.HTTPBind,
			TLSEnabled:        c.opt.TLSEnabled,
			WSClients:         wsCount,
			DiscordConfigured: c.opt.DiscordConfigured,
		},
		Subsystems:    subs,
		DoctorSummary: doc,
	}
}

// SubsystemRequiresMFA informa se parar o subsistema exige MFA.
func (c *Controller) SubsystemRequiresMFA(id string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.subs[id]
	if !ok {
		return false, fmt.Errorf("%w: %s", ErrUnknownSubsystem, id)
	}
	return m.spec.RequiresMFAStop, nil
}

// StartSubsystem retoma um subsistema pausado em memoria.
func (c *Controller) StartSubsystem(id string) (SubsystemState, error) {
	c.mu.Lock()
	m, ok := c.subs[id]
	if !ok {
		c.mu.Unlock()
		return SubsystemState{}, fmt.Errorf("%w: %s", ErrUnknownSubsystem, id)
	}
	if m.spec.SetPaused != nil {
		m.spec.SetPaused(false)
	}
	m.pausedSince = nil
	m.pausedBy = nil
	out := SubsystemState{
		ID:              m.spec.ID,
		Name:            m.spec.Name,
		Description:     m.spec.Description,
		Status:          "running",
		RequiresMFAStop: m.spec.RequiresMFAStop,
	}
	c.mu.Unlock()
	return out, nil
}

// StopSubsystem pausa suavemente um subsistema em memoria (nao persiste apos restart do daemon).
func (c *Controller) StopSubsystem(id, actor string) (SubsystemState, error) {
	c.mu.Lock()
	m, ok := c.subs[id]
	if !ok {
		c.mu.Unlock()
		return SubsystemState{}, fmt.Errorf("%w: %s", ErrUnknownSubsystem, id)
	}
	if m.spec.SetPaused != nil {
		m.spec.SetPaused(true)
	}
	now := c.opt.Now().UnixMilli()
	m.pausedSince = &now
	if actor != "" {
		a := actor
		m.pausedBy = &a
	}
	var since *int64
	var by *string
	if m.pausedSince != nil {
		v := *m.pausedSince
		since = &v
	}
	if m.pausedBy != nil {
		v := *m.pausedBy
		by = &v
	}
	out := SubsystemState{
		ID:              m.spec.ID,
		Name:            m.spec.Name,
		Description:     m.spec.Description,
		Status:          "stopped",
		PausedSince:     since,
		PausedBy:        by,
		RequiresMFAStop: m.spec.RequiresMFAStop,
	}
	c.mu.Unlock()
	return out, nil
}

// PausedSubsystems devolve os IDs dos subsistemas atualmente pausados.
func (c *Controller) PausedSubsystems() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, id := range c.order {
		m := c.subs[id]
		if m.spec.IsPaused != nil && m.spec.IsPaused() {
			out = append(out, id)
		}
	}
	return out
}

// CanRestart verifica as precondicoes de restart-self antes de enviar HTTP 202 Accepted.
func (c *Controller) CanRestart() error {
	if !c.opt.RunningAsService {
		return ErrUnsupportedMode
	}
	if _, err := service.Executable(); err != nil {
		return err
	}
	return nil
}

// CanStop verifica as precondicoes de parada limpa antes de enviar HTTP 202 Accepted.
func (c *Controller) CanStop() error {
	if c.opt.RunningAsService || c.opt.CancelConsole != nil {
		return nil
	}
	return ErrUnsupportedMode
}

// ScheduleRestart agenda o restart-self destacado apos um breve atraso para permitir o flush
// da resposta HTTP 202 Accepted.
func (c *Controller) ScheduleRestart() error {
	if err := c.CanRestart(); err != nil {
		return err
	}
	exe, err := service.Executable()
	if err != nil {
		return err
	}
	pid := c.pid
	delay := c.opt.ActionDelay
	spawn := c.opt.SpawnRestart
	dataDir := c.opt.DataDir
	cfgFile := c.opt.ConfigFile
	log := c.log
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		if err := spawn(exe, pid, dataDir, cfgFile); err != nil {
			log.Error("falha ao lancar helper restart-self", "pid", pid, "err", err)
		}
	}()
	return nil
}

// ScheduleStop agenda a parada limpa do daemon apos um breve atraso para permitir o flush
// da resposta HTTP 202 Accepted. Instancias DayZ continuam rodando.
func (c *Controller) ScheduleStop() error {
	if err := c.CanStop(); err != nil {
		return err
	}
	delay := c.opt.ActionDelay
	log := c.log
	if c.opt.RunningAsService {
		stopFn := c.opt.StopService
		go func() {
			if delay > 0 {
				time.Sleep(delay)
			}
			if err := stopFn(); err != nil {
				log.Error("falha ao solicitar parada do servico no SCM", "err", err)
			}
		}()
		return nil
	}
	cancel := c.opt.CancelConsole
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		cancel()
	}()
	return nil
}
