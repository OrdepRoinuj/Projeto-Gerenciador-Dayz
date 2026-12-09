// Package supervisor controla o ciclo de vida das instancias: boot com readiness, monitoramento
// (saida inesperada, liveness, crash loop), parada graciosa e reconciliacao no boot do daemon
// (spec §3.1, §3.2.1, §5.5, §5.6).
//
// Regras centrais:
//   - o daemon nunca e pai vinculado da instancia: fechar o Supervisor nao para nenhum servidor;
//   - nenhum sinal e enviado a um PID sem revalidar a tupla (pid, inicio, executavel);
//   - nenhuma instancia saudavel e morta antes de esgotar o desligamento gracioso via RCon;
//   - a saida do processo e classificada pelo contexto, nunca pelo codigo (o DayZ sai com -1 sempre).
package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// Estados de instancia (CHECK de instances.status).
const (
	StatusStopped   = "stopped"
	StatusStarting  = "starting"
	StatusRunning   = "running"
	StatusStopping  = "stopping"
	StatusUpdating  = "updating"
	StatusCrashed   = "crashed"
	StatusCrashLoop = "crash_loop"
	StatusFrozen    = "frozen"
)

// Motivos de parada persistidos em instances.stop_reason (M2).
const (
	StopReasonNone            = ""
	StopReasonManual          = "manual"
	StopReasonHostPreShutdown = "host_preshutdown"
)

// ErrNotFound indica slug inexistente.
var ErrNotFound = errors.New("supervisor: instancia nao encontrada")

// ErrDraining indica que o daemon entrou em modo de drenagem (PRESHUTDOWN) e recusa trabalho novo.
var ErrDraining = cli.Codef(cli.ExitConflict, "supervisor: daemon em modo de drenagem (PRESHUTDOWN)")

// instLock e uma trava por instancia baseada em canal (capacidade 1) para suportar cancelamento por contexto e TryLock.
type instLock chan struct{}

// Options configura o Supervisor. Os campos de tempo zerados recebem os padroes da spec.
type Options struct {
	Config *config.Config
	Store  *store.Store
	Box    *secrets.Box
	Logger *slog.Logger

	RestartBackoff      time.Duration // espera antes de um reinicio automatico; padrao 5 s
	StableAfter         time.Duration // tempo em running que zera crash_count; padrao 10 min (spec §5.5)
	WarnUnit            time.Duration // unidade dos avisos de restart; padrao 1 min (testes usam menos)
	ShutdownLockTimeout time.Duration // espera maxima pela trava no PRESHUTDOWN; padrao 5 s (C1)
	AfterBoot           AfterBootFunc // opcional; chamado depois de cada boot que chega a running
	MetricsInterval     time.Duration // amostragem de CPU/RAM; padrao 5 s
	// OnEvent recebe acontecimentos que nao viram mudanca de status (ex.: restart por memoria),
	// para auditoria e alertas. Opcional.
	OnEvent func(id, action string, meta map[string]any)
	// BeforeBoot roda com a trava da instancia, logo antes de gerar as configs de cada boot.
	BeforeBoot func(ctx context.Context, inst dbq.Instance)
	Now        func() time.Time
}

// Supervisor coordena todas as instancias de um host.
type Supervisor struct {
	cfg *config.Config
	st  *store.Store
	box *secrets.Box
	log *slog.Logger
	opt Options

	ctx             context.Context
	cancel          context.CancelFunc
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	draining        atomic.Bool
	wg              sync.WaitGroup

	mu             sync.Mutex
	locks          map[string]instLock
	watchers       map[string]*watcher
	live           map[string]LiveInfo // ultimo A2S bem-sucedido de cada instancia vigiada
	brokers        map[string]*rcon.Broker
	livenessPaused atomic.Bool
	saveIdentityFn func(ctx context.Context, inst *dbq.Instance) error // gancho de teste (C10)
}

// ConsoleBroker devolve o broker RCon 0x02 (ring buffer 500 eventos / 256 KB) da instancia.
func (s *Supervisor) ConsoleBroker(id string) *rcon.Broker {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.brokers == nil {
		s.brokers = map[string]*rcon.Broker{}
	}
	b := s.brokers[id]
	if b == nil {
		b = rcon.NewBroker()
		s.brokers[id] = b
	}
	return b
}

// SetLivenessPaused pausa ou retoma as sondas de congelamento (A2S/RCon) e o restart automatico
// por memoria (mem_restart_mb), mantendo a deteccao de saida inesperada do processo (spec §12.9).
func (s *Supervisor) SetLivenessPaused(p bool) { s.livenessPaused.Store(p) }

