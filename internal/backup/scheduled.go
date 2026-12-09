package backup

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"
)

// RunScheduled executa os backups de backup_cron (padrao desligado) e a limpeza diaria de todas as
// instancias ate ctx acabar (spec §5.7, §5.9). Backups agendados de instancias rodando sao best_effort.
func (s *Service) RunScheduled(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 30 * time.Second
	}
	next := map[string]time.Time{}
	lastCleanup := time.Time{}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.paused.Load() || s.draining.Load() {
			continue
		}
		now := s.now()
		insts, err := s.Store.R.ListInstances(ctx)
		if err != nil {
			continue
		}
		for _, inst := range insts {
			if inst.BackupCron == nil || *inst.BackupCron == "" {
				delete(next, inst.ID)
				continue
			}
			sched, err := cron.ParseStandard(*inst.BackupCron)
			if err != nil {
				continue
			}
			n, ok := next[inst.ID]
			if !ok {
				next[inst.ID] = sched.Next(now)
				continue
			}
			if now.Before(n) {
				continue
			}
			next[inst.ID] = sched.Next(now)
			if _, err := s.Create(ctx, inst.ID, KindScheduled, "", true, "system"); err != nil {
				s.log().Error("ALERTA backup_failed: backup agendado falhou", "alert", "backup_failed", "instance", inst.ID, "err", err)
			}
		}
		if now.Sub(lastCleanup) >= 24*time.Hour {
			lastCleanup = now
			for _, inst := range insts {
				if res, err := s.Cleanup(ctx, inst.ID, Categories{}, false); err == nil && len(res.Items) > 0 {
					s.log().Info("limpeza diaria", "instance", inst.ID, "removidos", len(res.Items), "liberado", res.Freed)
				}
			}
		}
	}
}
