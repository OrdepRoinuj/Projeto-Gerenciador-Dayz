package supervisor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// Reconcile aplica a tabela da spec §3.2.1 a todas as instancias. Roda antes de aceitar comandos.
func (s *Supervisor) Reconcile(ctx context.Context) error {
	now := s.opt.Now().UnixMilli()
	if n, err := s.st.W.FailRunningJobs(ctx, &now); err != nil {
		return fmt.Errorf("supervisor: marcando jobs interrompidos: %w", err)
	} else if n > 0 {
		s.log.Warn("jobs interrompidos pela parada do daemon marcados como failed", "count", n)
	}
	insts, err := s.st.R.ListInstances(ctx)
	if err != nil {
		return fmt.Errorf("supervisor: listando instancias: %w", err)
	}
	for _, inst := range insts {
		s.reconcileOne(ctx, inst.ID)
	}
	return nil
}

func (s *Supervisor) reconcileOne(ctx context.Context, id string) {
	unlock, err := s.lockCtx(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	inst, err := s.load(ctx, id)
	if err != nil {
		return
	}
	log := s.log.With("instance", id, "status", inst.Status)

	var p *proc.Process
	hadTuple := false
	if ident, ok := identityOf(inst); ok {
		hadTuple = true
		p, err = proc.Open(ident)
		switch {
		case err == nil:
		case errors.Is(err, proc.ErrNotRunning), errors.Is(err, proc.ErrMismatch):
			p = nil
		default:
			log.Error("nao foi possivel verificar o processo; instancia deixada como esta", "err", err)
			return
		}
	}
	// C10: quando a tupla PID esta ausente (ou nao corresponde), varre processos ativos pelo
	// image path <root>\server\DayZServer_x64.exe e adota o processo orfao emitindo alerta adopted_process.
	adoptedByExe := false
	if p == nil && !hadTuple {
		expectedExe := filepath.Join(inst.RootPath, "server", platform.ServerBinary)
		if found, ferr := proc.FindByExe(expectedExe); ferr == nil && found != nil {
			p = found
			adoptedByExe = true
			setIdentity(&inst, p.Identity())
			log.Warn("ALERTA adopted_process: processo vivo encontrado sem tupla PID e adotado",
				"alert", "adopted_process", "pid", p.Identity().PID, "exe", p.Identity().Exe)
			if s.opt.OnEvent != nil {
				s.opt.OnEvent(id, "instance.adopted_process", map[string]any{
					"pid": p.Identity().PID,
					"exe": p.Identity().Exe,
				})
			}
			s.saveBG(&inst)
		}
	}
	alive := p != nil
	handed := false
	defer func() {
		if p != nil && !handed {
			p.Close()
		}
	}()

	switch inst.Status {
	case StatusRunning:
		if alive {
			log.Info("retomando monitoramento", "pid", p.Identity().PID)
			handed = true
			s.watch(id, p)
			return
		}
		log.Error("ALERTA crash: processo morreu com o daemon parado", "alert", "crash")
		s.recordCrash(&inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "o processo encerrou enquanto o daemon estava parado"})
		if s.shouldAutoStartOnBoot(inst) {
			s.scheduleBootRestart(id, "crashed_while_daemon_down")
		}

	case StatusStarting, StatusUpdating:
		if alive {
			log.Info("retomando readiness", "pid", p.Identity().PID)
			handed = true
			s.resumeBoot(id, p)
			return
		}
		if inst.Status == StatusUpdating {
			log.Warn("ALERTA update_interrupted: reaplique o update", "alert", "update_interrupted")
			inst.Status = StatusStopped
			clearIdentity(&inst)
			s.saveBG(&inst)
			return
		}
		s.recordCrash(&inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "boot interrompido: o processo nao esta mais vivo"})

	case StatusStopping:
		if alive {
			log.Info("retomando parada graciosa", "pid", p.Identity().PID)
			handed = true
			s.resumeStop(id, p)
			return
		}
		if inst.StopReason == StopReasonHostPreShutdown {
			desired := inst.DesiredState
			log.Info("parada por PRESHUTDOWN concluida enquanto o daemon estava fora; preservando desired_state",
				"desired_state", desired)
			inst.StopReason = StopReasonNone
			s.markStoppedWithDesired(&inst, nil, desired)
			if s.shouldAutoStartOnBoot(inst) {
				log.Info("instancia parada por PRESHUTDOWN com auto_restart ligado e desired_state=running: iniciando")
				s.scheduleBootRestart(id, "daemon_boot")
			}
			return
		}
		s.markStopped(&inst, nil)

	case StatusFrozen:
		if alive {
			log.Error("ALERTA frozen: retomando encerramento forcado", "alert", "frozen")
			s.killAndWait(p)
		}
		s.recordCrash(&inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "instancia travada (frozen)"})
		if s.shouldAutoStartOnBoot(inst) {
			s.scheduleBootRestart(id, "frozen")
		}

	case StatusStopped, StatusCrashed, StatusCrashLoop:
		if !alive && inst.Status == StatusStopped {
			if s.shouldAutoStartOnBoot(inst) {
				// Parada pelo desligamento do host (ShutdownAll mantem desired_state) com auto_restart ligado:
				// a instancia volta automaticamente com o daemon.
				log.Info("instancia parada com auto_restart ligado e desired_state=running: iniciando")
				s.scheduleBootRestart(id, "daemon_boot")
				return
			}
			if inst.DesiredState == StatusRunning && inst.AutoRestart == 0 {
				log.Info("instancia parada com auto_restart desligado: aguardando inicio manual")
			}
		}
		if alive {
			if !adoptedByExe {
				log.Warn("ALERTA adopted_process: processo vivo de instancia parada adotado como running", "alert", "adopted_process", "pid", p.Identity().PID)
				if s.opt.OnEvent != nil {
					s.opt.OnEvent(id, "instance.adopted_process", map[string]any{
						"pid": p.Identity().PID,
						"exe": p.Identity().Exe,
					})
				}
			}
			inst.Status = StatusRunning
			s.saveBG(&inst)
			handed = true
			s.watch(id, p)
		}
	}
}

