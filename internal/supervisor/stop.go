package supervisor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// StopOptions controla a parada.
type StopOptions struct {
	// Force encerra a forca quando o RCon esta indisponivel. A CLI exige confirmacao e audita
	// instance.force_kill (spec §5.6).
	Force bool
	// WarnMins sao os avisos progressivos em minutos antes do #shutdown (ex.: [10, 5, 1]); spec §5.3.
	WarnMins []int
	// Reason aparece nos avisos e nos logs.
	Reason string
	// ForceAfter estende a espera depois do #shutdown antes de encerrar a forca (spec §5.6
	// --force-after). Zero usa ORD_SHUTDOWN_TIMEOUT_SEC; menor que ele e recusado (exit 2).
	ForceAfter time.Duration
}

// Stop faz a parada graciosa: avisos (say -1), #lock, #shutdown e espera ate ORD_SHUTDOWN_TIMEOUT_SEC.
// Sem RCon e sem Force, recusa (exit 9) e deixa a instancia rodando.
func (s *Supervisor) Stop(ctx context.Context, id string, opt StopOptions) error {
	if opt.ForceAfter != 0 && opt.ForceAfter < s.cfg.ShutdownTimeout {
		return cli.Codef(cli.ExitUsage, "--force-after %s e menor que ORD_SHUTDOWN_TIMEOUT_SEC (%s): o servidor precisa desse tempo para salvar",
			opt.ForceAfter, s.cfg.ShutdownTimeout)
	}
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
	return s.stopLocked(lctx, &inst, opt, StatusStopped)
}

// RestartOptions controla um restart.
type RestartOptions struct {
	WarnMins []int
	Reason   string
	// BeforeStart roda com a instancia parada, antes do boot (ex.: app_update do servidor no apply_update).
	BeforeStart func(ctx context.Context) error
}

// Restart para graciosamente (com avisos), roda BeforeStart e sobe de novo. Uma instancia parada
// apenas sobe. Toda a sequencia segura a trava da instancia (spec §3.3).
func (s *Supervisor) Restart(ctx context.Context, id string, opt RestartOptions) error {
	if s.draining.Load() {
		return ErrDraining
	}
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
	if s.draining.Load() {
		return ErrDraining
	}
	inst, err := s.load(lctx, id)
	if err != nil {
		return err
	}
	switch inst.Status {
	case StatusRunning, StatusFrozen:
		s.log.Info("restart", "instance", id, "reason", opt.Reason, "warn_mins", opt.WarnMins)
		if err := s.stopLocked(lctx, &inst, StopOptions{WarnMins: opt.WarnMins, Reason: opt.Reason}, StatusRunning); err != nil {
			return err
		}
	case StatusStopped, StatusCrashed, StatusCrashLoop:
	default:
		return conflict("instancia %s em %s; restart indisponivel agora", id, inst.Status)
	}
	if s.draining.Load() {
		return ErrDraining
	}
	if opt.BeforeStart != nil {
		if err := opt.BeforeStart(lctx); err != nil {
			return err
		}
	}
	if s.draining.Load() {
		return ErrDraining
	}
	inst, err = s.load(lctx, id)
	if err != nil {
		return err
	}
	if inst.Status == StatusCrashLoop {
		inst.CrashCount, inst.RestartPaused = 0, 0
	}
	inst.DesiredState = StatusRunning
	return s.boot(lctx, &inst)
}

