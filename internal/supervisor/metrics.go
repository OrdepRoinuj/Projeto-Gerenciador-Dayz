package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

// cpuSampler guarda a leitura anterior para calcular o uso de CPU entre duas amostras.
type cpuSampler struct {
	last   time.Duration
	lastAt time.Time
}

// percent devolve o uso de CPU em % do host (todos os nucleos = 100) desde a ultima amostra.
func (c *cpuSampler) percent(cpu time.Duration, at time.Time, cores int) (float64, bool) {
	defer func() { c.last, c.lastAt = cpu, at }()
	if c.lastAt.IsZero() || cores <= 0 {
		return 0, false
	}
	wall := at.Sub(c.lastAt)
	if wall <= 0 || cpu < c.last {
		return 0, false
	}
	pct := float64(cpu-c.last) / float64(wall) / float64(cores) * 100
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

// sampleMetrics le CPU e PrivateUsage do processo e aplica o restart por memoria
// (mem_restart_mb, spec §5.5.2): restart seguro, com os avisos da instancia, uma unica vez.
func (s *Supervisor) sampleMetrics(ctx context.Context, w *watcher, id string, p *proc.Process, c *cpuSampler) {
	cpu, err := p.CPUTime()
	if err != nil {
		return
	}
	priv, err := p.PrivateBytes()
	if err != nil {
		return
	}
	pct, _ := c.percent(cpu, s.opt.Now(), runtime.NumCPU())
	mb := int64(priv >> 20)
	s.setMetrics(id, pct, mb)

	if w.stopping.Load() || w.memRestart.Load() || s.livenessPaused.Load() || s.draining.Load() {
		return
	}
	inst, err := s.load(ctx, id)
	if err != nil || inst.MemRestartMb == nil || *inst.MemRestartMb <= 0 || mb <= *inst.MemRestartMb {
		return
	}
	if !w.memRestart.CompareAndSwap(false, true) {
		return
	}
	limit := *inst.MemRestartMb
	var warn []int
	_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	reason := fmt.Sprintf("memoria %d MB acima do limite de %d MB", mb, limit)
	s.log.Warn("restart por memoria", "instance", id, "private_mb", mb, "limit_mb", limit)
	if s.opt.OnEvent != nil {
		s.opt.OnEvent(id, "instance.mem_restart", map[string]any{"private_mb": mb, "limit_mb": limit})
	}
	s.wg.Add(1)
	go func() { // fora do watchLoop: o restart encerra este watcher
		defer s.wg.Done()
		if err := s.Restart(s.ctx, id, RestartOptions{WarnMins: warn, Reason: reason}); err != nil {
			s.log.Error("restart por memoria falhou", "instance", id, "err", err)
		}
	}()
}