// resumeBoot retoma a readiness de uma instancia que estava subindo quando o daemon parou.
// O prazo conta a partir de pid_started_at.
func (s *Supervisor) resumeBoot(id string, p *proc.Process) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		unlock, err := s.lockCtx(s.lifecycleCtx, id)
		if err != nil {
			p.Close()
			return
		}
		defer unlock()
		inst, err := s.load(s.lifecycleCtx, id)
		if err != nil {
			p.Close()
			return
		}
		inst.Status = StatusStarting
		if err := s.finishBoot(s.lifecycleCtx, &inst, p); err != nil && s.lifecycleCtx.Err() == nil && s.ctx.Err() == nil {
			s.log.Error("readiness retomada falhou", "instance", id, "err", err)
		}
	}()
}

// resumeStop retoma uma parada interrompida: reenvia o #shutdown e espera (spec §3.2.1).
func (s *Supervisor) resumeStop(id string, p *proc.Process) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer p.Close()
		unlock, err := s.lockCtx(s.lifecycleCtx, id)
		if err != nil {
			return
		}
		defer unlock()
		inst, err := s.load(s.lifecycleCtx, id)
		if err != nil {
			return
		}
		client, err := s.dialRCon(s.lifecycleCtx, inst)
		if err != nil {
			s.log.Error("RCon indisponivel ao retomar a parada; instancia segue em stopping", "instance", id, "err", err)
			return
		}
		defer func() { _ = client.Close() }()
		ctx, cancel := context.WithTimeout(s.lifecycleCtx, s.cfg.ShutdownTimeout+30*time.Second)
		defer cancel()
		desired := StatusStopped
		if inst.StopReason == StopReasonHostPreShutdown {
			desired = inst.DesiredState
		}
		if err := s.shutdownAndWait(ctx, &inst, nil, p, client, 0, desired); err != nil {
			s.log.Warn("parada retomada terminou com erro", "instance", id, "err", err)
		}
		if inst.StopReason == StopReasonHostPreShutdown && inst.Status == StatusStopped {
			inst.StopReason = StopReasonNone
			s.saveBG(&inst)
		}
	}()
}
