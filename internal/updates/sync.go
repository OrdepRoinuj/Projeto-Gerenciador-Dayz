package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

// ModCheck e o estado de um mod para "ord mod check" (spec §6.3).
type ModCheck struct {
	WorkshopID    string `json:"workshop_id"`
	Name          string `json:"name"`
	RemoteStatus  string `json:"remote_status"`  // ok, removed, private, error
	RemoteUpdated int64  `json:"remote_updated"` // epoch s no Workshop
	LatestLocal   string `json:"latest_local,omitempty"`
	// Download: o Workshop tem versao mais nova que a mais recente do deposito.
	Download bool `json:"download"`
	// So com instancia:
	Active     string `json:"active,omitempty"`
	Pinned     string `json:"pinned,omitempty"`
	AutoUpdate bool   `json:"auto_update"`
	// Apply: ha versao mais nova no deposito do que a ativa; entra no proximo boot.
	Apply bool `json:"apply"`
}

// remote consulta o Workshop em lotes de 100 e grava remote_status/remote_updated_at. Nao baixa nada.
func (s *Service) remote(ctx context.Context, ids []string) (map[string]workshop.Item, map[string]string, error) {
	items := map[string]workshop.Item{}
	status := map[string]string{}
	for start := 0; start < len(ids); start += 100 {
		batch := ids[start:min(start+100, len(ids))]
		got, err := s.Workshop.Details(ctx, batch)
		if err != nil {
			return nil, nil, err
		}
		now := s.now().UnixMilli()
		for _, id := range batch {
			it, ok := got[id]
			st := "error"
			if ok {
				st = it.RemoteStatus()
				items[id] = it
			}
			status[id] = st
			if err := s.Store.W.UpdateRemoteState(ctx, dbq.UpdateRemoteStateParams{UpdatedMs: it.TimeUpdated * 1000,
				Status: st, CheckedAt: &now, WorkshopID: id}); err != nil {
				return nil, nil, err
			}
		}
	}
	return items, status, nil
}

// newerRemote informa se o Workshop tem versao mais nova que a mais recente do deposito.
func (s *Service) newerRemote(ctx context.Context, id string, it workshop.Item) (latest string, newer bool) {
	latest, err := s.Store.R.LatestReadyVersion(ctx, id)
	if err != nil {
		return "", true // nenhuma versao pronta ainda
	}
	cur, _ := strconv.ParseInt(latest, 10, 64)
	return latest, it.TimeUpdated > cur
}

// Check consulta o Workshop sem baixar (spec §6.3 "mod check"). Sem slug, todos os mods do
// Workshop em uso; com slug, os mods habilitados da instancia, com versao ativa e pendencias.
func (s *Service) Check(ctx context.Context, slug string) ([]ModCheck, error) {
	s.init()
	type row struct {
		id     string
		active *string
		pinned *string
		auto   bool
	}
	var rows []row
	if slug == "" {
		ids, err := s.Store.R.ListLinkedSteamMods(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			rows = append(rows, row{id: id})
		}
	} else {
		if _, err := s.Store.R.GetInstance(ctx, slug); err != nil {
			return nil, cli.Codef(cli.ExitUsage, "instancia %s nao existe", slug)
		}
		mods, err := s.Store.R.ListEnabledMods(ctx, slug)
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			mod, err := s.Store.R.GetMod(ctx, m.WorkshopID)
			if err != nil || mod.Source != "steam" {
				continue // mods locais nao estao no Workshop
			}
			rows = append(rows, row{id: m.WorkshopID, active: m.ActiveVersion, pinned: m.PinnedVersion, auto: m.AutoUpdate == 1})
		}
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.id)
	}
	items, status, err := s.remote(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ModCheck, 0, len(rows))
	for _, r := range rows {
		it := items[r.id]
		c := ModCheck{WorkshopID: r.id, Name: it.Title, RemoteStatus: status[r.id], RemoteUpdated: it.TimeUpdated, AutoUpdate: r.auto}
		if mod, err := s.Store.R.GetMod(ctx, r.id); err == nil && mod.Name != "" {
			c.Name = mod.Name
		}
		latest, newer := s.newerRemote(ctx, r.id, it)
		c.LatestLocal = latest
		c.Download = c.RemoteStatus == "ok" && newer
		if r.active != nil {
			c.Active = *r.active
		}
		if r.pinned != nil {
			c.Pinned = *r.pinned
		}
		c.Apply = slug != "" && r.auto && r.pinned == nil && latest != "" && c.Active != latest
		out = append(out, c)
	}
	return out, nil
}

// SyncResult e a resposta de "ord mod sync".
type SyncResult struct {
	Downloads map[string]string `json:"downloads"` // mod -> job download_mod
	Apply     []string          `json:"apply"`     // mods que mudam de versao no restart
	Skipped   map[string]string `json:"skipped"`   // mod -> motivo (fixado, auto_update desligado, removido...)
	Restart   bool              `json:"restart"`   // a instancia roda: restart seguro quando os downloads terminarem
	Message   string            `json:"message"`
	Immediate bool              `json:"immediate"`
}

