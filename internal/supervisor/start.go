package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/netcheck"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// Start sobe a instancia e so retorna quando ela fica running ou o boot falha.
// Tambem tira a instancia de crash_loop (spec §5.5).
func (s *Supervisor) Start(ctx context.Context, id string) error {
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
	case StatusRunning, StatusStarting, StatusStopping, StatusUpdating, StatusFrozen:
		return conflict("instancia %s ja esta em execucao (status %s)", id, inst.Status)
	case StatusCrashLoop:
		inst.CrashCount, inst.RestartPaused = 0, 0
	}
	inst.DesiredState = StatusRunning
	return s.boot(lctx, &inst)
}

// boot executa o fluxo de inicializacao. Quem chama segura a trava da instancia.
func (s *Supervisor) boot(ctx context.Context, inst *dbq.Instance) error {
	if s.draining.Load() {
		return ErrDraining
	}
	inst.StopReason = StopReasonNone
	slot := slotOf(*inst)
	if err := netcheck.CheckFree(slot.All()); err != nil {
		inst.Status = StatusStopped
		s.setDiagnosis(inst, &bootdiag.Diagnosis{Code: bootdiag.PortInUse, Message: err.Error()})
		s.saveBG(inst)
		return cli.WithCode(cli.ExitConflict, fmt.Errorf("instancia %s: %w", inst.ID, err))
	}

	if s.opt.BeforeBoot != nil {
		s.opt.BeforeBoot(ctx, *inst) // ex.: publicacao de conteudo pendente (spec §13.3); nunca impede o boot
	}
	prep, diag, err := s.prepare(ctx, inst)
	if err != nil {
		inst.Status = StatusStopped
		s.setDiagnosis(inst, diag)
		s.saveBG(inst)
		return err
	}

	inst.Status = StatusStarting
	inst.StopReason = StopReasonNone
	inst.LastBootFailureJson = nil
	clearIdentity(inst)
	if err := s.save(ctx, inst); err != nil {
		return err
	}

	if s.draining.Load() {
		return ErrDraining
	}
	// C10: inicia suspenso (CREATE_SUSPENDED), captura a tupla completa, persiste no SQLite com
	// retry curto e so chama ResumeThread apos a confirmacao no banco; se falhar, termina o processo.
	res, err := proc.Spawn(proc.SpawnSpec{
		Exe: prep.cmd.Exe, CommandLine: prep.cmd.CommandLine, Args: prep.cmd.Args,
		Dir: prep.cmd.Dir, Env: proc.FilteredEnv(os.Environ()), Affinity: prep.affinity, Suspended: true,
	})
	if err != nil {
		inst.Status = StatusStopped
		s.setDiagnosis(inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: err.Error()})
		s.saveBG(inst)
		return err
	}
	p := res.Process
	if !res.BrokeAway {
		s.log.Warn("o daemon esta num Job sem breakaway: a instancia pode cair junto com ele (aceitavel so em desenvolvimento)",
			"instance", inst.ID)
	}
	setIdentity(inst, p.Identity())
	if err := s.persistSpawnIdentity(ctx, inst); err != nil {
		s.log.Error("falha ao persistir tupla PID apos CREATE_SUSPENDED; encerrando processo sem retomar",
			"instance", inst.ID, "pid", p.Identity().PID, "err", err)
		s.killAndWait(p)
		p.Close()
		clearIdentity(inst)
		inst.Status = StatusStopped
		s.setDiagnosis(inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "falha ao persistir PID no banco: " + err.Error()})
		s.saveBG(inst)
		return err
	}
	if err := p.Resume(); err != nil {
		s.log.Error("falha ao retomar thread principal; encerrando processo",
			"instance", inst.ID, "pid", p.Identity().PID, "err", err)
		s.killAndWait(p)
		p.Close()
		clearIdentity(inst)
		inst.Status = StatusStopped
		s.setDiagnosis(inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "falha ao retomar processo: " + err.Error()})
		s.saveBG(inst)
		return err
	}
	s.log.Info("instancia lancada", "instance", inst.ID, "pid", p.Identity().PID)

	return s.finishBoot(ctx, inst, p)
}