// LivenessPaused informa se o monitoramento de liveness e mem_restart_mb esta pausado.
func (s *Supervisor) LivenessPaused() bool { return s.livenessPaused.Load() }

// LiveInfo e o ultimo A2S_INFO respondido pela instancia.
type LiveInfo struct {
	Players    int
	MaxPlayers int
	At         time.Time // ultimo A2S; zero = ainda sem leitura

	CPUPercent float64 // uso de CPU do processo, em % do host (todos os nucleos = 100)
	PrivateMB  int64   // PrivateUsage (spec §5.5.2)
	MetricsAt  time.Time
}

// Live devolve o ultimo A2S da instancia, se ela esta vigiada e a leitura e recente.
func (s *Supervisor) Live(id string) (LiveInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers[id] == nil {
		return LiveInfo{}, false
	}
	li, ok := s.live[id]
	if !ok {
		return LiveInfo{}, false
	}
	now := s.opt.Now()
	if now.Sub(li.At) > 3*s.cfg.LivenessInterval+10*time.Second {
		li.Players, li.MaxPlayers, li.At = 0, 0, time.Time{} // A2S velho: so as metricas valem
	}
	if now.Sub(li.MetricsAt) > 3*s.opt.MetricsInterval {
		li.CPUPercent, li.PrivateMB, li.MetricsAt = 0, 0, time.Time{}
	}
	if li.At.IsZero() && li.MetricsAt.IsZero() {
		return LiveInfo{}, false
	}
	return li, true
}

func (s *Supervisor) setLive(id string, info *a2s.ServerInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	li := s.live[id]
	if info == nil {
		li.Players, li.MaxPlayers, li.At = 0, 0, time.Time{}
	} else {
		li.Players, li.MaxPlayers, li.At = info.Players, info.MaxPlayers, s.opt.Now()
	}
	s.live[id] = li
}

func (s *Supervisor) setMetrics(id string, cpu float64, privateMB int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	li := s.live[id]
	li.CPUPercent, li.PrivateMB, li.MetricsAt = cpu, privateMB, s.opt.Now()
	s.live[id] = li
}

type watcher struct {
	memRestart atomic.Bool // restart por memoria ja disparado
	cancel     context.CancelFunc
	stopping   atomic.Bool // marcado por Stop antes do #shutdown: a saida que vier e esperada

	rconMu     sync.Mutex
	rconClient *rcon.Client
}

func (w *watcher) setRCon(c *rcon.Client) {
	w.rconMu.Lock()
	w.rconClient = c
	w.rconMu.Unlock()
}

func (w *watcher) clearRCon(c *rcon.Client) {
	w.rconMu.Lock()
	if w.rconClient == c {
		w.rconClient = nil
	}
	w.rconMu.Unlock()
}

func (w *watcher) getRCon() *rcon.Client {
	w.rconMu.Lock()
	defer w.rconMu.Unlock()
	return w.rconClient
}

func (s *Supervisor) activeRCon(id string) *rcon.Client {
	w := s.currentWatcher(id)
	if w == nil {
		return nil
	}
	c := w.getRCon()
	if c != nil && c.Connected() {
		return c
	}
	return nil
}

