// Package mods gerencia os mods das instancias: adicao, ordem, pin, mods locais, download pelo
// SteamCMD e publicacao no deposito (spec §4.3, §4.5, §5.1).
package mods

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

// LocalPrefix identifica mods locais (mods.workshop_id = 'local_<slug>').
const LocalPrefix = "local_"

var localSlugRe = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)

// InstanceLocker da acesso exclusivo a uma instancia parada (supervisor.WithStopped),
// impedindo corrida entre reparo de mod (SetActiveVersion + Relink) e boot() concorrente (M2).
type InstanceLocker interface {
	WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error
}

// Manager reune as operacoes de mods.
type Manager struct {
	Cfg      *config.Config
	Store    *store.Store
	Policies *store.OperationalPolicies // opcional: leitura dinamica de depot_keep_versions
	Queue    *jobs.Queue
	Runner   *steamcmd.Runner
	Workshop *workshop.Client
	Sup      InstanceLocker                                                           // opcional: trava de instancia parada (WithStopped) para reparos seguros (M2)
	Relink   func(ctx context.Context, instanceID string) (depot.RelinkResult, error) // opcional: relink pos-reparo em instancias paradas (chamado sob Sup.WithStopped)
	Log      *slog.Logger
	Now      func() time.Time

	renameFn      func(oldpath, newpath string) error // opcional em testes (GC)
	beforeGCClaim func(workshopID, version string)    // opcional em testes para simular corrida
}

func (m *Manager) rename(oldpath, newpath string) error {
	if m.renameFn != nil {
		return m.renameFn(oldpath, newpath)
	}
	return os.Rename(oldpath, newpath)
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) log() *slog.Logger {
	if m.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Log.With("component", "mods")
}

func usage(format string, a ...any) error { return cli.Codef(cli.ExitUsage, format, a...) }

func checkType(t string) error {
	if t != "mod" && t != "servermod" {
		return usage("--type precisa ser mod ou servermod")
	}
	return nil
}

// AddRequest adiciona um mod do Workshop (ID ou link) ou um mod local ja importado ("local_<slug>").
type AddRequest struct {
	Instance    string `json:"-"`
	Ref         string `json:"ref"`
	Type        string `json:"type"`
	Order       int    `json:"order,omitempty"` // 0 = no fim
	Keys        *bool  `json:"keys,omitempty"`  // nil = padrao (mod: sim, servermod: nao)
	RequestedBy string `json:"-"`
}

// AddResult descreve o mod adicionado.
type AddResult struct {
	WorkshopID    string  `json:"workshop_id"`
	Name          string  `json:"name"`
	ActiveVersion *string `json:"active_version"`
	JobID         string  `json:"job_id,omitempty"` // download enfileirado, se ainda nao havia versao
}

type downloadPayload struct {
	WorkshopID string `json:"workshop_id"`
	Repair     bool   `json:"repair,omitempty"`
}

// Add vincula o mod a instancia. Para mods Steam consulta a Web API (nome, existencia) e,
// sem versao baixada, enfileira download_mod. A troca vale no proximo boot (spec §4.3).
func (m *Manager) Add(ctx context.Context, req AddRequest) (AddResult, error) {
	if err := checkType(req.Type); err != nil {
		return AddResult{}, err
	}
	if _, err := m.Store.R.GetInstance(ctx, req.Instance); err != nil {
		return AddResult{}, usage("instancia %s nao existe", req.Instance)
	}
	var id, name string
	if strings.HasPrefix(req.Ref, LocalPrefix) {
		mod, err := m.Store.R.GetMod(ctx, req.Ref)
		if err != nil {
			return AddResult{}, cli.Codef(cli.ExitPrecondition, "mod local %s nao foi importado (ord mod import-local)", req.Ref)
		}
		id, name = mod.WorkshopID, mod.Name
	} else {
		wid, err := workshop.ParseID(req.Ref)
		if err != nil {
			return AddResult{}, usage("%v", err)
		}
		items, err := m.Workshop.Details(ctx, []string{wid})
		if err != nil {
			return AddResult{}, cli.WithCode(cli.ExitSteamCMD, err)
		}
		it, ok := items[wid]
		if !ok || it.RemoteStatus() != "ok" {
			return AddResult{}, usage("item %s do Workshop indisponivel (%s)", wid, it.RemoteStatus())
		}
		if it.AppID != 0 && it.AppID != workshop.AppDayZ {
			return AddResult{}, usage("item %s nao e do DayZ (app %d)", wid, it.AppID)
		}
		now := m.now().UnixMilli()
		if err := m.Store.W.UpsertSteamMod(ctx, dbq.UpsertSteamModParams{WorkshopID: wid, Name: it.Title,
			RemoteUpdatedAt: it.TimeUpdated * 1000, RemoteStatus: "ok", LastCheckedAt: &now}); err != nil {
			return AddResult{}, err
		}
		id, name = wid, it.Title
	}

	copyKeys := int64(0)
	if req.Type == "mod" {
		copyKeys = 1
	}
	if req.Keys != nil {
		copyKeys = 0
		if *req.Keys {
			copyKeys = 1
		}
	}
	var active *string
	if v, err := m.Store.R.LatestReadyVersion(ctx, id); err == nil {
		active = &v
	}
	err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		order := int64(req.Order)
		if order <= 0 {
			n, err := q.NextLoadOrder(ctx, dbq.NextLoadOrderParams{InstanceID: req.Instance, ModType: req.Type})
			if err != nil {
				return err
			}
			order = n
		}
		err := q.InsertInstanceMod(ctx, dbq.InsertInstanceModParams{InstanceID: req.Instance, WorkshopID: id, ModType: req.Type,
			LoadOrder: order, CopyKeys: copyKeys, ActiveVersion: active})
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			if strings.Contains(err.Error(), "load_order") {
				return cli.Codef(cli.ExitConflict, "ja existe um %s na posicao %d; use ord mod reorder", req.Type, order)
			}
			return cli.Codef(cli.ExitConflict, "o mod %s ja esta na instancia %s", id, req.Instance)
		}
		if err != nil {
			return err
		}
		return q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: m.now().UnixMilli(), ID: req.Instance})
	})
	if err != nil {
		return AddResult{}, err
	}
	res := AddResult{WorkshopID: id, Name: name, ActiveVersion: active}
	if active == nil && !strings.HasPrefix(id, LocalPrefix) {
		jobID, err := m.EnqueueDownload(ctx, id, req.RequestedBy)
		if err != nil {
			return res, err
		}
		res.JobID = jobID
	}
	return res, nil
}

// UpdateResult descreve o enfileiramento de atualizacao de um mod no deposito.
type UpdateResult struct {
	WorkshopID   string `json:"workshop_id"`
	Name         string `json:"name,omitempty"`
	JobID        string `json:"job_id"`
	Deduplicated bool   `json:"deduplicated"`
}

