package supervisor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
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
}

// Stop faz a parada graciosa: #lock, #shutdown e espera ate ORD_SHUTDOWN_TIMEOUT_SEC.
// Sem RCon e sem Force, recusa (exit 9) e deixa a instancia rodando.
// Os avisos progressivos (say -1 com warn_mins) entram junto com os comandos da CLI.
func (s *Supervisor) Stop(ctx context.Context, id string, opt StopOptions) error {
	unlock := s.lock(id)
	defer unlock()
	inst, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	switch inst.Status {
	case StatusStopped, StatusCrashed, StatusCrashLoop:
		if inst.DesiredState != StatusStopped {
			inst.DesiredState = StatusStopped
			s.saveBG(&inst)
		}
		return nil
	}

	w := s.currentWatcher(id)
	if w != nil {
		w.stopping.Store(true)
	}
	ident, ok := identityOf(inst)
	p, err := proc.Open(ident)
	if !ok || errors.Is(err, proc.ErrNotRunning) || errors.Is(err, proc.ErrMismatch) {
		s.markStopped(&inst, w)
		return nil
	}
	if err != nil {
		if w != nil {
			w.stopping.Store(false)
		}
		return fmt.Errorf("supervisor: reabrindo processo de %s: %w", id, err)
	}
	defer p.Close()

	prevStatus, prevDesired := inst.Status, inst.DesiredState
	inst.Status, inst.DesiredState = StatusStopping, StatusStopped
	if err := s.save(ctx, &inst); err != nil {
		return err
	}

	client, err := s.dialRCon(ctx, inst)
	if err != nil {
		if opt.Force || prevStatus == StatusFrozen {
			s.log.Warn("ALERTA instance.force_kill: RCon indisponivel, encerrando a forca", "alert", "force_kill", "instance", id, "err", err)
			s.killAndWait(p)
			s.markStopped(&inst, w)
			return nil
		}
		inst.Status, inst.DesiredState = prevStatus, prevDesired
		s.saveBG(&inst)
		if w != nil {
			w.stopping.Store(false)
		}
		return cli.WithCode(cli.ExitPrecondition,
			fmt.Errorf("RCon de %s indisponivel para parada graciosa (%w); a instancia continua rodando; use --force para encerrar a forca", id, err))
	}
	defer func() { _ = client.Close() }()

	return s.shutdownAndWait(ctx, &inst, w, p, client)
}

// shutdownAndWait envia #lock e #shutdown e espera o processo sair; esgotado o prazo, mata
// (permitido porque o servidor aceitou o #shutdown) e devolve exit 8.
func (s *Supervisor) shutdownAndWait(ctx context.Context, inst *dbq.Instance, w *watcher, p *proc.Process, client *rcon.Client) error {
	if _, err := client.Command(ctx, "#lock"); err != nil {
		s.log.Warn("#lock sem resposta", "instance", inst.ID, "err", err)
	}
	sent := s.opt.Now()
	if _, err := client.Command(ctx, "#shutdown"); err != nil && !errors.Is(err, rcon.ErrTimeout) {
		s.log.Warn("#shutdown com erro", "instance", inst.ID, "err", err)
	}
	wctx, cancel := context.WithTimeout(ctx, s.cfg.ShutdownTimeout)
	defer cancel()
	_, err := p.Wait(wctx)
	switch {
	case err == nil:
		s.log.Info("instancia parada", "instance", inst.ID, "after", s.opt.Now().Sub(sent).Round(time.Second))
		s.markStopped(inst, w)
		return nil
	case ctx.Err() != nil:
		// O chamador (ou o daemon) desistiu: continua em stopping; a reconciliacao retoma.
		return ctx.Err()
	default:
		s.log.Error("ALERTA anomalous_shutdown: o servidor nao encerrou apos o #shutdown; encerrando a forca",
			"alert", "anomalous_shutdown", "instance", inst.ID, "timeout", s.cfg.ShutdownTimeout)
		s.killAndWait(p)
		s.markStopped(inst, w)
		return cli.Codef(cli.ExitShutdownTimeout, "instancia %s nao encerrou em %s apos o #shutdown e foi encerrada a forca", inst.ID, s.cfg.ShutdownTimeout)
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
	inst.Status = StatusStopped
	inst.DesiredState = StatusStopped
	clearIdentity(inst)
	s.saveBG(inst)
	removeActiveCfgs(filepath.Join(inst.RootPath, "battleye"))
	if w != nil {
		s.dropWatcher(inst.ID, w)
	}
}

// Relink recria as junctions de mods a partir do banco (ord instance relink). Exige instancia parada.
func (s *Supervisor) Relink(ctx context.Context, id string) ([]depot.Change, error) {
	unlock := s.lock(id)
	defer unlock()
	inst, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	switch inst.Status {
	case StatusStopped, StatusCrashed, StatusCrashLoop:
	default:
		return nil, precondition("instancia %s precisa estar parada para recriar as junctions (status %s)", id, inst.Status)
	}
	mods, err := s.st.R.ListEnabledMods(ctx, id)
	if err != nil {
		return nil, err
	}
	links := make([]depot.ModLink, 0, len(mods))
	for _, m := range mods {
		v := ""
		if m.ActiveVersion != nil {
			v = *m.ActiveVersion
		}
		links = append(links, depot.ModLink{WorkshopID: m.WorkshopID, ActiveVersion: v})
	}
	ch, err := depot.Relink(filepath.Join(inst.RootPath, "server"), s.cfg.DepotDir, links)
	if err != nil {
		return nil, precondition("%v", err)
	}
	return ch, nil
}