// New cria o Supervisor. Chame Reconcile (ou Run) antes de aceitar comandos.
func New(o Options) *Supervisor {
	if o.RestartBackoff <= 0 {
		o.RestartBackoff = 5 * time.Second
	}
	if o.StableAfter <= 0 {
		o.StableAfter = 10 * time.Minute
	}
	if o.WarnUnit <= 0 {
		o.WarnUnit = time.Minute
	}
	if o.ShutdownLockTimeout <= 0 {
		o.ShutdownLockTimeout = 5 * time.Second
	}
	if o.MetricsInterval <= 0 {
		o.MetricsInterval = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	lifecycleCtx, lifecycleCancel := context.WithCancel(ctx)
	return &Supervisor{
		cfg: o.Config, st: o.Store, box: o.Box, log: o.Logger.With("component", "supervisor"), opt: o,
		ctx: ctx, cancel: cancel, lifecycleCtx: lifecycleCtx, lifecycleCancel: lifecycleCancel,
		locks: map[string]instLock{}, watchers: map[string]*watcher{}, live: map[string]LiveInfo{},
	}
}

// Run reconcilia e mantem o monitoramento ate ctx acabar. As instancias continuam rodando depois.
func (s *Supervisor) Run(ctx context.Context) error {
	if err := s.Reconcile(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	s.Close()
	return nil
}

// Close encerra o monitoramento e as tarefas em segundo plano. Nao para nenhuma instancia.
func (s *Supervisor) Close() {
	s.lifecycleCancel()
	s.cancel()
	s.wg.Wait()
}

// Drain entra em modo de drenagem (PRESHUTDOWN): recusa novos boots/restarts e cancela
// lifecycleCtx para que warn(), awaitReady() e esperas de trava liberem em menos de 1 s (C1).
func (s *Supervisor) Drain() {
	s.draining.Store(true)
	s.lifecycleCancel()
}

// Draining informa se o supervisor esta em modo de drenagem (PRESHUTDOWN).
func (s *Supervisor) Draining() bool { return s.draining.Load() }

// withLifecycle combina ctx do chamador com s.lifecycleCtx sem vazar goroutines.
func (s *Supervisor) withLifecycle(ctx context.Context) (context.Context, context.CancelFunc) {
	lctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.lifecycleCtx, cancel)
	return lctx, func() {
		stop()
		cancel()
	}
}

func (s *Supervisor) getLock(id string) instLock {
	s.mu.Lock()
	l := s.locks[id]
	if l == nil {
		l = make(instLock, 1)
		s.locks[id] = l
	}
	s.mu.Unlock()
	return l
}

// lockCtx adquire a trava da instancia respeitando cancelamento/timeout de ctx (spec §3.3, C1).
func (s *Supervisor) lockCtx(ctx context.Context, id string) (func(), error) {
	l := s.getLock(id)
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tryLock tenta adquirir a trava da instancia sem bloquear (C1/C2).
func (s *Supervisor) tryLock(id string) (func(), bool) {
	l := s.getLock(id)
	select {
	case l <- struct{}{}:
		return func() { <-l }, true
	default:
		return nil, false
	}
}

// TryLock tenta adquirir a trava da instancia sem bloquear (usado pela API para 409 operation_in_progress).
func (s *Supervisor) TryLock(id string) (func(), bool) {
	return s.tryLock(id)
}

func (s *Supervisor) currentWatcher(id string) *watcher {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watchers[id]
}

func (s *Supervisor) dropWatcher(id string, w *watcher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers[id] == w {
		delete(s.watchers, id)
	}
	w.cancel()
}

func (s *Supervisor) load(ctx context.Context, id string) (dbq.Instance, error) {
	inst, err := s.st.R.GetInstance(ctx, id)
	if err != nil {
		return inst, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return inst, nil
}

func (s *Supervisor) save(ctx context.Context, inst *dbq.Instance) error {
	err := s.st.W.SaveRuntime(ctx, dbq.SaveRuntimeParams{
		Status: inst.Status, DesiredState: inst.DesiredState, StopReason: inst.StopReason, CrashCount: inst.CrashCount,
		RestartPaused: inst.RestartPaused, LastBootFailureJson: inst.LastBootFailureJson,
		Pid: inst.Pid, PidStartedAt: inst.PidStartedAt, PidExecutablePath: inst.PidExecutablePath,
		LastReadyMs: inst.LastReadyMs, UpdatedAt: s.opt.Now().UnixMilli(), ID: inst.ID,
	})
	if err != nil {
		return fmt.Errorf("supervisor: gravando estado de %s: %w", inst.ID, err)
	}
	return nil
}

// saveBG grava com o contexto do daemon: usado depois que a operacao ja aconteceu no SO.
func (s *Supervisor) saveBG(inst *dbq.Instance) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 10*time.Second)
	defer cancel()
	if err := s.save(ctx, inst); err != nil {
		s.log.Error("falha ao gravar estado", "instance", inst.ID, "err", err)
	}
}

func identityOf(inst dbq.Instance) (proc.Identity, bool) {
	if inst.Pid == nil || inst.PidStartedAt == nil || inst.PidExecutablePath == nil {
		return proc.Identity{}, false
	}
	return proc.Identity{PID: int(*inst.Pid), StartedAt: *inst.PidStartedAt, Exe: *inst.PidExecutablePath}, true
}

func setIdentity(inst *dbq.Instance, id proc.Identity) {
	pid, at, exe := int64(id.PID), id.StartedAt, id.Exe
	inst.Pid, inst.PidStartedAt, inst.PidExecutablePath = &pid, &at, &exe
}

func clearIdentity(inst *dbq.Instance) {
	inst.Pid, inst.PidStartedAt, inst.PidExecutablePath = nil, nil, nil
}

func slotOf(inst dbq.Instance) config.SlotPorts {
	return config.SlotPorts{Game: int(inst.GamePort), Query: int(inst.QueryPort), RCon: int(inst.RconPort)}
}

func (s *Supervisor) readyTimeout(inst dbq.Instance) time.Duration {
	if inst.ReadyTimeoutSec != nil && *inst.ReadyTimeoutSec > 0 {
		return time.Duration(*inst.ReadyTimeoutSec) * time.Second
	}
	return s.cfg.ReadyTimeout
}

func (s *Supervisor) setDiagnosis(inst *dbq.Instance, d *bootdiag.Diagnosis) {
	if d == nil {
		inst.LastBootFailureJson = nil
		return
	}
	if d.At == 0 {
		d.At = s.opt.Now().UnixMilli()
	}
	if d.LogLines == nil {
		d.LogLines = []string{}
	}
	b, err := json.Marshal(d)
	if err != nil {
		return
	}
	str := string(b)
	inst.LastBootFailureJson = &str
}

// recordCrash aplica a contagem de crash e o crash loop (spec §5.5).
func (s *Supervisor) recordCrash(inst *dbq.Instance, d *bootdiag.Diagnosis) {
	inst.CrashCount++
	inst.Status = StatusCrashed
	clearIdentity(inst)
	s.setDiagnosis(inst, d)
	if inst.CrashCount >= int64(s.cfg.CrashLoopMax) {
		inst.Status = StatusCrashLoop
		inst.RestartPaused = 1
		s.log.Error("ALERTA crash_loop: reinicio automatico pausado ate start manual",
			"alert", "crash_loop", "instance", inst.ID, "crash_count", inst.CrashCount)
	}
	s.saveBG(inst)
}

func (s *Supervisor) shouldRestart(inst dbq.Instance) bool {
	return inst.DesiredState == StatusRunning && inst.RestartPaused == 0 && inst.Status != StatusCrashLoop
}

// shouldAutoStartOnBoot decide se o daemon deve iniciar automaticamente a instancia no arranque do
// host/servico. Com auto_restart desligado (padrao), a instancia so sobe manualmente.
func (s *Supervisor) shouldAutoStartOnBoot(inst dbq.Instance) bool {
	return inst.AutoRestart == 1 && s.shouldRestart(inst)
}

// scheduleRestart reinicia a instancia em segundo plano depois do backoff (crash/frozen em runtime).
func (s *Supervisor) scheduleRestart(id, reason string) {
	s.scheduleRestartWith(id, reason, false)
}

// scheduleBootRestart agenda o inicio automatico durante a reconciliacao no boot do daemon/host,
// revalidando auto_restart apos o backoff.
func (s *Supervisor) scheduleBootRestart(id, reason string) {
	s.scheduleRestartWith(id, reason, true)
}

func (s *Supervisor) scheduleRestartWith(id, reason string, fromBoot bool) {
	if s.draining.Load() {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTimer(s.opt.RestartBackoff)
		defer t.Stop()
		select {
		case <-s.lifecycleCtx.Done():
			return
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if s.draining.Load() {
			return
		}
		unlock, err := s.lockCtx(s.lifecycleCtx, id)
		if err != nil {
			return
		}
		defer unlock()
		if s.draining.Load() {
			return
		}
		inst, err := s.load(s.lifecycleCtx, id)
		if err != nil {
			return
		}
		allowed := s.shouldRestart(inst)
		if fromBoot {
			allowed = s.shouldAutoStartOnBoot(inst)
		}
		if !allowed || (inst.Status != StatusCrashed && inst.Status != StatusStopped) {
			return
		}
		s.log.Info("reinicio automatico", "instance", id, "reason", reason)
		if err := s.boot(s.lifecycleCtx, &inst); err != nil && s.lifecycleCtx.Err() == nil && s.ctx.Err() == nil {
			s.log.Error("reinicio automatico falhou", "instance", id, "err", err)
		}
	}()
}

func conflict(format string, a ...any) error { return cli.Codef(cli.ExitConflict, format, a...) }

func precondition(format string, a ...any) error {
	return cli.Codef(cli.ExitPrecondition, format, a...)
}

// WithStopped roda fn com a trava da instancia, exigindo que ela esteja parada (exit 9 caso contrario).
// Usado por backup consistente, restore, wipe e troca de missao, para que nenhum start aconteca no meio.
func (s *Supervisor) WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error {
	lctx, cancel := s.withLifecycle(ctx)
	defer cancel()
	unlock, err := s.lockCtx(lctx, id)
	if err != nil {
		if s.draining.Load() {
			return ErrDraining
		}
		return err
	}
	defer unlock()
	inst, err := s.load(lctx, id)
	if err != nil {
		return err
	}
	switch inst.Status {
	case StatusStopped, StatusCrashed, StatusCrashLoop:
		return fn(inst)
	default:
		return precondition("instancia %s precisa estar parada (status %s)", id, inst.Status)
	}
}

// AfterBoot e chamado a cada boot bem-sucedido (ex.: contar boots apos um wipe). Opcional.
type AfterBootFunc func(ctx context.Context, instanceID string)
