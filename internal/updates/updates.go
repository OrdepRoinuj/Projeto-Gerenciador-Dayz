// Package updates detecta atualizacoes (mods e servidor), decide quando aplica-las conforme o
// update_mode de cada instancia e executa os restarts agendados (spec §5.1, §5.2, §5.3, §5.5.2).
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

// AuditRecorder registra eventos na cadeia de auditoria (satisfeito por *audit.Logger).
type AuditRecorder interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Restarter e o que o servico usa do supervisor.
type Restarter interface {
	Restart(ctx context.Context, id string, opt supervisor.RestartOptions) error
}

// Downloader enfileira download_mod (mods.Manager).
type Downloader interface {
	EnqueueDownload(ctx context.Context, workshopID, requestedBy string) (string, error)
}

// Deployer reexecuta o app_update de uma instancia parada (provision.Provisioner).
type Deployer interface {
	Redeploy(ctx context.Context, id, requestedBy string) (string, error)
}

// Backuper faz o backup pre_update com a trava ja tomada pelo restart (backup.Service).
type Backuper interface {
	CreateLocked(ctx context.Context, id, kind, label, by string) (backup.Backup, error)
}

// ErrUpdateTimeout indica que o app_update em apply_update excedeu ORD_SERVER_UPDATE_TIMEOUT (C10).
var ErrUpdateTimeout = errors.New("updates: update_timeout: app_update excedeu o prazo")

// Service roda o ciclo de atualizacao.
type Service struct {
	Cfg      *config.Config
	Store    *store.Store
	Policies *store.OperationalPolicies // opcional: leitura dinamica de client_update_max_delay_sec
	Sup      Restarter
	Mods     Downloader
	Prov     Deployer
	Backups  Backuper // opcional
	Queue    *jobs.Queue
	Runner   *steamcmd.Runner
	Workshop *workshop.Client
	Audit    AuditRecorder // opcional
	OnEvent  func(id, action string, meta map[string]any)
	Log      *slog.Logger
	Now      func() time.Time
	// Players devolve quantos jogadores estao online (padrao: A2S). Substituivel nos testes.
	Players func(ctx context.Context, inst dbq.Instance) (int, error)
	// TickEvery e o intervalo do planejador (padrao 30 s).
	TickEvery time.Duration
	// InitialModDelay e InitialServerDelay controlam a primeira checagem apos o boot (padrao 1 m e 2 m).
	InitialModDelay    time.Duration
	InitialServerDelay time.Duration
	// ServerUpdateTimeout sobrescreve ORD_SERVER_UPDATE_TIMEOUT nos testes (padrao: Cfg ou 30m).
	ServerUpdateTimeout time.Duration

	mu                sync.Mutex
	builds            map[int64]string     // app id -> buildid mais recente (public)
	firstSeen         map[string]time.Time // instancia -> quando a atualizacao pendente foi notada
	nextRestart       map[string]time.Time // instancia -> proxima janela do restart_cron
	deferSince        map[string]time.Time // restart_when_empty: desde quando o restart agendado espera
	busy              map[string]bool
	runCtx            context.Context // contexto do Run: trabalho pedido pela API continua apos a requisicao
	drainCtx          context.Context
	drainCancel       context.CancelFunc
	stopping          bool
	wg                sync.WaitGroup
	paused            atomic.Bool
	draining          atomic.Bool
	reconfig          chan struct{}
	scheduleLoaded    bool
	modInterval       time.Duration
	serverInterval    time.Duration
	scheduleUpdatedBy string
	scheduleUpdatedAt int64
	checkingMods      bool
	checkingServer    bool
	lastModCheckAt    time.Time
	nextModCheckAt    time.Time
	lastServerCheckAt time.Time
	nextServerCheckAt time.Time
	lastModResult     *CheckSummary
	lastServerResult  *CheckSummary
}

// SetPaused pausa ou retoma checagens e agendamentos automaticos de updates sem abortar execucoes em curso.
func (s *Service) SetPaused(p bool) { s.paused.Store(p) }

// Paused informa se o subsistema de updates esta pausado.
func (s *Service) Paused() bool { return s.paused.Load() }