// PendingUpdatesResult descreve a atualizacao em lote de mods pendentes no deposito.
type PendingUpdatesResult struct {
	Enqueued     []UpdateResult    `json:"enqueued"`
	Deduplicated []UpdateResult    `json:"deduplicated"`
	Skipped      map[string]string `json:"skipped"`
}

// RepairResult descreve o enfileiramento de reparo (validate + republicacao segura) de um mod.
type RepairResult struct {
	WorkshopID   string `json:"workshop_id"`
	Name         string `json:"name,omitempty"`
	JobID        string `json:"job_id"`
	Deduplicated bool   `json:"deduplicated"`
	Promoted     bool   `json:"promoted,omitempty"`
}

// EnqueueDownload enfileira download_mod, reaproveitando um download ja pendente do mesmo item.
func (m *Manager) EnqueueDownload(ctx context.Context, workshopID, requestedBy string) (string, error) {
	id, _, err := m.enqueueDownload(ctx, workshopID, requestedBy)
	return id, err
}

func (m *Manager) enqueueDownload(ctx context.Context, workshopID, requestedBy string) (string, bool, error) {
	if id, err := m.Store.R.PendingModDownloadByWorkshopID(ctx, workshopID); err == nil {
		return id, true, nil
	}
	id, err := m.Queue.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: downloadPayload{WorkshopID: workshopID}, RequestedBy: requestedBy})
	return id, false, err
}

// EnqueueUpdate enfileira download_mod para atualizar um mod Steam no deposito sem reiniciar instancias.
func (m *Manager) EnqueueUpdate(ctx context.Context, workshopID, requestedBy string) (UpdateResult, error) {
	workshopID = strings.TrimSpace(workshopID)
	if workshopID == "" {
		return UpdateResult{}, usage("workshop_id obrigatorio")
	}
	mod, err := m.Store.R.GetMod(ctx, workshopID)
	if err != nil {
		if IsNotFound(err) {
			return UpdateResult{}, usage("mod %s nao esta cadastrado no deposito", workshopID)
		}
		return UpdateResult{}, err
	}
	if mod.Source != "steam" {
		return UpdateResult{}, usage("mod %s e local e nao pode ser atualizado via Workshop", workshopID)
	}
	if mod.RemoteStatus == "removed" || mod.RemoteStatus == "private" {
		return UpdateResult{}, cli.Codef(cli.ExitPrecondition, "mod %s indisponivel no Workshop (%s)", workshopID, mod.RemoteStatus)
	}
	jobID, dedup, err := m.enqueueDownload(ctx, mod.WorkshopID, requestedBy)
	if err != nil {
		return UpdateResult{}, err
	}
	return UpdateResult{WorkshopID: mod.WorkshopID, Name: mod.Name, JobID: jobID, Deduplicated: dedup}, nil
}

// EnqueuePendingUpdates enfileira download_mod para todos os mods Steam com atualizacao pendente no deposito.
func (m *Manager) EnqueuePendingUpdates(ctx context.Context, requestedBy string) (PendingUpdatesResult, error) {
	res := PendingUpdatesResult{
		Enqueued:     []UpdateResult{},
		Deduplicated: []UpdateResult{},
		Skipped:      map[string]string{},
	}
	all, err := m.Store.R.ListSteamMods(ctx)
	if err != nil {
		return res, err
	}
	for _, mod := range all {
		if mod.RemoteStatus != "ok" {
			res.Skipped[mod.WorkshopID] = "workshop_" + mod.RemoteStatus
			continue
		}
		pending := false
		latest, err := m.Store.R.LatestReadyVersion(ctx, mod.WorkshopID)
		if err != nil {
			pending = true
		} else if mod.RemoteUpdatedAt > 0 {
			cur, perr := strconv.ParseInt(latest, 10, 64)
			if perr != nil || (mod.RemoteUpdatedAt/1000) > cur {
				pending = true
			}
		}
		if !pending {
			continue
		}
		jobID, dedup, err := m.enqueueDownload(ctx, mod.WorkshopID, requestedBy)
		if err != nil {
			return res, err
		}
		item := UpdateResult{WorkshopID: mod.WorkshopID, Name: mod.Name, JobID: jobID, Deduplicated: dedup}
		if dedup {
			res.Deduplicated = append(res.Deduplicated, item)
		} else {
			res.Enqueued = append(res.Enqueued, item)
		}
	}
	return res, nil
}

// EnqueueRepair enfileira um job download_mod com repair=true (revalidacao SteamCMD + republicacao segura
// + relink apenas em instancias paradas). Se ja houver job queued para o mesmo mod, promove-o para repair.
func (m *Manager) EnqueueRepair(ctx context.Context, workshopID, requestedBy string) (RepairResult, error) {
	workshopID = strings.TrimSpace(workshopID)
	if workshopID == "" {
		return RepairResult{}, usage("workshop_id obrigatorio")
	}
	mod, err := m.Store.R.GetMod(ctx, workshopID)
	if err != nil {
		if IsNotFound(err) {
			return RepairResult{}, usage("mod %s nao esta cadastrado no deposito", workshopID)
		}
		return RepairResult{}, err
	}
	if mod.Source != "steam" {
		return RepairResult{}, usage("mod %s e local e nao pode ser reparado via SteamCMD", workshopID)
	}
	if mod.RemoteStatus == "removed" || mod.RemoteStatus == "private" {
		return RepairResult{}, cli.Codef(cli.ExitPrecondition, "mod %s indisponivel no Workshop (%s)", workshopID, mod.RemoteStatus)
	}

	if existing, err := m.Store.R.PendingModDownloadJobByWorkshopID(ctx, mod.WorkshopID); err == nil {
		var pl downloadPayload
		_ = json.Unmarshal([]byte(existing.PayloadJson), &pl)
		if pl.Repair {
			return RepairResult{WorkshopID: mod.WorkshopID, Name: mod.Name, JobID: existing.ID, Deduplicated: true}, nil
		}
		if existing.Status == jobs.StatusQueued {
			promotedPayload, _ := json.Marshal(downloadPayload{WorkshopID: mod.WorkshopID, Repair: true})
			n, perr := m.Store.W.PromoteModDownloadToRepair(ctx, dbq.PromoteModDownloadToRepairParams{
				PayloadJson: string(promotedPayload),
				ID:          existing.ID,
			})
			if perr != nil {
				return RepairResult{}, perr
			}
			if n > 0 {
				return RepairResult{WorkshopID: mod.WorkshopID, Name: mod.Name, JobID: existing.ID, Deduplicated: true, Promoted: true}, nil
			}
		}
		return RepairResult{}, cli.Codef(cli.ExitConflict, "ja existe um download em andamento para o mod %s (job %s); aguarde concluir para reparar", mod.WorkshopID, existing.ID)
	}

	jobID, err := m.Queue.Add(ctx, jobs.Enqueue{
		JobType:     "download_mod",
		Payload:     downloadPayload{WorkshopID: mod.WorkshopID, Repair: true},
		RequestedBy: requestedBy,
	})
	if err != nil {
		return RepairResult{}, err
	}
	return RepairResult{WorkshopID: mod.WorkshopID, Name: mod.Name, JobID: jobID, Deduplicated: false}, nil
}