// stopLocked e a parada comum a Stop e Restart. desired e o desired_state final.
func (s *Supervisor) stopLocked(ctx context.Context, inst *dbq.Instance, opt StopOptions, desired string) error {
	id := inst.ID
	reason := StopReasonNone
	if desired == StatusStopped {
		reason = StopReasonManual
	}
	switch inst.Status {
	case StatusStopped, StatusCrashed, StatusCrashLoop:
		if inst.DesiredState != desired || inst.StopReason != reason {
			inst.DesiredState = desired
			inst.StopReason = reason
			s.saveBG(inst)
		}
		return nil
	}

	ident, ok := identityOf(*inst)
	p, err := proc.Open(ident)
	w := s.currentWatcher(id)
	if !ok || errors.Is(err, proc.ErrNotRunning) || errors.Is(err, proc.ErrMismatch) {
		if w != nil {
			w.stopping.Store(true)
		}
		inst.StopReason = reason
		s.markStoppedWithDesired(inst, w, desired)
		return nil
	}
	if err != nil {
		return fmt.Errorf("supervisor: reabrindo processo de %s: %w", id, err)
	}
	defer p.Close()

	client, err := s.dialRCon(ctx, *inst)
	if err != nil {
		if opt.Force || inst.Status == StatusFrozen {
			s.log.Warn("ALERTA instance.force_kill: RCon indisponivel, encerrando a forca", "alert", "force_kill", "instance", id, "err", err)
			if w != nil {
				w.stopping.Store(true)
			}
			s.killAndWait(p)
			inst.StopReason = reason
			s.markStoppedWithDesired(inst, w, desired)
			return nil
		}
		return cli.WithCode(cli.ExitPrecondition,
			fmt.Errorf("RCon de %s indisponivel para parada graciosa (%w); a instancia continua rodando; use --force para encerrar a forca", id, err))
	}
	defer func() { _ = client.Close() }()

	// Avisos com a instancia ainda em running: os jogadores continuam no servidor (spec §5.3).
	if err := s.warn(ctx, *inst, client, opt.WarnMins, opt.Reason); err != nil {
		return err
	}

	if w != nil {
		w.stopping.Store(true)
	}
	inst.Status, inst.DesiredState, inst.StopReason = StatusStopping, desired, reason
	if err := s.save(ctx, inst); err != nil {
		return err
	}
	err = s.shutdownAndWait(ctx, inst, w, p, client, opt.ForceAfter, desired)
	if inst.DesiredState != desired || inst.StopReason != reason {
		inst.DesiredState = desired
		inst.StopReason = reason
		s.saveBG(inst)
	}
	return err
}