// Drain entra em modo de drenagem (PRESHUTDOWN): impede novos rollouts/checagens e cancela
// updateServer() e waitJobs() em andamento para liberar travas em < 1 s (C1).
func (s *Service) Drain() {
	s.draining.Store(true)
	s.paused.Store(true)
	s.init()
	s.mu.Lock()
	cancel := s.drainCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Draining informa se o servico de updates esta em modo de drenagem.
func (s *Service) Draining() bool { return s.draining.Load() }

func (s *Service) withDrain(ctx context.Context) (context.Context, context.CancelFunc) {
	s.init()
	s.mu.Lock()
	dctx := s.drainCtx
	s.mu.Unlock()
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(dctx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func (s *Service) serverUpdateTimeout() time.Duration {
	if s.ServerUpdateTimeout > 0 {
		return s.ServerUpdateTimeout
	}
	if s.Cfg != nil && s.Cfg.ServerUpdateTimeout > 0 {
		return s.Cfg.ServerUpdateTimeout
	}
	return 30 * time.Minute
}

func (s *Service) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.builds == nil {
		s.builds, s.firstSeen, s.nextRestart = map[int64]string{}, map[string]time.Time{}, map[string]time.Time{}
		s.deferSince, s.busy = map[string]time.Time{}, map[string]bool{}
	}
	if s.drainCtx == nil {
		s.drainCtx, s.drainCancel = context.WithCancel(context.Background())
		if s.draining.Load() {
			s.drainCancel()
		}
	}
	if s.reconfig == nil {
		s.reconfig = make(chan struct{}, 1)
	}
	if s.modInterval <= 0 {
		s.modInterval = s.defaultModInterval()
	}
	if s.serverInterval <= 0 {
		s.serverInterval = s.defaultServerInterval()
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log.With("component", "updates")
}

// Run executa checagens e o planejador ate ctx acabar.
func (s *Service) Run(ctx context.Context) {
	s.init()
	if err := s.LoadSchedule(ctx); err != nil && ctx.Err() == nil {
		s.log().Warn("carregamento do agendamento de updates falhou; usando padroes", "err", err)
	}

	s.mu.Lock()
	s.runCtx = ctx
	s.stopping = false
	modIv := s.modInterval
	srvIv := s.serverInterval
	firstMod := s.InitialModDelay
	if firstMod <= 0 {
		firstMod = time.Minute // primeira checagem logo depois do boot do daemon
	}
	if firstMod > modIv {
		firstMod = modIv
	}
	firstSrv := s.InitialServerDelay
	if firstSrv <= 0 {
		firstSrv = 2 * time.Minute
	}
	if firstSrv > srvIv {
		firstSrv = srvIv
	}
	now := s.now()
	s.nextModCheckAt = now.Add(firstMod)
	s.nextServerCheckAt = now.Add(firstSrv)
	reconfigCh := s.reconfig
	s.mu.Unlock()

	every := s.TickEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	modT := time.NewTimer(firstMod)
	defer modT.Stop()
	srvT := time.NewTimer(firstSrv)
	defer srvT.Stop()
	defer func() {
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		s.wg.Wait()
		s.mu.Lock()
		s.stopping = false
		s.runCtx = nil
		s.nextModCheckAt = time.Time{}
		s.nextServerCheckAt = time.Time{}
		s.mu.Unlock()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !s.paused.Load() {
				s.Tick(ctx)
			}
		case <-modT.C:
			if !s.paused.Load() {
				if s.tryAcquireCheck(true, false) {
					func() {
						defer s.releaseCheck(true, false)
						if err := s.checkModsAs(ctx, "system"); err != nil && ctx.Err() == nil {
							s.log().Warn("checagem de mods falhou", "err", err)
						}
					}()
				}
			}
			s.mu.Lock()
			d := s.modInterval
			s.nextModCheckAt = s.now().Add(d)
			s.mu.Unlock()
			modT.Reset(d)
		case <-srvT.C:
			if !s.paused.Load() {
				if s.tryAcquireCheck(false, true) {
					func() {
						defer s.releaseCheck(false, true)
						if err := s.checkServerAs(ctx, "system", "check_server"); err != nil && ctx.Err() == nil {
							s.log().Warn("checagem do servidor falhou", "err", err)
						}
					}()
				}
			}
			s.mu.Lock()
			d := s.serverInterval
			s.nextServerCheckAt = s.now().Add(d)
			s.mu.Unlock()
			srvT.Reset(d)
		case <-reconfigCh:
			s.mu.Lock()
			now := s.now()
			dMod := s.modInterval
			if !s.nextModCheckAt.IsZero() {
				dMod = max(s.nextModCheckAt.Sub(now), 0)
			} else {
				s.nextModCheckAt = now.Add(dMod)
			}
			dSrv := s.serverInterval
			if !s.nextServerCheckAt.IsZero() {
				dSrv = max(s.nextServerCheckAt.Sub(now), 0)
			} else {
				s.nextServerCheckAt = now.Add(dSrv)
			}
			s.mu.Unlock()
			modT.Reset(dMod)
			srvT.Reset(dSrv)
		}
	}
}

// Wait espera as aplicacoes em andamento (testes).
func (s *Service) Wait() { s.wg.Wait() }

// CheckMods consulta a Web API em lote e enfileira download das versoes novas (spec §5.1).
func (s *Service) CheckMods(ctx context.Context) error {
	return s.checkModsAs(ctx, "system")
}

func (s *Service) checkModsAs(ctx context.Context, requestedBy string) error {
	s.init()
	if requestedBy == "" {
		requestedBy = "system"
	}
	ids, err := s.Store.R.ListLinkedSteamMods(ctx)
	if err != nil {
		s.recordModCheck(requestedBy, 0, 0, err)
		return err
	}
	if len(ids) == 0 {
		s.recordModCheck(requestedBy, 0, 0, nil)
		return nil
	}
	items, status, err := s.remote(ctx, ids)
	if err != nil {
		s.recordModCheck(requestedBy, len(ids), 0, err)
		return err
	}
	enqueued := 0
	for _, id := range ids {
		if status[id] != "ok" {
			s.log().Warn("ALERTA mod_remote_"+status[id]+": a versao local continua utilizavel", "alert", "mod_remote_"+status[id], "workshop_id", id)
			continue
		}
		if _, newer := s.newerRemote(ctx, id, items[id]); !newer {
			continue
		}
		jid, err := s.Mods.EnqueueDownload(ctx, id, requestedBy)
		if err != nil {
			s.recordModCheck(requestedBy, len(ids), enqueued, err)
			return err
		}
		enqueued++
		s.log().Info("versao nova no Workshop; download enfileirado", "workshop_id", id, "time_updated", items[id].TimeUpdated, "job", jid, "requested_by", requestedBy)
	}
	s.recordModCheck(requestedBy, len(ids), enqueued, nil)
	return nil
}

// CheckServer le o buildid publico de cada AppID em uso (spec §5.1: +app_info_update 1 obrigatorio).
func (s *Service) CheckServer(ctx context.Context) error {
	return s.checkServerAs(ctx, "system", "check_server")
}

func (s *Service) checkServerAs(ctx context.Context, requestedBy, op string) error {
	s.init()
	if requestedBy == "" {
		requestedBy = "system"
	}
	if op == "" {
		op = "check_server"
	}
	apps, err := s.Store.R.ListServerApps(ctx)
	if err != nil {
		s.recordServerCheck(requestedBy, 0, err)
		return err
	}
	runCtx := steamcmd.WithRunMeta(ctx, steamcmd.RunMeta{Operation: op})
	for _, app := range apps {
		id := strconv.FormatInt(app, 10)
		steamUser := ""
		if s.Cfg != nil {
			steamUser = s.Cfg.SteamUser
		}
		res, err := s.Runner.Run(runCtx, steamcmd.AppInfoArgs(id, steamUser), nil)
		if err != nil {
			s.recordServerCheck(requestedBy, len(apps), err)
			return err
		}
		b, err := steamcmd.BuildIDFromAppInfo(res.Output, id, "public")
		if err != nil {
			s.recordServerCheck(requestedBy, len(apps), err)
			return err
		}
		s.mu.Lock()
		s.builds[app] = b
		s.mu.Unlock()
	}
	s.recordServerCheck(requestedBy, len(apps), nil)
	return nil
}

// SetBuild registra um buildid conhecido (testes e checagens externas).
func (s *Service) SetBuild(appID int64, build string) {
	s.init()
	s.mu.Lock()
	s.builds[appID] = build
	s.mu.Unlock()
}

// Pending descreve o que uma instancia tem para aplicar.
type Pending struct {
	Mods       []string // mods com versao nova pronta (auto_update, sem pin)
	ClientMods bool     // algum deles e mod de cliente (os jogadores ja tem a versao nova)
	Server     bool     // build novo do servidor com auto_update_server
}

// Any informa se ha algo pendente.
func (p Pending) Any() bool { return len(p.Mods) > 0 || p.Server }

// PendingFor calcula as atualizacoes pendentes de uma instancia.
func (s *Service) PendingFor(ctx context.Context, inst dbq.Instance) (Pending, error) {
	s.init()
	var p Pending
	mods, err := s.Store.R.ListEnabledMods(ctx, inst.ID)
	if err != nil {
		return p, err
	}
	for _, m := range mods {
		if m.AutoUpdate != 1 || m.PinnedVersion != nil {
			continue
		}
		latest, err := s.Store.R.LatestReadyVersion(ctx, m.WorkshopID)
		if err != nil || (m.ActiveVersion != nil && *m.ActiveVersion == latest) {
			continue
		}
		p.Mods = append(p.Mods, m.WorkshopID)
		if m.ModType == "mod" {
			p.ClientMods = true
		}
	}
	s.mu.Lock()
	b := s.builds[inst.ServerAppID]
	s.mu.Unlock()
	if inst.AutoUpdateServer == 1 && b != "" && inst.ServerBuildID != nil && *inst.ServerBuildID != b {
		p.Server = true
	}
	return p, nil
}

// Due decide quando aplicar (spec §5.2). ok=false: nao aplicar automaticamente (manual).
//   - immediate: agora;
//   - scheduled: na proxima janela do restart_cron; mods de cliente e o servidor no maximo
//     maxDelay depois de notados, o que vier primeiro (os jogadores ja tem a versao nova);
//     sem restart_cron, aplica em maxDelay.
func Due(mode, restartCron string, p Pending, firstSeen time.Time, maxDelay time.Duration) (time.Time, bool) {
	if !p.Any() {
		return time.Time{}, false
	}
	switch mode {
	case "immediate":
		return firstSeen, true
	case "manual":
		return time.Time{}, false
	}
	deadline := firstSeen.Add(maxDelay)
	sched, err := cron.ParseStandard(restartCron)
	if restartCron == "" || err != nil {
		return deadline, true
	}
	window := sched.Next(firstSeen)
	if (p.ClientMods || p.Server) && deadline.Before(window) {
		return deadline, true
	}
	return window, true
}

func (s *Service) clientUpdateMaxDelay() time.Duration {
	if s.Policies != nil {
		return s.Policies.ClientUpdateMaxDelay()
	}
	if s.Cfg != nil && s.Cfg.ClientUpdateMaxDelay >= 0 {
		return s.Cfg.ClientUpdateMaxDelay
	}
	return time.Duration(store.DefaultClientUpdateMaxDelaySec) * time.Second
}

// Tick e uma rodada do planejador: rollouts devidos e restarts agendados.
func (s *Service) Tick(ctx context.Context) {
	if s.draining.Load() {
		return
	}
	s.init()
	insts, err := s.Store.R.ListInstancesByStatus(ctx, supervisor.StatusRunning)
	if err != nil {
		s.log().Error("listando instancias", "err", err)
		return
	}
	now := s.now()
	for _, inst := range insts {
		s.mu.Lock()
		busy := s.busy[inst.ID]
		s.mu.Unlock()
		if busy {
			continue
		}
		p, err := s.PendingFor(ctx, inst)
		if err != nil {
			s.log().Error("calculando pendencias", "instance", inst.ID, "err", err)
			continue
		}
		cronExpr := ""
		if inst.RestartCron != nil {
			cronExpr = *inst.RestartCron
		}
		s.mu.Lock()
		if !p.Any() {
			delete(s.firstSeen, inst.ID)
		} else if _, ok := s.firstSeen[inst.ID]; !ok {
			s.firstSeen[inst.ID] = now
		}
		first := s.firstSeen[inst.ID]
		next, hasNext := s.nextRestart[inst.ID]
		s.mu.Unlock()

		if due, ok := Due(inst.UpdateMode, cronExpr, p, first, s.clientUpdateMaxDelay()); ok && !now.Before(due) {
			// Rollouts de mod de cliente e servidor nunca sao adiados por jogadores (spec §5.5.2).
			s.apply(ctx, inst, p, "update")
			continue
		}

		// Restart agendado (restart_cron), com adiamento opcional enquanto houver jogadores.
		sched, err := cron.ParseStandard(cronExpr)
		if cronExpr == "" || err != nil {
			continue
		}
		if !hasNext {
			s.mu.Lock()
			s.nextRestart[inst.ID] = sched.Next(now)
			s.mu.Unlock()
			continue
		}
		if now.Before(next) {
			continue
		}
		if inst.RestartWhenEmpty == 1 && s.shouldDefer(ctx, inst, now) {
			continue
		}
		s.mu.Lock()
		s.nextRestart[inst.ID] = sched.Next(now)
		delete(s.deferSince, inst.ID)
		s.mu.Unlock()
		s.apply(ctx, inst, p, "scheduled")
	}
}

// shouldDefer aplica restart_when_empty: adia enquanto houver jogadores, ate restart_max_defer_min.
func (s *Service) shouldDefer(ctx context.Context, inst dbq.Instance, now time.Time) bool {
	players, err := s.players(ctx, inst)
	if err != nil || players == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	since, ok := s.deferSince[inst.ID]
	if !ok {
		s.deferSince[inst.ID] = now
		since = now
	}
	limit := time.Duration(inst.RestartMaxDeferMin) * time.Minute
	if now.Sub(since) >= limit {
		s.log().Info("limite de adiamento esgotado; restart com jogadores online", "instance", inst.ID, "players", players)
		return false
	}
	s.log().Info("restart agendado adiado: ha jogadores online", "instance", inst.ID, "players", players)
	return true
}

func (s *Service) players(ctx context.Context, inst dbq.Instance) (int, error) {
	if s.Players != nil {
		return s.Players(ctx, inst)
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	info, err := a2s.Info(qctx, fmt.Sprintf("127.0.0.1:%d", inst.QueryPort))
	if err != nil {
		return 0, err
	}
	return info.Players, nil
}

// apply roda o restart (com avisos) em segundo plano; o servidor e atualizado com a instancia parada.
func (s *Service) apply(ctx context.Context, inst dbq.Instance, p Pending, reason string) {
	var warn []int
	_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	s.applyWith(ctx, inst, p, reason, warn, "system")
}

// applyWith e o apply com avisos e solicitante explicitos (mod sync).
func (s *Service) applyWith(ctx context.Context, inst dbq.Instance, p Pending, reason string, warn []int, by string) {
	if s.draining.Load() {
		return
	}
	// C10: nunca parar a instancia para atualizar o servidor quando a fila SteamCMD esta pausada.
	if p.Server && s.Queue != nil && s.Queue.Paused() {
		s.log().Warn("apply_update recusado: fila SteamCMD pausada; instancia mantida rodando",
			"instance", inst.ID, "reason", reason)
		return
	}
	s.mu.Lock()
	if s.busy[inst.ID] {
		s.mu.Unlock()
		return
	}
	s.busy[inst.ID] = true
	s.mu.Unlock()

	jobType, msg := "restart", "reinicio agendado"
	if p.Any() {
		jobType, msg = "apply_update", "atualizacao"
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.busy, inst.ID)
			delete(s.firstSeen, inst.ID)
			s.mu.Unlock()
		}()
		s.log().Info("aplicando", "instance", inst.ID, "reason", reason, "mods", p.Mods, "server", p.Server)
		run := func(ctx context.Context) error {
			var timedOutErr error
			err := s.Sup.Restart(ctx, inst.ID, supervisor.RestartOptions{WarnMins: warn, Reason: msg,
				BeforeStart: func(ctx context.Context) error {
					// §5.3 passo 5: snapshot consistente com a instancia parada. A falha nao bloqueia o
					// update (ele nao toca na persistencia), mas gera alerta.
					if p.Any() && inst.BackupBeforeUpd == 1 && s.Backups != nil {
						if _, err := s.Backups.CreateLocked(ctx, inst.ID, backup.KindPreUpdate, "antes da atualizacao", "system"); err != nil {
							s.log().Error("ALERTA backup_failed: backup pre_update falhou; atualizando mesmo assim", "alert", "backup_failed", "instance", inst.ID, "err", err)
						}
					}
					if !p.Server {
						return nil
					}
					uerr := s.updateServer(ctx, inst.ID)
					if errors.Is(uerr, ErrUpdateTimeout) {
						// C10: no timeout do app_update, o job ja foi cancelado e o alerta emitido;
						// retornamos nil para o Restart subir a instancia novamente com os binarios atuais.
						timedOutErr = uerr
						return nil
					}
					return uerr
				}})
			if err != nil {
				return err
			}
			return timedOutErr
		}
		var err error
		if s.Queue != nil {
			err = s.Queue.Track(ctx, jobType, inst.ID, by, map[string]any{"reason": reason, "mods": p.Mods, "server": p.Server}, run)
		} else {
			err = run(ctx)
		}
		if err != nil && ctx.Err() == nil && !s.draining.Load() {
			s.log().Error("ALERTA "+jobType+"_failed", "alert", jobType+"_failed", "instance", inst.ID, "err", err)
		}
	}()
}

// updateServer enfileira o app_update urgente e espera o resultado com prazo configuravel (spec §5.3 passo 6, C1, C10).
func (s *Service) updateServer(ctx context.Context, id string) error {
	dctx, stopDrain := s.withDrain(ctx)
	defer stopDrain()
	if s.draining.Load() {
		return context.Canceled
	}
	jid, err := s.Prov.Redeploy(dctx, id, "system")
	if err != nil {
		return err
	}
	timeout := s.serverUpdateTimeout()
	tctx, cancelTimeout := context.WithTimeout(dctx, timeout)
	defer cancelTimeout()

	pollInterval := time.Second
	if timeout < 2*time.Second {
		pollInterval = 25 * time.Millisecond
	}
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		j, err := s.Store.R.GetJob(tctx, jid)
		if err == nil && jobs.Terminal(j.Status) {
			if j.Status != jobs.StatusCompleted {
				msg := "falhou"
				if j.ErrorMessage != nil {
					msg = *j.ErrorMessage
				}
				return errors.New("update do servidor " + msg)
			}
			return nil
		}
		select {
		case <-tctx.Done():
			if dctx.Err() != nil {
				return dctx.Err()
			}
			// C10: estouro do prazo ORD_SERVER_UPDATE_TIMEOUT. Cancela o job, libera status 'updating',
			// emite alerta update_timeout e permite subir a instancia com os binarios atuais.
			if s.Queue != nil {
				_ = s.Queue.ForceCancel(context.WithoutCancel(ctx), jid)
			}
			_, _ = s.Store.Write.ExecContext(context.WithoutCancel(ctx),
				`UPDATE instances SET status = 'stopped', updated_at = ? WHERE id = ? AND status = 'updating'`,
				s.now().UnixMilli(), id)
			s.log().Error("ALERTA update_timeout: app_update excedeu o prazo; cancelando job e subindo com binarios atuais",
				"alert", "update_timeout", "instance", id, "job_id", jid, "timeout", timeout)
			if s.OnEvent != nil {
				s.OnEvent(id, "update_timeout", map[string]any{"job_id": jid, "timeout_sec": int(timeout.Seconds())})
			}
			return fmt.Errorf("%w: job %s excedeu %s", ErrUpdateTimeout, jid, timeout)
		case <-t.C:
		}
	}
}
