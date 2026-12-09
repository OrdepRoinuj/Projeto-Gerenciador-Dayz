package supervisor

import (
	"context"
	"errors"
	"sync"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

// ShutdownAll e o desligamento do host (PRESHUTDOWN, spec §3.2): entra em drenagem, para todas
// as instancias em paralelo sem avisos progressivos (say -1, #lock, #shutdown direto) e mantem
// desired_state, para que voltem sozinhas quando o daemon subir depois do reboot.
func (s *Supervisor) ShutdownAll(ctx context.Context) {
	s.Drain()
	insts, err := s.st.R.ListInstances(ctx)
	if err != nil {
		s.log.Error("desligamento do host: listando instancias", "err", err)
		return
	}
	var wg sync.WaitGroup
	for _, i := range insts {
		switch i.Status {
		case StatusRunning, StatusStarting, StatusStopping, StatusFrozen:
		default:
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			s.shutdownForHost(ctx, id)
		}(i.ID)
	}
	wg.Wait()
}

func (s *Supervisor) shutdownForHost(ctx context.Context, id string) {
	// C1: tenta adquirir a trava com timeout curto (~5 s). Se outra rotina ainda nao liberou,
	// prossegue sem a trava: o desligamento do host tem precedencia e revalida a tupla PID.
	lctx, lcancel := context.WithTimeout(ctx, s.opt.ShutdownLockTimeout)
	unlock, lockErr := s.lockCtx(lctx, id)
	lcancel()
	if lockErr == nil {
		defer unlock()
	} else {
		s.log.Warn("desligamento do host: trava da instancia nao obtida no prazo; prosseguindo com revalidacao de PID",
			"instance", id, "timeout", s.opt.ShutdownLockTimeout, "err", lockErr)
	}
	inst, err := s.load(ctx, id)
	if err != nil {
		return
	}
	w := s.currentWatcher(id)
	if w != nil {
		w.stopping.Store(true)
	}
	ident, ok := identityOf(inst)
	p, err := proc.Open(ident)
	if !ok || errors.Is(err, proc.ErrNotRunning) || errors.Is(err, proc.ErrMismatch) {
		desired := inst.DesiredState
		inst.StopReason = StopReasonNone
		s.markStoppedWithDesired(&inst, w, desired)
		return
	}
	if err != nil {
		s.log.Error("desligamento do host: reabrindo processo", "instance", id, "err", err)
		return
	}
	defer p.Close()

	desired := inst.DesiredState
	inst.Status = StatusStopping
	inst.StopReason = StopReasonHostPreShutdown
	s.saveBG(&inst)
	client, err := s.dialRCon(ctx, inst)
	if err != nil {
		// Sem RCon nao ha como parar com seguranca; o Windows vai encerrar o processo ao desligar.
		// Mantem status='stopping', stop_reason='host_preshutdown' e desired_state preservado para
		// a reconciliacao no proximo boot (M2).
		s.log.Error("ALERTA host_shutdown_unsafe: RCon indisponivel durante o desligamento do host", "alert", "host_shutdown_unsafe", "instance", id, "err", err)
		return
	}
	defer func() { _ = client.Close() }()
	_, _ = client.Command(ctx, "say -1 O servidor esta sendo desligado para manutencao do host.")
	if err := s.shutdownAndWait(ctx, &inst, w, p, client, 0, desired); err != nil {
		s.log.Warn("desligamento do host terminou com erro", "instance", id, "err", err)
	}
	inst.DesiredState = desired
	if inst.Status == StatusStopped {
		inst.StopReason = StopReasonNone
	} else {
		inst.StopReason = StopReasonHostPreShutdown
	}
	s.saveBG(&inst)
}