// warn envia "say -1" em cada minuto de mins (ordem decrescente) e #lock aos 60 s (spec §5.3).
// A unidade e Options.WarnUnit (1 min; menor nos testes).
func (s *Supervisor) warn(ctx context.Context, inst dbq.Instance, client *rcon.Client, mins []int, reason string) error {
	if len(mins) == 0 {
		return nil
	}
	ms := slices.Clone(mins)
	slices.Sort(ms)
	slices.Reverse(ms)
	unit := s.opt.WarnUnit
	start := s.opt.Now()
	end := start.Add(time.Duration(ms[0]) * unit)
	locked := false
	sleepUntil := func(t time.Time) error {
		d := t.Sub(s.opt.Now())
		if d <= 0 {
			return nil
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	msg := func(m int) string {
		txt := fmt.Sprintf("O servidor sera reiniciado em %d minuto(s).", m)
		if m == 1 {
			txt = "O servidor sera reiniciado em 1 minuto. Va para um lugar seguro."
		}
		if reason != "" {
			txt += " Motivo: " + reason
		}
		return "say -1 " + txt
	}
	for _, m := range ms {
		if m <= 0 {
			continue
		}
		if err := sleepUntil(end.Add(-time.Duration(m) * unit)); err != nil {
			return err
		}
		if _, err := client.Command(ctx, msg(m)); err != nil {
			s.log.Warn("aviso RCon sem resposta", "instance", inst.ID, "err", err)
		}
		if m == 1 && !locked {
			if _, err := client.Command(ctx, "#lock"); err == nil {
				locked = true
			}
		}
	}
	if !locked {
		if err := sleepUntil(end.Add(-unit)); err != nil {
			return err
		}
		_, _ = client.Command(ctx, "#lock")
	}
	return sleepUntil(end)
}

// shutdownAndWait envia #lock e #shutdown e espera o processo sair; esgotado o prazo, mata
// (permitido porque o servidor aceitou o #shutdown) e devolve exit 8.
// shutdownAndWait manda #lock e #shutdown e espera o processo sair; depois de wait (0 = o
// ORD_SHUTDOWN_TIMEOUT_SEC) encerra a forca.
func (s *Supervisor) shutdownAndWait(ctx context.Context, inst *dbq.Instance, w *watcher, p *proc.Process, client *rcon.Client, wait time.Duration, desired string) error {
	if wait < s.cfg.ShutdownTimeout {
		wait = s.cfg.ShutdownTimeout
	}
	if _, err := client.Command(ctx, "#lock"); err != nil {
		s.log.Warn("#lock sem resposta", "instance", inst.ID, "err", err)
	}
	sent := s.opt.Now()
	if _, err := client.Command(ctx, "#shutdown"); err != nil && !errors.Is(err, rcon.ErrTimeout) {
		s.log.Warn("#shutdown com erro", "instance", inst.ID, "err", err)
	}
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	_, err := p.Wait(wctx)
	switch {
	case err == nil:
		s.log.Info("instancia parada", "instance", inst.ID, "after", s.opt.Now().Sub(sent).Round(time.Second))
		s.markStoppedWithDesired(inst, w, desired)
		return nil
	case ctx.Err() != nil:
		// O chamador (ou o daemon) desistiu: continua em stopping; a reconciliacao retoma.
		return ctx.Err()
	default:
		s.log.Error("ALERTA anomalous_shutdown: o servidor nao encerrou apos o #shutdown; encerrando a forca",
			"alert", "anomalous_shutdown", "instance", inst.ID, "timeout", wait)
		s.killAndWait(p)
		s.markStoppedWithDesired(inst, w, desired)
		return cli.Codef(cli.ExitShutdownTimeout, "instancia %s nao encerrou em %s apos o #shutdown e foi encerrada a forca", inst.ID, wait)
	}
}

func (s *Supervisor) dialRCon(ctx context.Context, inst dbq.Instance) (*rcon.Client, error) {
	pw, err := s.box.Decrypt(inst.RconPasswordEnc)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return rcon.Dial(dctx, rcon.Config{Addr: fmt.Sprintf("127.0.0.1:%d", inst.RconPort), Password: pw, Timeout: 3 * time.Second})
}

func (s *Supervisor) markStopped(inst *dbq.Instance, w *watcher) {
	s.markStoppedWithDesired(inst, w, StatusStopped)
}

func (s *Supervisor) markStoppedWithDesired(inst *dbq.Instance, w *watcher, desired string) {
	inst.Status = StatusStopped
	inst.DesiredState = desired
	clearIdentity(inst)
	s.saveBG(inst)
	removeActiveCfgs(filepath.Join(inst.RootPath, "battleye"))
	if w != nil {
		s.dropWatcher(inst.ID, w)
	}
}

// Relink recria as junctions de mods a partir do banco (ord instance relink). Exige instancia parada.
func (s *Supervisor) Relink(ctx context.Context, id string) (depot.RelinkResult, error) {
	var res depot.RelinkResult
	err := s.WithStopped(ctx, id, func(inst dbq.Instance) error {
		var rerr error
		res, rerr = s.RelinkLocked(ctx, inst)
		return rerr
	})
	return res, err
}

// RelinkLocked recria as junctions de mods de uma instancia ja validada e travada por WithStopped (M2).
func (s *Supervisor) RelinkLocked(ctx context.Context, inst dbq.Instance) (depot.RelinkResult, error) {
	mods, err := s.st.R.ListEnabledMods(ctx, inst.ID)
	if err != nil {
		return depot.RelinkResult{}, err
	}
	links := make([]depot.ModLink, 0, len(mods))
	for _, m := range mods {
		v := ""
		if m.ActiveVersion != nil {
			v = *m.ActiveVersion
		}
		links = append(links, depot.ModLink{WorkshopID: m.WorkshopID, Name: m.Name, ActiveVersion: v})
	}
	res, err := depot.RelinkPartial(filepath.Join(inst.RootPath, "server"), s.cfg.DepotDir, links)
	if err != nil {
		return depot.RelinkResult{}, precondition("%v", err)
	}
	return res, nil
}

// RCon envia um comando a instancia em execucao e devolve a resposta (ord rcon send).
// Reutiliza a sessao RCon persistente da instancia quando ativa, sem duplicar conexao UDP.
// Um #shutdown enviado por aqui nao e iniciado pelo supervisor: a saida e tratada como external_shutdown.
func (s *Supervisor) RCon(ctx context.Context, id, command string) (string, error) {
	inst, err := s.load(ctx, id)
	if err != nil {
		return "", err
	}
	if inst.Status != StatusRunning {
		return "", precondition("instancia %s nao esta rodando (status %s)", id, inst.Status)
	}
	if c := s.activeRCon(id); c != nil {
		return c.Command(ctx, command)
	}
	client, err := s.dialRCon(ctx, inst)
	if err != nil {
		return "", cli.WithCode(cli.ExitPrecondition, fmt.Errorf("RCon de %s indisponivel: %w", id, err))
	}
	defer func() { _ = client.Close() }()
	return client.Command(ctx, command)
}