// Remove desvincula o mod. As versoes ficam no deposito ate o GC.
func (m *Manager) Remove(ctx context.Context, instance, workshopID string) error {
	return m.Store.InTx(ctx, func(q *dbq.Queries) error {
		n, err := q.DeleteInstanceMod(ctx, dbq.DeleteInstanceModParams{InstanceID: instance, WorkshopID: workshopID})
		if err != nil {
			return err
		}
		if n == 0 {
			return usage("o mod %s nao esta na instancia %s", workshopID, instance)
		}
		return q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: m.now().UnixMilli(), ID: instance})
	})
}

// InstanceModInput descreve o estado desejado de um mod na instancia em PUT /v1/instances/{id}/mods.
type InstanceModInput struct {
	Ref           string  `json:"ref"`                      // workshop_id, URL do Workshop ou local_<slug>
	Type          string  `json:"type"`                     // "mod" | "servermod"
	Enabled       *bool   `json:"enabled,omitempty"`        // nil = true
	Keys          *bool   `json:"keys,omitempty"`           // nil = padrao (mod: true, servermod: false) para novos mods
	PinnedVersion *string `json:"pinned_version,omitempty"` // nil ou "" = sem pin
}

// ApplyInstanceModsRequest e o corpo de PUT /v1/instances/{id}/mods.
type ApplyInstanceModsRequest struct {
	Instance    string             `json:"-"`
	Mods        []InstanceModInput `json:"mods"`
	RequestedBy string             `json:"-"`
}

// ApplyInstanceModsDownload descreve um download enfileirado apos aplicar mudancas de mods.
type ApplyInstanceModsDownload struct {
	WorkshopID   string `json:"workshop_id"`
	JobID        string `json:"job_id"`
	Deduplicated bool   `json:"deduplicated"`
}

// ApplyInstanceModsResult resume a aplicacao atomica da lista de mods da instancia.
type ApplyInstanceModsResult struct {
	Added                int                         `json:"added"`
	Removed              int                         `json:"removed"`
	Updated              int                         `json:"updated"`
	Downloads            []ApplyInstanceModsDownload `json:"downloads"`
	ConfigPendingRestart bool                        `json:"config_pending_restart"`
}

