package supervisor

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// watch monitora uma instancia running: saida inesperada, liveness (frozen) e o periodo estavel
// que zera crash_count. Assume a posse de p.
func (s *Supervisor) watch(id string, p *proc.Process) {
	ctx, cancel := context.WithCancel(s.ctx)
	w := &watcher{cancel: cancel}
	s.mu.Lock()
	if old := s.watchers[id]; old != nil {
		old.cancel()
	}
	s.watchers[id] = w
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer p.Close()
		s.watchLoop(ctx, w, id, p)
	}()
}

func (s *Supervisor) watchLoop(ctx context.Context, w *watcher, id string, p *proc.Process) {
	exited := make(chan struct{})
	waitCtx, stopWait := context.WithCancel(ctx)
	defer stopWait()
	go func() {
		_, _ = p.Wait(waitCtx)
		close(exited)
	}()
	defer func() { stopWait(); <-exited }()

	live := time.NewTicker(s.cfg.LivenessInterval)
	defer live.Stop()
	metrics := time.NewTicker(s.opt.MetricsInterval)
	defer metrics.Stop()
	var sampler cpuSampler
	stable := time.NewTimer(s.opt.StableAfter)
	defer stable.Stop()
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return
		case <-exited:
			if ctx.Err() != nil || p.Alive() {
				return
			}
			s.onExit(w, id)
			return
		case <-stable.C:
			s.resetCrashCount(id)
		case <-metrics.C:
			s.sampleMetrics(ctx, w, id, p, &sampler)
		case <-live.C:
			if w.stopping.Load() {
				continue
			}
			if s.probeA2S(ctx, id) {
				failures = 0
				continue
			}
			failures++
			if failures < s.cfg.LivenessFailures {
				continue
			}
			// A2S falhou N vezes seguidas: so e frozen se o RCon tambem nao responder (spec §5.5).
			if s.probeRCon(ctx, id) {
				failures = 0
				continue
			}
			s.onFrozen(w, id, p)
			return
		}
	}
}

func (s *Supervisor) probeA2S(ctx context.Context, id string) bool {
	inst, err := s.load(ctx, id)
	if err != nil {
		return true
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	info, err := a2s.Info(qctx, fmt.Sprintf("127.0.0.1:%d", inst.QueryPort))
	s.setLive(id, info)
	return err == nil
}

func (s *Supervisor) probeRCon(ctx context.Context, id string) bool {
	inst, err := s.load(ctx, id)
	if err != nil {
		return true
	}
	pw, err := s.box.Decrypt(inst.RconPasswordEnc)
	if err != nil {
		return false
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := rcon.Dial(dctx, rcon.Config{Addr: fmt.Sprintf("127.0.0.1:%d", inst.RconPort), Password: pw, Timeout: 3 * time.Second})
	if err != nil {
		return false
	}
	defer func() { _ = c.Close() }()
	_, err = c.Command(dctx, "players")
	return err == nil
}

func (s *Supervisor) resetCrashCount(id string) {
	unlock := s.lock(id)
	defer unlock()
	inst, err := s.load(s.ctx, id)
	if err != nil || inst.Status != StatusRunning || inst.CrashCount == 0 {
		return
	}
	inst.CrashCount = 0
	s.saveBG(&inst)
	s.log.Info("instancia estavel: crash_count zerado", "instance", id)
}

// onExit trata a saida de um processo que o daemon nao mandou parar.
func (s *Supervisor) onExit(w *watcher, id string) {
	if w.stopping.Load() {
		return
	}
	unlock := s.lock(id)
	defer unlock()
	// Stop pode ter comecado enquanto esperavamos a trava.
	if w.stopping.Load() || s.currentWatcher(id) != w {
		return
	}
	s.dropWatcher(id, w)
	inst, err := s.load(s.ctx, id)
	if err != nil {
		return
	}
	profiles := filepath.Join(inst.RootPath, "profiles")
	if bootdiag.GracefulEnd(profiles) {
		// #shutdown de fora do ToxicLoopZ (admin no jogo, outro painel, messages.xml): nao conta como crash.
		s.log.Warn("ALERTA external_shutdown: a instancia encerrou de forma limpa sem pedido do ToxicLoopZ",
			"alert", "external_shutdown", "instance", id)
		inst.Status = StatusStopped
		clearIdentity(&inst)
		s.saveBG(&inst)
	} else {
		s.log.Error("ALERTA crash: a instancia encerrou inesperadamente", "alert", "crash", "instance", id)
		s.recordCrash(&inst, s.diagnose(profiles, "o processo encerrou inesperadamente"))
	}
	if s.shouldRestart(inst) {
		s.scheduleRestart(id, "unexpected_exit")
	}
}

// onFrozen encerra uma instancia travada (A2S e RCon sem resposta). Aqui o kill e permitido (spec §5.5).
func (s *Supervisor) onFrozen(w *watcher, id string, p *proc.Process) {
	unlock := s.lock(id)
	defer unlock()
	if w.stopping.Load() || s.currentWatcher(id) != w {
		return
	}
	s.dropWatcher(id, w)
	inst, err := s.load(s.ctx, id)
	if err != nil {
		return
	}
	s.log.Error("ALERTA frozen: A2S e RCon sem resposta; encerrando a forca", "alert", "frozen", "instance", id)
	inst.Status = StatusFrozen
	s.saveBG(&inst)
	s.killAndWait(p)
	s.recordCrash(&inst, &bootdiag.Diagnosis{Code: bootdiag.Unknown, Message: "instancia travada (frozen): A2S e RCon sem resposta"})
	if s.shouldRestart(inst) {
		s.scheduleRestart(id, "frozen")
	}
}
