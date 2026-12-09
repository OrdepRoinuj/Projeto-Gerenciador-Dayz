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

	// Mantem uma sessao RCon persistente por instancia running bombeando eventos 0x02 para o broker
	// e reutilizada por RCon(...) e probeRCon (sem duplicar socket UDP).
	rconCtx, stopRCon := context.WithCancel(ctx)
	rconDone := make(chan struct{})
	go func() {
		defer close(rconDone)
		s.rconPump(rconCtx, w, id)
	}()
	defer func() { stopRCon(); <-rconDone }()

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
			if w.stopping.Load() || s.livenessPaused.Load() {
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
	if c := s.activeRCon(id); c != nil {
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := c.Command(qctx, "players")
		return err == nil
	}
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

// rconPump mantem uma sessao RCon persistente enquanto a instancia esta running,
// bombeando eventos 0x02 (chat, conexoes, avisos BattlEye) para o broker da instancia.
// Reconecta com backoff em quedas temporarias de UDP e encerra limpo quando ctx e cancelado.
func (s *Supervisor) rconPump(ctx context.Context, w *watcher, id string) {
	broker := s.ConsoleBroker(id)
	backoff := time.Second
	for ctx.Err() == nil {
		inst, err := s.load(ctx, id)
		if err != nil {
			return
		}
		client, err := s.dialRCon(ctx, inst)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		backoff = time.Second
		w.setRCon(client)

		// Fecha client assim que ctx (ou sessCtx) cancelar, garantindo que client.Messages() feche
		// e nenhuma goroutine vaze.
		sessCtx, cancelSess := context.WithCancel(ctx)
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			<-sessCtx.Done()
			_ = client.Close()
		}()

		for msg := range client.Messages() {
			broker.Publish(rcon.ConsoleEvent{
				At:   msg.At.UnixMilli(),
				Text: msg.Text,
			})
		}

		w.clearRCon(client)
		cancelSess()
		<-closed
	}
}

func (s *Supervisor) resetCrashCount(id string) {
	unlock, err := s.lockCtx(s.ctx, id)
	if err != nil {
		return
	}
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
	if w.stopping.Load() || s.draining.Load() {
		return
	}
	unlock, err := s.lockCtx(s.ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	// Stop ou PRESHUTDOWN podem ter comecado enquanto esperavamos a trava.
	if w.stopping.Load() || s.draining.Load() || s.currentWatcher(id) != w {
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
	if s.draining.Load() {
		return
	}
	unlock, err := s.lockCtx(s.ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	if w.stopping.Load() || s.draining.Load() || s.currentWatcher(id) != w {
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