// Sync baixa as versoes novas dos mods da instancia e aplica com restart seguro (spec §6.3 "mod
// sync"). Vale para os mesmos mods que o boot avanca: auto_update ligado e sem pin; os demais saem
// em Skipped com o motivo. Sem --immediate o restart usa os avisos da instancia; com ele, so
// #lock e #shutdown. Instancia parada: as versoes entram no proximo boot.
func (s *Service) Sync(ctx context.Context, id string, immediate bool, by string) (SyncResult, error) {
	if s.draining.Load() {
		return SyncResult{}, cli.Codef(cli.ExitConflict, "updates: daemon em modo de drenagem (PRESHUTDOWN)")
	}
	s.init()
	inst, err := s.Store.R.GetInstance(ctx, id)
	if err != nil {
		return SyncResult{}, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id)
	}
	checks, err := s.Check(ctx, id)
	if err != nil {
		return SyncResult{}, err
	}
	res := SyncResult{Downloads: map[string]string{}, Skipped: map[string]string{}, Immediate: immediate}
	for _, c := range checks {
		switch {
		case c.Pinned != "":
			if c.Download || c.Apply {
				res.Skipped[c.WorkshopID] = "fixado na versao " + c.Pinned + " (ord mod unpin para atualizar)"
			}
			continue
		case !c.AutoUpdate:
			if c.Download || c.LatestLocal != c.Active {
				res.Skipped[c.WorkshopID] = "auto_update desligado (fixe a versao com ord mod pin --version)"
			}
			continue
		case c.RemoteStatus != "ok":
			res.Skipped[c.WorkshopID] = "Workshop: " + c.RemoteStatus + " (a versao local continua em uso)"
		}
		if c.Download {
			jid, err := s.Mods.EnqueueDownload(ctx, c.WorkshopID, by)
			if err != nil {
				return res, err
			}
			res.Downloads[c.WorkshopID] = jid
			res.Apply = append(res.Apply, c.WorkshopID)
		} else if c.Apply {
			res.Apply = append(res.Apply, c.WorkshopID)
		}
	}
	running := inst.Status == supervisor.StatusRunning
	switch {
	case len(res.Apply) == 0:
		res.Message = "os mods ja estao na versao mais recente"
		return res, nil
	case !running:
		res.Message = "instancia parada: as versoes novas entram no proximo boot"
		return res, nil
	}
	res.Restart = true
	res.Message = "restart seguro assim que os downloads terminarem"
	var warn []int
	if !immediate {
		_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	}
	jobIDs := make([]string, 0, len(res.Downloads))
	for _, j := range res.Downloads {
		jobIDs = append(jobIDs, j)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		bctx := s.baseCtx(ctx)
		if failed := s.waitJobs(bctx, jobIDs); len(failed) > 0 {
			s.log().Error("ALERTA mod_sync_download_failed: aplicando so o que baixou", "alert", "mod_sync_download_failed", "instance", id, "jobs", failed)
		}
		cur, err := s.Store.R.GetInstance(bctx, id)
		if err != nil || cur.Status != supervisor.StatusRunning {
			return // parou enquanto baixava: o proximo boot pega as versoes novas
		}
		p, err := s.PendingFor(bctx, cur)
		if err != nil || len(p.Mods) == 0 {
			return
		}
		p.Server = false // o sync e so de mods; o servidor segue o update_mode
		s.applyWith(bctx, cur, p, "manual_sync", warn, by)
	}()
	return res, nil
}

// baseCtx e o contexto do Run (para o trabalho continuar depois da requisicao HTTP); sem Run (testes),
// o da chamada sem o cancelamento.
func (s *Service) baseCtx(ctx context.Context) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runCtx != nil {
		return s.runCtx
	}
	return context.WithoutCancel(ctx)
}

// waitJobs espera os jobs terminarem e devolve os que nao concluiram.
func (s *Service) waitJobs(ctx context.Context, ids []string) []string {
	dctx, stopDrain := s.withDrain(ctx)
	defer stopDrain()
	var failed []string
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	pending := append([]string(nil), ids...)
	for len(pending) > 0 {
		next := pending[:0]
		for _, id := range pending {
			j, err := s.Store.R.GetJob(dctx, id)
			switch {
			case err != nil && !errors.Is(err, context.Canceled):
				failed = append(failed, id)
			case err == nil && jobs.Terminal(j.Status):
				if j.Status != jobs.StatusCompleted {
					failed = append(failed, id)
				}
			default:
				next = append(next, id)
			}
		}
		pending = next
		if len(pending) == 0 {
			break
		}
		select {
		case <-dctx.Done():
			return append(failed, pending...)
		case <-t.C:
		}
	}
	return failed
}

// String resume o resultado para logs.
func (r SyncResult) String() string {
	return fmt.Sprintf("downloads=%d apply=%d skipped=%d restart=%v", len(r.Downloads), len(r.Apply), len(r.Skipped), r.Restart)
}