// ApplyInstanceMods aplica atomicamente a lista completa de mods de uma instancia (adicoes,
// remocoes, ordem de carga por tipo em 2 fases, enabled e pinned_version). Consulta a Steam Web API
// fora da transacao SQLite e enfileira downloads apenas para novos mods sem versao no deposito,
// sem encerrar nem reiniciar processos DayZServer_x64.exe ativos (ADR-03).
func (m *Manager) ApplyInstanceMods(ctx context.Context, req ApplyInstanceModsRequest) (ApplyInstanceModsResult, error) {
	res := ApplyInstanceModsResult{Downloads: []ApplyInstanceModsDownload{}}
	inst, err := m.Store.R.GetInstance(ctx, req.Instance)
	if err != nil {
		return res, usage("instancia %s nao existe", req.Instance)
	}
	existingRows, err := m.Store.R.ListInstanceMods(ctx, req.Instance)
	if err != nil {
		return res, err
	}
	existingByID := make(map[string]dbq.ListInstanceModsRow, len(existingRows))
	for _, r := range existingRows {
		existingByID[r.WorkshopID] = r
	}

	type resolvedItem struct {
		workshopID    string
		modType       string
		loadOrder     int64
		enabled       int64
		copyKeys      int64
		pinnedVersion *string
		isNew         bool
	}
	desired := make([]resolvedItem, 0, len(req.Mods))
	desiredByID := make(map[string]bool, len(req.Mods))
	toResolveSteam := make([]string, 0)
	orderByType := map[string]int64{"mod": 0, "servermod": 0}

	for _, item := range req.Mods {
		if err := checkType(item.Type); err != nil {
			return res, err
		}
		ref := strings.TrimSpace(item.Ref)
		if ref == "" {
			return res, usage("ref do mod e obrigatorio")
		}
		var wid string
		if strings.HasPrefix(ref, LocalPrefix) {
			if _, err := m.Store.R.GetMod(ctx, ref); err != nil {
				return res, cli.Codef(cli.ExitPrecondition, "mod local %s nao foi importado (ord mod import-local)", ref)
			}
			wid = ref
		} else {
			parsed, err := workshop.ParseID(ref)
			if err != nil {
				return res, usage("%v", err)
			}
			wid = parsed
			if _, ok := existingByID[wid]; !ok {
				if _, err := m.Store.R.GetMod(ctx, wid); err != nil {
					toResolveSteam = append(toResolveSteam, wid)
				}
			}
		}
		if desiredByID[wid] {
			return res, usage("mod %s repetido na lista", wid)
		}
		desiredByID[wid] = true

		enabled := int64(1)
		if item.Enabled != nil && !*item.Enabled {
			enabled = 0
		}
		copyKeys := int64(0)
		if item.Type == "mod" {
			copyKeys = 1
		}
		if item.Keys != nil {
			copyKeys = 0
			if *item.Keys {
				copyKeys = 1
			}
		}
		var pinned *string
		if item.PinnedVersion != nil {
			v := strings.TrimSpace(*item.PinnedVersion)
			if v != "" {
				mv, err := m.Store.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: wid, Version: v})
				if err != nil {
					return res, cli.Codef(cli.ExitPrecondition, "a versao %s de %s nao existe no deposito", v, wid)
				}
				if mv.Status != "ready" {
					return res, cli.Codef(cli.ExitPrecondition, "a versao %s de %s esta marcada para remocao (%s) e nao pode ser fixada", v, wid, mv.Status)
				}
				pinned = &v
			}
		}

		orderByType[item.Type]++
		_, existed := existingByID[wid]
		desired = append(desired, resolvedItem{
			workshopID:    wid,
			modType:       item.Type,
			loadOrder:     orderByType[item.Type],
			enabled:       enabled,
			copyKeys:      copyKeys,
			pinnedVersion: pinned,
			isNew:         !existed,
		})
	}

	// Resolve metadados na Steam Web API FORA da transacao SQLite.
	var steamResolved map[string]workshop.Item
	if len(toResolveSteam) > 0 {
		items, err := m.Workshop.Details(ctx, toResolveSteam)
		if err != nil {
			return res, cli.WithCode(cli.ExitSteamCMD, err)
		}
		for _, wid := range toResolveSteam {
			it, ok := items[wid]
			if !ok || it.RemoteStatus() != "ok" {
				return res, usage("item %s do Workshop indisponivel (%s)", wid, it.RemoteStatus())
			}
			if it.AppID != 0 && it.AppID != workshop.AppDayZ {
				return res, usage("item %s nao e do DayZ (app %d)", wid, it.AppID)
			}
		}
		steamResolved = items
	}

	// Calcula contagens de mudancas reais antes da transacao.
	toRemove := make([]string, 0)
	for wid := range existingByID {
		if !desiredByID[wid] {
			toRemove = append(toRemove, wid)
		}
	}
	res.Removed = len(toRemove)
	for _, d := range desired {
		if d.isNew {
			res.Added++
			continue
		}
		cur := existingByID[d.workshopID]
		if cur.ModType != d.modType || cur.LoadOrder != d.loadOrder || cur.Enabled != d.enabled || !sameOptString(cur.PinnedVersion, d.pinnedVersion) {
			res.Updated++
		}
	}

	changed := res.Added > 0 || res.Removed > 0 || res.Updated > 0
	var needDownload []string
	if changed {
		now := m.now().UnixMilli()
		err = m.Store.InTx(ctx, func(q *dbq.Queries) error {
			for _, wid := range toResolveSteam {
				it := steamResolved[wid]
				if err := q.UpsertSteamMod(ctx, dbq.UpsertSteamModParams{
					WorkshopID:      wid,
					Name:            it.Title,
					RemoteUpdatedAt: it.TimeUpdated * 1000,
					RemoteStatus:    "ok",
					LastCheckedAt:   &now,
				}); err != nil {
					return err
				}
			}
			for _, wid := range toRemove {
				if _, err := q.DeleteInstanceMod(ctx, dbq.DeleteInstanceModParams{InstanceID: req.Instance, WorkshopID: wid}); err != nil {
					return err
				}
			}
			// Duas fases para satisfazer UNIQUE(instance_id, mod_type, load_order) no SQLite.
			if err := q.NegateAllInstanceLoadOrders(ctx, req.Instance); err != nil {
				return err
			}
			for _, d := range desired {
				if d.pinnedVersion != nil {
					mv, verr := q.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: d.workshopID, Version: *d.pinnedVersion})
					if verr != nil {
						return cli.Codef(cli.ExitPrecondition, "a versao %s de %s nao existe no deposito", *d.pinnedVersion, d.workshopID)
					}
					if mv.Status != "ready" {
						return cli.Codef(cli.ExitPrecondition, "a versao %s de %s esta marcada para remocao (%s) e nao pode ser fixada", *d.pinnedVersion, d.workshopID, mv.Status)
					}
				}
				if !d.isNew {
					if _, err := q.UpdateInstanceModState(ctx, dbq.UpdateInstanceModStateParams{
						ModType:       d.modType,
						LoadOrder:     d.loadOrder,
						Enabled:       d.enabled,
						PinnedVersion: d.pinnedVersion,
						InstanceID:    req.Instance,
						WorkshopID:    d.workshopID,
					}); err != nil {
						return err
					}
					continue
				}
				var active *string
				if v, verr := q.LatestReadyVersion(ctx, d.workshopID); verr == nil {
					active = &v
				}
				if err := q.InsertInstanceModFull(ctx, dbq.InsertInstanceModFullParams{
					InstanceID:    req.Instance,
					WorkshopID:    d.workshopID,
					ModType:       d.modType,
					LoadOrder:     d.loadOrder,
					Enabled:       d.enabled,
					CopyKeys:      d.copyKeys,
					ActiveVersion: active,
					PinnedVersion: d.pinnedVersion,
				}); err != nil {
					return err
				}
				if active == nil && !strings.HasPrefix(d.workshopID, LocalPrefix) {
					needDownload = append(needDownload, d.workshopID)
				}
			}
			return q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: now, ID: req.Instance})
		})
		if err != nil {
			return res, err
		}
	}

	// Enfileira downloads FORA da transacao (respeitando deduplicacao).
	for _, wid := range needDownload {
		jobID, dedup, err := m.enqueueDownload(ctx, wid, req.RequestedBy)
		if err != nil {
			return res, err
		}
		res.Downloads = append(res.Downloads, ApplyInstanceModsDownload{
			WorkshopID:   wid,
			JobID:        jobID,
			Deduplicated: dedup,
		})
	}
	res.ConfigPendingRestart = !isStoppedStatus(inst.Status) && (changed || inst.ConfigPendingRestart == 1)
	return res, nil
}

func sameOptString(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// Reorder define a ordem completa de um tipo. Em duas fases, porque o SQLite verifica UNIQUE linha
// a linha e nao tem constraints adiaveis (spec §4.5, T-14).
func (m *Manager) Reorder(ctx context.Context, instance, modType string, ids []string) error {
	if err := checkType(modType); err != nil {
		return err
	}
	return m.Store.InTx(ctx, func(q *dbq.Queries) error {
		cur, err := q.ModsOfType(ctx, dbq.ModsOfTypeParams{InstanceID: instance, ModType: modType})
		if err != nil {
			return err
		}
		if len(cur) != len(ids) {
			return usage("--ids precisa listar todos os %d mods do tipo %s (recebidos %d)", len(cur), modType, len(ids))
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if seen[id] {
				return usage("mod %s repetido em --ids", id)
			}
			seen[id] = true
		}
		for _, c := range cur {
			if !seen[c] {
				return usage("--ids nao inclui o mod %s", c)
			}
		}
		if err := q.NegateLoadOrders(ctx, dbq.NegateLoadOrdersParams{InstanceID: instance, ModType: modType}); err != nil {
			return err
		}
		for i, id := range ids {
			if _, err := q.SetLoadOrder(ctx, dbq.SetLoadOrderParams{LoadOrder: int64(i + 1), InstanceID: instance, WorkshopID: id, ModType: modType}); err != nil {
				return err
			}
		}
		return q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: m.now().UnixMilli(), ID: instance})
	})
}