func (s *Supervisor) persistSpawnIdentity(ctx context.Context, inst *dbq.Instance) error {
	saveFn := s.save
	if s.saveIdentityFn != nil {
		saveFn = s.saveIdentityFn
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(time.Duration(attempt) * 100 * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		if err := saveFn(ctx, inst); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

// finishBoot espera a readiness e coloca a instancia em running (ou registra a falha).
// Assume a posse de p: ou o entrega ao watcher, ou o fecha.
func (s *Supervisor) finishBoot(ctx context.Context, inst *dbq.Instance, p *proc.Process) error {
	started := time.UnixMilli(p.Identity().StartedAt)
	readyAfter, diag, err := s.awaitReady(ctx, *inst, p, started)
	if err != nil {
		// Daemon parando no meio do boot: deixa em starting; a reconciliacao retoma a readiness.
		p.Close()
		return err
	}
	if diag != nil {
		s.log.Error("boot falhou", "instance", inst.ID, "code", diag.Code, "message", diag.Message)
		s.killAndWait(p)
		p.Close()
		s.recordCrash(inst, diag)
		if !s.draining.Load() && s.shouldRestart(*inst) {
			s.scheduleRestart(inst.ID, "boot_failed")
		}
		return fmt.Errorf("boot de %s falhou (%s): %s", inst.ID, diag.Code, diag.Message)
	}

	ms := readyAfter.Milliseconds()
	inst.Status = StatusRunning
	inst.LastReadyMs = &ms
	s.saveBG(inst)
	if limit := s.readyTimeout(*inst); readyAfter > limit*7/10 {
		s.log.Warn("readiness usou mais de 70% do prazo; considere aumentar ready_timeout_sec",
			"instance", inst.ID, "ready_after", readyAfter.Round(time.Second), "timeout", limit)
	}
	s.log.Info("instancia pronta", "instance", inst.ID, "ready_after", readyAfter.Round(time.Second))
	s.auditPorts(*inst, p.Identity().PID)
	if s.opt.AfterBoot != nil {
		s.opt.AfterBoot(context.WithoutCancel(ctx), inst.ID)
	}
	s.watch(inst.ID, p)
	return nil
}

// awaitReady espera A2S e o login RCon (o marco real, spec §5.5). Devolve err so se ctx acabar.
func (s *Supervisor) awaitReady(ctx context.Context, inst dbq.Instance, p *proc.Process, started time.Time) (time.Duration, *bootdiag.Diagnosis, error) {
	deadline := started.Add(s.readyTimeout(inst))
	pw, err := s.box.Decrypt(inst.RconPasswordEnc)
	if err != nil {
		return 0, &bootdiag.Diagnosis{Code: bootdiag.BattlEyeInit, Message: "senha RCon ilegivel: " + err.Error()}, nil
	}
	queryAddr := fmt.Sprintf("127.0.0.1:%d", inst.QueryPort)
	rconAddr := fmt.Sprintf("127.0.0.1:%d", inst.RconPort)
	profiles := filepath.Join(inst.RootPath, "profiles")

	a2sOK := false
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-tick.C:
		}
		if !p.Alive() {
			return 0, s.diagnose(profiles, "o processo encerrou durante o boot"), nil
		}
		if s.opt.Now().After(deadline) {
			if a2sOK {
				d := s.diagnose(profiles, "")
				if d.Code == bootdiag.Unknown {
					d.Code, d.Message = bootdiag.BattlEyeInit, "A2S respondeu, mas o RCon nao aceitou login dentro do prazo"
				}
				return 0, d, nil
			}
			return 0, s.diagnose(profiles, "readiness nao atingida dentro de "+s.readyTimeout(inst).String()), nil
		}
		if !a2sOK {
			qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			info, err := a2s.Info(qctx, queryAddr)
			cancel()
			a2sOK = err == nil
			if a2sOK {
				s.setLive(inst.ID, info)
			}
			continue // o RCon sempre sobe depois do A2S (S-6)
		}
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		c, err := rcon.Dial(dctx, rcon.Config{Addr: rconAddr, Password: pw, Timeout: 2 * time.Second})
		cancel()
		if err == nil {
			_ = c.Close()
			return s.opt.Now().Sub(started), nil, nil
		}
		if errors.Is(err, rcon.ErrAuth) {
			return 0, &bootdiag.Diagnosis{Code: bootdiag.BattlEyeInit, Message: "o BattlEye recusou a senha RCon gerada"}, nil
		}
	}
}

// diagnose classifica os logs do boot; fallback e a mensagem usada quando nada casa.
func (s *Supervisor) diagnose(profiles, fallback string) *bootdiag.Diagnosis {
	code, hint, lines := bootdiag.Classify(bootdiag.Collect(profiles))
	msg := fallback
	if code != bootdiag.Unknown {
		msg = "padrao reconhecido no log: " + code
		if fallback != "" {
			msg = fallback + "; " + msg
		}
	}
	if msg == "" {
		msg = "falha de boot sem padrao reconhecido"
	}
	return &bootdiag.Diagnosis{Code: code, Message: msg, Hint: hint, LogLines: lines}
}

// auditPorts confere as portas reais do processo (spec §4.2) e registra alertas.
func (s *Supervisor) auditPorts(inst dbq.Instance, pid int) {
	eps, err := netcheck.UDPEndpoints()
	if err != nil {
		s.log.Warn("nao foi possivel listar portas por PID", "instance", inst.ID, "err", err)
		return
	}
	mine := netcheck.PortsOf(eps, pid)
	s.log.Info("portas da instancia", "instance", inst.ID, "pid", pid, "udp", netcheck.Describe(mine))
	for _, a := range netcheck.Audit(mine, slotOf(inst)) {
		level := s.log.Warn
		if a.Code == "rcon_exposed" {
			level = s.log.Error
		}
		level("ALERTA "+a.Code, "alert", a.Code, "instance", inst.ID, "port", a.Port, "addr", a.Addr.String(), "message", a.Message)
	}
}

func (s *Supervisor) killAndWait(p *proc.Process) {
	if err := p.Kill(); err != nil {
		s.log.Error("falha ao encerrar processo", "pid", p.Identity().PID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 15*time.Second)
	defer cancel()
	_, _ = p.Wait(ctx)
}