// Pin fixa uma versao (vazia = a ativa). Pin impede a atualizacao automatica daquele mod.
// Executa em transacao BEGIN IMMEDIATE para serializar com MarkVersionGCPendingIfUnused do GC e
// recusa versoes cujo status seja diferente de 'ready' (ex.: gc_pending — C11).
func (m *Manager) Pin(ctx context.Context, instance, workshopID, version string) (string, error) {
	var pinned string
	err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		im, err := q.GetInstanceMod(ctx, dbq.GetInstanceModParams{InstanceID: instance, WorkshopID: workshopID})
		if err != nil {
			return usage("o mod %s nao esta na instancia %s", workshopID, instance)
		}
		target := version
		if target == "" {
			if im.ActiveVersion == nil {
				return cli.Codef(cli.ExitPrecondition, "o mod %s ainda nao tem versao ativa", workshopID)
			}
			target = *im.ActiveVersion
		}
		mv, err := q.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: workshopID, Version: target})
		if err != nil {
			return cli.Codef(cli.ExitPrecondition, "a versao %s de %s nao existe no deposito", target, workshopID)
		}
		if mv.Status != "ready" {
			return cli.Codef(cli.ExitPrecondition, "a versao %s de %s esta marcada para remocao (%s) e nao pode ser fixada", target, workshopID, mv.Status)
		}
		if _, err := q.SetPinnedVersion(ctx, dbq.SetPinnedVersionParams{PinnedVersion: &target, InstanceID: instance, WorkshopID: workshopID}); err != nil {
			return err
		}
		if err := q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: m.now().UnixMilli(), ID: instance}); err != nil {
			return err
		}
		pinned = target
		return nil
	})
	return pinned, err
}

// Unpin libera o mod para a atualizacao automatica.
func (m *Manager) Unpin(ctx context.Context, instance, workshopID string) error {
	n, err := m.Store.W.SetPinnedVersion(ctx, dbq.SetPinnedVersionParams{PinnedVersion: nil, InstanceID: instance, WorkshopID: workshopID})
	if err != nil {
		return err
	}
	if n == 0 {
		return usage("o mod %s nao esta na instancia %s", workshopID, instance)
	}
	return nil
}

// Versions lista as versoes publicadas de um mod.
func (m *Manager) Versions(ctx context.Context, workshopID string) ([]dbq.ModVersion, error) {
	return m.Store.R.ListModVersions(ctx, workshopID)
}

// ImportLocal copia uma pasta dentro de <ORD_DATA_DIR>\imports\ para o deposito como
// local_<slug>/sha256-<hash> (spec §4.3). Reimportar com conteudo novo cria outra versao;
// a origem nunca e vinculada a uma instancia.
func (m *Manager) ImportLocal(ctx context.Context, slug, path, name string) (string, string, error) {
	if m.Cfg == nil || strings.TrimSpace(m.Cfg.DataDir) == "" {
		return "", "", usage("ORD_DATA_DIR nao configurado para importacao de mods locais")
	}
	importsRoot := filepath.Clean(filepath.Join(m.Cfg.DataDir, "imports"))
	return m.importLocal(ctx, importsRoot, slug, path, name, false)
}

// ImportLocalFromRoot copia uma pasta localizada estritamente dentro de allowedRoot (usado pela
// migracao Omega autenticada com MFA, cuja raiz de servidor ja foi validada contra traversal e
// reparse points). Mantem o bloqueio contra DataDir, InstancesDir e DepotDir.
func (m *Manager) ImportLocalFromRoot(ctx context.Context, allowedRoot, slug, path, name string) (string, string, error) {
	return m.importLocal(ctx, allowedRoot, slug, path, name, true)
}

func (m *Manager) importLocal(ctx context.Context, allowedRoot, slug, path, name string, blockDataDir bool) (string, string, error) {
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if !localSlugRe.MatchString(slug) {
		return "", "", usage("slug local %q invalido (use ^[a-z0-9_]{2,40}$)", slug)
	}
	cleanPath, err := m.validateLocalSourcePath(path, allowedRoot, blockDataDir)
	if err != nil {
		return "", "", err
	}
	id := LocalPrefix + slug
	version, err := depot.LocalVersion(cleanPath)
	if err != nil {
		if errors.Is(err, depot.ErrInvalidModSource) {
			return "", "", usage("%v", err)
		}
		return "", "", err
	}
	pub, err := depot.Publish(m.Cfg.DepotDir, id, version, cleanPath)
	if err != nil {
		if errors.Is(err, depot.ErrInvalidModSource) {
			return "", "", usage("%v", err)
		}
		return "", "", err
	}
	if name == "" {
		name = slug
	}
	if err := m.Store.W.UpsertLocalMod(ctx, dbq.UpsertLocalModParams{WorkshopID: id, Name: name, LocalSourcePath: &cleanPath}); err != nil {
		return "", "", err
	}
	if err := m.recordVersion(ctx, id, version, pub); err != nil {
		return "", "", err
	}
	return id, version, nil
}

func (m *Manager) validateLocalSourcePath(raw, allowedRoot string, blockDataDir bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", usage("caminho da pasta local e obrigatorio")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7F {
			return "", usage("caminho local contem caracteres invalidos")
		}
	}
	if strings.HasPrefix(raw, `\\.\`) || strings.HasPrefix(raw, `\\?\`) ||
		strings.HasPrefix(raw, "//./") || strings.HasPrefix(raw, "//?/") ||
		strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		return "", usage("caminhos de dispositivo ou UNC nao sao aceitos como origem de mod local")
	}
	// Bloqueia dois-pontos fora do prefixo de unidade Windows (ex.: ADS "C:\dir:stream" ou dispositivos).
	colonIdx := strings.IndexRune(raw, ':')
	if colonIdx != -1 {
		validDrive := runtime.GOOS == "windows" && colonIdx == 1 &&
			((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) &&
			!strings.ContainsRune(raw[2:], ':')
		if !validDrive {
			return "", usage("caminho local invalido")
		}
	}
	for _, seg := range splitPathSegments(raw) {
		if seg == ".." {
			return "", usage("caminho local nao pode conter segmentos '..'")
		}
		if isReservedWindowsDevice(seg) {
			return "", usage("caminho local contem nome de dispositivo reservado (%s)", seg)
		}
	}
	if !filepath.IsAbs(raw) {
		return "", usage("--path precisa ser absoluto")
	}
	clean := filepath.Clean(raw)
	allowedRoot = strings.TrimSpace(allowedRoot)
	if allowedRoot == "" || !filepath.IsAbs(allowedRoot) {
		return "", usage("raiz permitida para importacao de mod local e invalida")
	}
	cleanRoot := filepath.Clean(allowedRoot)
	if !isStrictlyWithinPath(cleanRoot, clean) {
		return "", usage("pasta de origem deve estar dentro de %s", cleanRoot)
	}
	if err := checkNoReparseInPath(clean); err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return "", usage("pasta raiz de importacao %s nao existe ou e inacessivel", cleanRoot)
	}
	realTarget, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", usage("pasta %s nao existe", clean)
	}
	if !isStrictlyWithinPath(realRoot, realTarget) {
		return "", usage("pasta de origem escapa da raiz permitida (%s)", cleanRoot)
	}
	if m.Cfg != nil {
		blockedDirs := []struct {
			label string
			dir   string
		}{
			{label: "InstancesDir", dir: m.Cfg.InstancesDir},
			{label: "DepotDir", dir: m.Cfg.DepotDir},
		}
		if blockDataDir {
			blockedDirs = append(blockedDirs, struct {
				label string
				dir   string
			}{label: "DataDir", dir: m.Cfg.DataDir})
		}
		for _, blocked := range blockedDirs {
			if isSameOrWithinPath(blocked.dir, clean) {
				return "", usage("pasta de origem nao pode estar dentro de %s (%s)", blocked.label, blocked.dir)
			}
		}
	}
	return clean, nil
}

func splitPathSegments(p string) []string {
	norm := strings.ReplaceAll(p, `\`, "/")
	parts := strings.Split(norm, "/")
	out := make([]string, 0, len(parts))
	for _, s := range parts {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func isReservedWindowsDevice(seg string) bool {
	base := strings.TrimRight(seg, ". ")
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func checkNoReparseInPath(clean string) error {
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol + string(filepath.Separator)
	parts := strings.Split(rest, string(filepath.Separator))
	var lastInfo os.FileInfo
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return usage("pasta %s nao existe", clean)
		}
		if fi.Mode()&os.ModeSymlink != 0 || depot.IsJunction(cur) {
			return usage("caminho local nao pode conter links simbolicos ou junctions: %s", cur)
		}
		lastInfo = fi
	}
	if lastInfo == nil {
		fi, err := os.Lstat(clean)
		if err != nil || !fi.IsDir() {
			return usage("pasta %s nao existe", clean)
		}
		return nil
	}
	if !lastInfo.IsDir() {
		return usage("pasta %s nao existe", clean)
	}
	return nil
}

func isSameOrWithinPath(base, target string) bool {
	base = strings.TrimSpace(base)
	if base == "" {
		return false
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = resolved
	}
	if resolved, err := filepath.EvalSymlinks(absTarget); err == nil {
		absTarget = resolved
	}
	absBase = filepath.Clean(absBase)
	absTarget = filepath.Clean(absTarget)
	if runtime.GOOS == "windows" {
		absBase = strings.ToLower(absBase)
		absTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func isStrictlyWithinPath(base, target string) bool {
	base = strings.TrimSpace(base)
	if base == "" {
		return false
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	absBase = filepath.Clean(absBase)
	absTarget = filepath.Clean(absTarget)
	if runtime.GOOS == "windows" {
		absBase = strings.ToLower(absBase)
		absTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	return rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (m *Manager) recordVersion(ctx context.Context, id, version string, pub depot.Published) error {
	keys, _ := json.Marshal(pub.BiKeys)
	return m.Store.W.InsertModVersion(ctx, dbq.InsertModVersionParams{WorkshopID: id, Version: version, Path: pub.Path,
		SizeBytes: pub.SizeBytes, ContentHash: pub.ContentHash, BikeysJson: string(keys), InstalledAt: m.now().UnixMilli()})
}

func (m *Manager) upsertVersion(ctx context.Context, id, version string, pub depot.Published) error {
	keys, _ := json.Marshal(pub.BiKeys)
	return m.Store.W.UpsertModVersion(ctx, dbq.UpsertModVersionParams{WorkshopID: id, Version: version, Path: pub.Path,
		SizeBytes: pub.SizeBytes, ContentHash: pub.ContentHash, BikeysJson: string(keys), InstalledAt: m.now().UnixMilli()})
}

func isStoppedStatus(status string) bool {
	return status == "stopped" || status == "crashed" || status == "crash_loop"
}

// ErrNoSteamUser indica que ORD_STEAM_USER nao foi configurado.
var ErrNoSteamUser = errors.New("ORD_STEAM_USER nao configurado: defina a conta Steam dona do DayZ e rode 'ord steam auth'")

// Download e o handler de download_mod: SteamCMD no cache, versao lida do .acf, copia para o deposito.
// Com repair=true, limpa o cache do item antes do validate, republica com seguranca sem tocar em
// versoes usadas por instancias ativas (ADR-03) e recria links apenas em instancias paradas.
func (m *Manager) Download(ctx context.Context, job dbq.Job, progress func(int)) error {
	var pl downloadPayload
	if err := json.Unmarshal([]byte(job.PayloadJson), &pl); err != nil || pl.WorkshopID == "" {
		return fmt.Errorf("payload de download invalido: %s", job.PayloadJson)
	}
	if m.Cfg.SteamUser == "" {
		return ErrNoSteamUser
	}
	cache := filepath.Join(m.Cfg.DepotDir, "cache")
	if err := os.MkdirAll(cache, 0o750); err != nil {
		return err
	}
	src := filepath.Join(cache, "steamapps", "workshop", "content", "221100", pl.WorkshopID)
	op := "download_mod"
	if pl.Repair {
		op = "repair_mod"
		// Remove copia antiga do cache do item para forcar download/validacao limpa pelo SteamCMD.
		_ = os.RemoveAll(src)
	}
	runCtx := steamcmd.WithRunMeta(ctx, steamcmd.RunMeta{JobID: job.ID, Operation: op})
	_, err := m.Runner.Run(runCtx, steamcmd.WorkshopDownloadArgs(cache, m.Cfg.SteamUser, pl.WorkshopID), func(l steamcmd.Line) {
		if l.Progress >= 0 {
			progress(int(l.Progress * 0.9))
		}
	})
	if err != nil {
		return err
	}

	items, err := readAppWorkshopACF(cache)
	if err != nil {
		return fmt.Errorf("download de %s concluido, mas %w", pl.WorkshopID, err)
	}
	return m.publishDownloadedMod(ctx, cache, pl, items, progress)
}

// DownloadBatch executa multiplos jobs download_mod em uma unica chamada/autenticacao do SteamCMD,
// publica imediatamente os itens integros e faz fallback individual apenas para itens que falharem
// (exceto em falhas fatais de sessao/espaco em disco ou cancelamento do contexto).
func (m *Manager) DownloadBatch(ctx context.Context, batch []jobs.BatchJob) error {
	if len(batch) == 0 {
		return nil
	}
	if m.Cfg.SteamUser == "" {
		for _, item := range batch {
			item.Finish(ErrNoSteamUser)
		}
		return ErrNoSteamUser
	}
	cache := filepath.Join(m.Cfg.DepotDir, "cache")
	if err := os.MkdirAll(cache, 0o750); err != nil {
		for _, item := range batch {
			item.Finish(err)
		}
		return err
	}

	type batchEntry struct {
		item jobs.BatchJob
		pl   downloadPayload
	}
	valid := make([]*batchEntry, 0, len(batch))
	workshopIDs := make([]string, 0, len(batch))
	jobIDByWorkshop := make(map[string]string, len(batch))
	entryByWorkshop := make(map[string]*batchEntry, len(batch))

	for _, item := range batch {
		var pl downloadPayload
		if err := json.Unmarshal([]byte(item.Job.PayloadJson), &pl); err != nil || pl.WorkshopID == "" {
			item.Finish(fmt.Errorf("payload de download invalido: %s", item.Job.PayloadJson))
			continue
		}
		if pl.Repair {
			src := filepath.Join(cache, "steamapps", "workshop", "content", "221100", pl.WorkshopID)
			_ = os.RemoveAll(src)
		}
		e := &batchEntry{item: item, pl: pl}
		valid = append(valid, e)
		workshopIDs = append(workshopIDs, pl.WorkshopID)
		jobIDByWorkshop[pl.WorkshopID] = item.Job.ID
		entryByWorkshop[pl.WorkshopID] = e
	}
	if len(valid) == 0 {
		return nil
	}
	if len(valid) == 1 {
		err := m.Download(ctx, valid[0].item.Job, valid[0].item.Progress)
		valid[0].item.Finish(err)
		return nil
	}

	runCtx := steamcmd.WithRunMeta(ctx, steamcmd.RunMeta{
		JobID:     valid[0].item.Job.ID,
		Operation: "download_mod_batch",
	})
	batchRes, runErr := m.Runner.RunWorkshopBatch(
		runCtx,
		steamcmd.WorkshopDownloadBatchArgs(cache, m.Cfg.SteamUser, workshopIDs),
		jobIDByWorkshop,
		func(workshopID string, pct float64) {
			if e, ok := entryByWorkshop[workshopID]; ok {
				e.item.Progress(int(pct * 0.9))
			}
		},
	)
	if ctx.Err() != nil {
		for _, e := range valid {
			e.item.Finish(ctx.Err())
		}
		return ctx.Err()
	}
	if batchRes.Fatal != nil && !batchRes.Fatal.Transient {
		for _, e := range valid {
			e.item.Finish(batchRes.Fatal)
		}
		return nil
	}
	if runErr != nil && batchRes.Fatal == nil {
		// Falha ao iniciar o processo do SteamCMD (ex.: binario ausente); sem sentido tentar N vezes.
		var se *steamcmd.Error
		if !errors.As(runErr, &se) {
			for _, e := range valid {
				e.item.Finish(runErr)
			}
			return nil
		}
	}

	acfItems, acfErr := readAppWorkshopACF(cache)
	var fallback []*batchEntry
	for _, e := range valid {
		if acfErr == nil && batchRes.Succeeded[e.pl.WorkshopID] {
			if err := m.publishDownloadedMod(ctx, cache, e.pl, acfItems, e.item.Progress); err == nil {
				e.item.Finish(nil)
				continue
			} else {
				m.log().Warn("publicacao pos-lote falhou; tentando fallback individual",
					"job", e.item.Job.ID, "workshop_id", e.pl.WorkshopID, "err", err)
			}
		}
		fallback = append(fallback, e)
	}

	for _, e := range fallback {
		if ctx.Err() != nil {
			e.item.Finish(ctx.Err())
			continue
		}
		m.log().Info("executando fallback individual de download_mod",
			"job", e.item.Job.ID, "workshop_id", e.pl.WorkshopID, "repair", e.pl.Repair)
		err := m.Download(ctx, e.item.Job, e.item.Progress)
		e.item.Finish(err)
	}
	return nil
}

func readAppWorkshopACF(cache string) (map[string]steamcmd.WorkshopItem, error) {
	// §4.3 passo 2: a versao e o timeupdated GRAVADO pelo SteamCMD, nao o da Web API.
	acf := filepath.Join(cache, "steamapps", "workshop", "appworkshop_221100.acf")
	f, err := os.Open(acf)
	if err != nil {
		return nil, fmt.Errorf("%s nao existe: %w", acf, err)
	}
	items, err := steamcmd.ParseAppWorkshop(f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (m *Manager) publishDownloadedMod(ctx context.Context, cache string, pl downloadPayload, items map[string]steamcmd.WorkshopItem, progress func(int)) error {
	it, ok := items[pl.WorkshopID]
	if !ok || it.TimeUpdated == "" {
		return fmt.Errorf("o .acf nao registra o item %s", pl.WorkshopID)
	}
	ts, err := strconv.ParseInt(it.TimeUpdated, 10, 64)
	if err != nil {
		return fmt.Errorf("timeupdated invalido no .acf: %q", it.TimeUpdated)
	}

	src := filepath.Join(cache, "steamapps", "workshop", "content", "221100", pl.WorkshopID)
	publishedVersion := it.TimeUpdated
	var pub depot.Published
	var linked []dbq.ListInstancesUsingModRow
	if pl.Repair {
		linked, err = m.Store.R.ListInstancesUsingMod(ctx, pl.WorkshopID)
		if err != nil {
			return err
		}
		inUseByActive := false
		for _, inst := range linked {
			if !isStoppedStatus(inst.Status) && inst.ActiveVersion != nil && *inst.ActiveVersion == it.TimeUpdated {
				inUseByActive = true
				break
			}
		}
		if inUseByActive {
			// ADR-03: nunca substituir pasta em uso por DayZServer_x64.exe ativo; cria versao imutavel de reparo.
			hash, herr := depot.TreeHash(src)
			if herr != nil {
				return herr
			}
			publishedVersion = fmt.Sprintf("%s-repair-%s", it.TimeUpdated, hash[:8])
			pub, err = depot.Publish(m.Cfg.DepotDir, pl.WorkshopID, publishedVersion, src)
		} else {
			pub, err = depot.PublishForce(m.Cfg.DepotDir, pl.WorkshopID, publishedVersion, src)
		}
		if err != nil {
			return err
		}
		if err := m.upsertVersion(ctx, pl.WorkshopID, publishedVersion, pub); err != nil {
			return err
		}
	} else {
		pub, err = depot.Publish(m.Cfg.DepotDir, pl.WorkshopID, publishedVersion, src)
		if err != nil {
			return err
		}
		if err := m.recordVersion(ctx, pl.WorkshopID, publishedVersion, pub); err != nil {
			return err
		}
	}
	if err := m.Store.W.BumpRemoteUpdated(ctx, dbq.BumpRemoteUpdatedParams{NewUpdatedAt: ts * 1000, WorkshopID: pl.WorkshopID}); err != nil {
		return err
	}
	if err := m.Store.W.ActivateFirstVersion(ctx, dbq.ActivateFirstVersionParams{ActiveVersion: &publishedVersion, WorkshopID: pl.WorkshopID}); err != nil {
		return err
	}

	if pl.Repair {
		relinked, deferred := 0, 0
		for _, inst := range linked {
			r, d := m.applyRepairToInstance(ctx, inst.InstanceID, pl.WorkshopID, it.TimeUpdated, publishedVersion)
			if r {
				relinked++
			}
			if d {
				deferred++
			}
		}
		m.log().Info("reparo de mod concluido", "workshop_id", pl.WorkshopID, "version", publishedVersion,
			"relinked_instances", relinked, "deferred_active_instances", deferred, "bikeys", len(pub.BiKeys))
	} else {
		m.log().Info("versao publicada no deposito", "workshop_id", pl.WorkshopID, "version", publishedVersion,
			"existed", pub.Existed, "bikeys", len(pub.BiKeys))
	}
	progress(100)
	return nil
}

// applyRepairToInstance atualiza active_version (quando aplicavel) e recria as junctions da instancia
// sob Sup.WithStopped para impedir corrida com boot() concorrente (ADR-03, M2).
func (m *Manager) applyRepairToInstance(ctx context.Context, instID, workshopID, rawVersion, publishedVersion string) (relinked bool, deferred bool) {
	applyLocked := func(cur dbq.Instance) error {
		if !isStoppedStatus(cur.Status) {
			deferred = true
			return nil
		}
		im, err := m.Store.R.GetInstanceMod(ctx, dbq.GetInstanceModParams{
			InstanceID: cur.ID,
			WorkshopID: workshopID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if publishedVersion != rawVersion && im.PinnedVersion == nil && (im.AutoUpdate == 1 || im.ActiveVersion == nil) {
			if serr := m.Store.W.SetActiveVersion(ctx, dbq.SetActiveVersionParams{
				ActiveVersion: &publishedVersion,
				InstanceID:    cur.ID,
				WorkshopID:    workshopID,
			}); serr != nil {
				m.log().Warn("falha ao apontar versao reparada para instancia parada", "instance", cur.ID, "workshop_id", workshopID, "err", serr)
			}
		}
		if m.Relink != nil && im.Enabled == 1 {
			if _, rerr := m.Relink(ctx, cur.ID); rerr != nil {
				m.log().Warn("relink pos-reparo falhou na instancia parada", "instance", cur.ID, "workshop_id", workshopID, "err", rerr)
			} else {
				relinked = true
			}
		}
		return nil
	}

	if m.Sup != nil {
		if err := m.Sup.WithStopped(ctx, instID, applyLocked); err != nil {
			deferred = true
			if cli.Code(err) != cli.ExitPrecondition {
				m.log().Warn("reparo de mod adiado: instancia indisponivel sob trava do supervisor",
					"instance", instID, "workshop_id", workshopID, "err", err)
			}
		}
		return relinked, deferred
	}

	cur, err := m.Store.R.GetInstance(ctx, instID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			m.log().Warn("falha ao revalidar instancia no reparo de mod", "instance", instID, "workshop_id", workshopID, "err", err)
		}
		return false, true
	}
	if err := applyLocked(cur); err != nil {
		m.log().Warn("falha ao aplicar reparo na instancia", "instance", instID, "workshop_id", workshopID, "err", err)
	}
	return relinked, deferred
}

// AuthResult e o resultado de um login interativo.
type AuthResult struct {
	OK        bool   `json:"ok"`
	NeedGuard bool   `json:"need_guard"`
	User      string `json:"user"` // conta usada (a de ORD_STEAM_USER quando a CLI nao informa)
}

// Auth faz login no SteamCMD para gravar a sessao em cache. A senha e o codigo nao sao guardados.
//
// So aceita a conta de ORD_STEAM_USER: e a que os downloads usam, e cada tentativa recusada conta
// para o bloqueio da Steam. Um usuario diferente (ex.: um texto de exemplo copiado de um guia) e
// recusado aqui, sem chegar a Steam (achado na validacao real, spec 15.6).
func (m *Manager) Auth(ctx context.Context, user, password, guardCode string) (AuthResult, error) {
	if m.Cfg.SteamUser == "" {
		return AuthResult{}, usage("%v", ErrNoSteamUser)
	}
	if user == "" {
		user = m.Cfg.SteamUser
	}
	if !strings.EqualFold(user, m.Cfg.SteamUser) {
		return AuthResult{}, usage("a conta configurada em ORD_STEAM_USER e %q; o login com %q nao seria usado pelos downloads (nada foi enviado a Steam)", m.Cfg.SteamUser, user)
	}
	if password == "" {
		return AuthResult{}, usage("a senha e obrigatoria")
	}
	// Sem retentativas: repetir login pode bloquear a conta. Usa a mesma trava da fila do SteamCMD
	// e envia senha/Steam Guard exclusivamente via stdin (nunca nos argumentos de processo).
	_, err := m.Runner.RunLogin(ctx, user, password, guardCode, nil)
	var se *steamcmd.Error
	switch {
	case err == nil:
		return AuthResult{OK: true, User: user}, nil
	case errors.As(err, &se) && se.Code == steamcmd.FailSteamGuard:
		return AuthResult{NeedGuard: true, User: user}, nil
	case errors.As(err, &se) && (se.Code == steamcmd.FailLogin || se.Code == steamcmd.FailAuthRequired):
		return AuthResult{}, cli.Codef(cli.ExitAuth, "login Steam recusado (%s)", se.Code)
	default:
		return AuthResult{}, cli.WithCode(cli.ExitSteamCMD, err)
	}
}

// IsNotFound ajuda a API a distinguir "nao encontrado".
func IsNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// CollectionItem e um item de uma colecao do Workshop.
type CollectionItem struct {
	WorkshopID string `json:"workshop_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
}

// Collection expande uma colecao (spec §4.3) para confirmacao antes de adicionar.
// ok=false quando a referencia e um item comum.
func (m *Manager) Collection(ctx context.Context, ref string) ([]CollectionItem, bool, error) {
	id, err := workshop.ParseID(ref)
	if err != nil {
		return nil, false, usage("%v", err)
	}
	ids, ok, err := m.Workshop.Collection(ctx, id)
	if err != nil {
		return nil, false, cli.WithCode(cli.ExitSteamCMD, err)
	}
	if !ok {
		return nil, false, nil
	}
	items, err := m.Workshop.Details(ctx, ids)
	if err != nil {
		return nil, true, cli.WithCode(cli.ExitSteamCMD, err)
	}
	out := make([]CollectionItem, 0, len(ids))
	for _, i := range ids {
		it := items[i]
		out = append(out, CollectionItem{WorkshopID: i, Name: it.Title, Status: it.RemoteStatus()})
	}
	return out, true, nil
}
