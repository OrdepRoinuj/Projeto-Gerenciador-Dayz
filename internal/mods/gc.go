package mods

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// VersionInfo descreve uma versao no deposito para status e GC.
type VersionInfo struct {
	WorkshopID      string   `json:"workshop_id"`
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	Version         string   `json:"version"`
	Path            string   `json:"path"`
	SizeBytes       int64    `json:"size_bytes"`
	UsedBy          []string `json:"used_by"` // instancias que usam ou fixaram a versao
	Collect         bool     `json:"collect"` // seria removida pelo GC
	RemoteUpdatedAt int64    `json:"remote_updated_at,omitempty"`
	RemoteStatus    string   `json:"remote_status,omitempty"`
	LastCheckedAt   *int64   `json:"last_checked_at,omitempty"`
	UpdateAvailable bool     `json:"update_available"`
}

func (m *Manager) depotKeepVersions() int {
	if m.Policies != nil {
		return max(m.Policies.DepotKeepVersions(), 1)
	}
	if m.Cfg != nil && m.Cfg.DepotKeepVersions >= 1 {
		return m.Cfg.DepotKeepVersions
	}
	return int(store.DefaultDepotKeepVersions)
}

// DepotStatus lista todas as versoes, quem usa cada uma e o que o GC removeria (spec §4.3).
func (m *Manager) DepotStatus(ctx context.Context) ([]VersionInfo, error) {
	all, err := m.Store.R.ListAllModVersions(ctx)
	if err != nil {
		return nil, err
	}
	refs, err := m.Store.R.ListModReferences(ctx)
	if err != nil {
		return nil, err
	}
	used := map[string][]string{}
	for _, r := range refs {
		for _, v := range []*string{r.ActiveVersion, r.PinnedVersion} {
			if v != nil {
				key := r.WorkshopID + "\x00" + *v
				used[key] = appendUnique(used[key], r.InstanceID)
			}
		}
	}
	keep := m.depotKeepVersions()
	out := make([]VersionInfo, 0, len(all))
	rank := map[string]int{}
	latestVersion := map[string]string{}
	for _, v := range all {
		if _, ok := latestVersion[v.WorkshopID]; !ok && v.Status == "ready" {
			latestVersion[v.WorkshopID] = v.Version
		}
	}
	for _, v := range all {
		rank[v.WorkshopID]++ // ja vem ordenado da mais nova para a mais antiga
		users := used[v.WorkshopID+"\x00"+v.Version]
		if users == nil {
			users = []string{}
		}
		updateAvail := false
		if v.Source == "steam" && v.RemoteStatus == "ok" && v.RemoteUpdatedAt > 0 {
			remoteSec := v.RemoteUpdatedAt / 1000
			if latest, ok := latestVersion[v.WorkshopID]; ok {
				cur, err := strconv.ParseInt(latest, 10, 64)
				updateAvail = err != nil || remoteSec > cur
			} else {
				updateAvail = true
			}
		}
		out = append(out, VersionInfo{
			WorkshopID: v.WorkshopID, Name: v.Name, Source: v.Source, Version: v.Version, Path: v.Path,
			SizeBytes: v.SizeBytes, UsedBy: users, Collect: v.Status == "ready" && len(users) == 0 && rank[v.WorkshopID] > keep,
			RemoteUpdatedAt: v.RemoteUpdatedAt, RemoteStatus: v.RemoteStatus, LastCheckedAt: v.LastCheckedAt,
			UpdateAvailable: updateAvail,
		})
	}
	return out, nil
}

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// GC remove atomicamente as versoes sem uso fora das ORD_DEPOT_KEEP_VERSIONS mais recentes (C11):
//  1. Marca gc_pending de forma atomica com MarkVersionGCPendingIfUnused (pula se rows == 0);
//  2. Confere que nenhuma junction ativa em disco aponta para a versao;
//  3. Renomeia a pasta da versao para <versao>.gc-<ulid> (no Windows falha se houver arquivo aberto,
//     revertendo o status para 'ready' e preservando a versao);
//  4. Apaga a linha em mod_versions e somente depois executa os.RemoveAll na pasta .gc-<ulid>.
func (m *Manager) GC(ctx context.Context, dryRun bool) ([]VersionInfo, error) {
	st, err := m.DepotStatus(ctx)
	if err != nil {
		return nil, err
	}
	modsRoot, err := filepath.Abs(filepath.Join(m.Cfg.DepotDir, "mods"))
	if err != nil {
		return nil, err
	}
	var instances []dbq.Instance
	if !dryRun {
		instances, err = m.Store.R.ListInstances(ctx)
		if err != nil {
			return nil, err
		}
	}
	var removed []VersionInfo
	for _, v := range st {
		if !v.Collect {
			continue
		}
		if dryRun {
			removed = append(removed, v)
			continue
		}
		abs, err := filepath.Abs(v.Path)
		if err != nil || !strings.HasPrefix(strings.ToLower(abs), strings.ToLower(modsRoot)+string(filepath.Separator)) {
			return removed, fmt.Errorf("depot gc: %s esta fora de %s; nada removido", v.Path, modsRoot)
		}
		if m.beforeGCClaim != nil {
			m.beforeGCClaim(v.WorkshopID, v.Version)
		}
		// 1. Reivindicacao atomica: so marca gc_pending se continuar ready e sem referencia em instance_mods.
		claimed, err := m.Store.W.MarkVersionGCPendingIfUnused(ctx, dbq.MarkVersionGCPendingIfUnusedParams{
			WorkshopID: v.WorkshopID,
			Version:    v.Version,
		})
		if err != nil {
			return removed, err
		}
		if claimed == 0 {
			m.log().Info("versao pulada pelo GC (referenciada concorrentemente)", "workshop_id", v.WorkshopID, "version", v.Version)
			continue
		}
		revertPending := func() {
			_, _ = m.Store.W.RevertVersionGCPending(context.WithoutCancel(ctx), dbq.RevertVersionGCPendingParams{
				WorkshopID: v.WorkshopID,
				Version:    v.Version,
			})
		}

		// 2. Confere se alguma junction ativa em disco aponta para esta versao.
		inUseJunction := false
		for _, inst := range instances {
			linkName, found, jerr := depot.FindVersionJunction(filepath.Join(inst.RootPath, "server"), m.Cfg.DepotDir, v.WorkshopID, v.Version)
			if jerr != nil {
				revertPending()
				return removed, jerr
			}
			if found {
				m.log().Warn("versao pulada pelo GC (junction ativa em disco)", "workshop_id", v.WorkshopID, "version", v.Version, "instance", inst.ID, "link", linkName)
				inUseJunction = true
				break
			}
		}
		if inUseJunction {
			revertPending()
			continue
		}

		// 3. Renomeia <versao> para <versao>.gc-<ulid> antes de apagar no banco ou remover arquivos.
		var gcPath string
		if _, statErr := os.Stat(abs); statErr == nil {
			gcPath = abs + ".gc-" + strings.ToLower(ulid.Make().String())
			if rerr := m.rename(abs, gcPath); rerr != nil {
				revertPending()
				m.log().Warn("versao pulada pelo GC (falha ao renomear pasta; possivel arquivo aberto)", "workshop_id", v.WorkshopID, "version", v.Version, "err", rerr)
				continue
			}
		} else if !os.IsNotExist(statErr) {
			revertPending()
			return removed, fmt.Errorf("depot gc: inspecionando %s: %w", abs, statErr)
		}

		// 4. Apaga a linha em mod_versions e SOMENTE DEPOIS remove os arquivos em .gc-<ulid>.
		if err := m.Store.W.DeleteModVersion(ctx, dbq.DeleteModVersionParams{WorkshopID: v.WorkshopID, Version: v.Version}); err != nil {
			if gcPath != "" {
				_ = os.Rename(gcPath, abs)
			}
			revertPending()
			return removed, err
		}
		if gcPath != "" {
			if err := os.RemoveAll(gcPath); err != nil {
				m.log().Warn("depot gc: falha ao remover pasta renomeada apos excluir registro", "path", gcPath, "err", err)
			}
		}
		removed = append(removed, v)
		m.log().Info("versao removida pelo GC", "workshop_id", v.WorkshopID, "version", v.Version, "size", v.SizeBytes)
	}
	if !dryRun {
		// Sobras de publicacoes ou coletas interrompidas.
		for _, pat := range []string{"*.tmp", "*.gc-*"} {
			leftovers, _ := filepath.Glob(filepath.Join(modsRoot, "*", pat))
			for _, p := range leftovers {
				_ = os.RemoveAll(p)
			}
		}
	}
	if removed == nil {
		removed = []VersionInfo{}
	}
	return removed, nil
}

// DeleteResult descreve a exclusao manual de um mod sem instancias vinculadas do deposito.
type DeleteResult struct {
	WorkshopID      string `json:"workshop_id"`
	Name            string `json:"name,omitempty"`
	Source          string `json:"source,omitempty"`
	VersionsRemoved int    `json:"versions_removed"`
	FreedBytes      int64  `json:"freed_bytes"`
}

// MaxDeleteBatchIDs e o limite maximo de workshop_ids aceitos por lote em DeleteModsBatch.
const MaxDeleteBatchIDs = 100

// Status individuais possiveis para cada mod em DeleteModsBatch.
const (
	DeleteStatusDeleted              = "deleted"
	DeleteStatusRequiresConfirmation = "requires_confirmation"
	DeleteStatusInstanceRunning      = "instance_running"
	DeleteStatusJobActive            = "job_active"
	DeleteStatusNotFound             = "not_found"
	DeleteStatusError                = "error"
)

// AffectedInstance identifica uma instancia afetada (vinculada em instance_mods ou com junction residual).
type AffectedInstance struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// DeleteBatchItem descreve o desfecho individual de um mod dentro de DeleteModsBatch.
type DeleteBatchItem struct {
	WorkshopID        string             `json:"workshop_id"`
	Name              string             `json:"name,omitempty"`
	Source            string             `json:"source,omitempty"`
	Status            string             `json:"status"`
	VersionsRemoved   int                `json:"versions_removed,omitempty"`
	FreedBytes        int64              `json:"freed_bytes,omitempty"`
	UnlinkedInstances []string           `json:"unlinked_instances,omitempty"`
	JunctionsRemoved  int                `json:"junctions_removed,omitempty"`
	AffectedInstances []AffectedInstance `json:"affected_instances,omitempty"`
	ActiveInstances   []AffectedInstance `json:"active_instances,omitempty"`
	JobID             string             `json:"job_id,omitempty"`
	Error             string             `json:"error,omitempty"`
}

// DeleteBatchSummary agrega as contagens de uma execucao de DeleteModsBatch.
type DeleteBatchSummary struct {
	Requested            int   `json:"requested"`
	Deleted              int   `json:"deleted"`
	RequiresConfirmation int   `json:"requires_confirmation"`
	Blocked              int   `json:"blocked"`
	NotFound             int   `json:"not_found"`
	Errors               int   `json:"errors"`
	VersionsRemoved      int   `json:"versions_removed"`
	FreedBytes           int64 `json:"freed_bytes"`
	UnlinkedLinks        int   `json:"unlinked_links"`
	JunctionsRemoved     int   `json:"junctions_removed"`
}

// DeleteBatchResult e o resultado consolidado de Manager.DeleteModsBatch.
type DeleteBatchResult struct {
	ForceUnlink bool               `json:"force_unlink"`
	Items       []DeleteBatchItem  `json:"items"`
	Summary     DeleteBatchSummary `json:"summary"`
}

func isValidWorkshopID(id string) bool {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, `\/:`) {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7F {
			return false
		}
	}
	return true
}

// DeleteMod exclui manualmente um mod do deposito (todas as versoes em disco e registros no ord.db)
// somente quando nenhuma instancia esta vinculada a ele, nao ha download/reparo pendente e nao ha
// junction NTFS gerenciada apontando para o mod em server\ de nenhuma instancia.
func (m *Manager) DeleteMod(ctx context.Context, workshopID string) (DeleteResult, error) {
	workshopID = strings.TrimSpace(workshopID)
	if !isValidWorkshopID(workshopID) {
		return DeleteResult{}, usage("workshop_id invalido")
	}
	if m.Cfg == nil || strings.TrimSpace(m.Cfg.DepotDir) == "" {
		return DeleteResult{}, fmt.Errorf("depot: diretorio do deposito nao configurado")
	}

	var (
		mod       dbq.Mod
		versions  []dbq.ModVersion
		instances []dbq.Instance
	)
	if err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		var err error
		mod, err = q.GetMod(ctx, workshopID)
		if err != nil {
			if IsNotFound(err) {
				return usage("mod %s nao esta cadastrado no deposito", workshopID)
			}
			return err
		}
		using, err := q.ListInstancesUsingMod(ctx, workshopID)
		if err != nil {
			return err
		}
		if len(using) > 0 {
			ids := make([]string, 0, len(using))
			for _, u := range using {
				ids = append(ids, u.InstanceID)
			}
			return cli.Codef(cli.ExitConflict, "mod %s ainda esta vinculado a %d instancia(s): %s", workshopID, len(using), strings.Join(ids, ", "))
		}
		if existing, jerr := q.PendingModDownloadJobByWorkshopID(ctx, workshopID); jerr == nil {
			return cli.Codef(cli.ExitConflict, "mod %s possui download/reparo em andamento (job %s)", workshopID, existing.ID)
		}
		versions, err = q.ListModVersions(ctx, workshopID)
		if err != nil {
			return err
		}
		instances, err = q.ListInstances(ctx)
		return err
	}); err != nil {
		return DeleteResult{}, err
	}

	// Verifica junctions NTFS gerenciadas em todas as instancias antes de qualquer remocao.
	for _, inst := range instances {
		serverDir := filepath.Join(inst.RootPath, "server")
		linkName, found, err := depot.FindModJunction(serverDir, m.Cfg.DepotDir, workshopID)
		if err != nil {
			return DeleteResult{}, err
		}
		if found {
			return DeleteResult{}, cli.Codef(cli.ExitConflict, "mod %s ainda possui junction ativa na instancia %s (%s)", workshopID, inst.ID, linkName)
		}
	}

	// Marca todas as versoes como gc_pending em transacao consistente antes de remover do disco.
	if err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		using, err := q.ListInstancesUsingMod(ctx, workshopID)
		if err != nil {
			return err
		}
		if len(using) > 0 {
			ids := make([]string, 0, len(using))
			for _, u := range using {
				ids = append(ids, u.InstanceID)
			}
			return cli.Codef(cli.ExitConflict, "mod %s ainda esta vinculado a %d instancia(s): %s", workshopID, len(using), strings.Join(ids, ", "))
		}
		if existing, jerr := q.PendingModDownloadJobByWorkshopID(ctx, workshopID); jerr == nil {
			return cli.Codef(cli.ExitConflict, "mod %s possui download/reparo em andamento (job %s)", workshopID, existing.ID)
		}
		for _, v := range versions {
			if err := q.MarkVersionGCPending(ctx, dbq.MarkVersionGCPendingParams{
				WorkshopID: v.WorkshopID,
				Version:    v.Version,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return DeleteResult{}, err
	}

	versionPaths := make([]string, 0, len(versions))
	var freedBytes int64
	for _, v := range versions {
		versionPaths = append(versionPaths, v.Path)
		freedBytes += v.SizeBytes
	}
	if err := depot.RemoveModDir(m.Cfg.DepotDir, workshopID, versionPaths); err != nil {
		return DeleteResult{}, fmt.Errorf("depot delete: %w", err)
	}

	if err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		using, err := q.ListInstancesUsingMod(ctx, workshopID)
		if err != nil {
			return err
		}
		if len(using) > 0 {
			ids := make([]string, 0, len(using))
			for _, u := range using {
				ids = append(ids, u.InstanceID)
			}
			return cli.Codef(cli.ExitConflict, "mod %s ainda esta vinculado a %d instancia(s): %s", workshopID, len(using), strings.Join(ids, ", "))
		}
		if err := q.DeleteModVersionsByWorkshopID(ctx, workshopID); err != nil {
			return err
		}
		_, err = q.DeleteMod(ctx, workshopID)
		return err
	}); err != nil {
		return DeleteResult{}, err
	}

	m.log().Info("mod excluido manualmente do deposito",
		"workshop_id", mod.WorkshopID,
		"source", mod.Source,
		"versions_removed", len(versions),
		"freed_bytes", freedBytes,
	)
	return DeleteResult{
		WorkshopID:      mod.WorkshopID,
		Name:            mod.Name,
		Source:          mod.Source,
		VersionsRemoved: len(versions),
		FreedBytes:      freedBytes,
	}, nil
}

// DeleteModsBatch exclui em lote mods do deposito avaliando cada item de forma independente:
//   - Valida entrada (nao vazia, deduplicada preservando ordem, maximo de 100 IDs).
//   - Rejeita individualmente mods com job download_mod ativo (job_active).
//   - Exclui imediatamente mods sem vinculo nem junction residual.
//   - Para mods vinculados ou com junction residual:
//   - forceUnlink=false -> retorna requires_confirmation + affected_instances sem apagar nada.
//   - forceUnlink=true  -> bloqueia com instance_running se qualquer instancia afetada estiver ativa
//     (ADR-03); se todas estiverem paradas (stopped/crashed/crash_loop), remove vinculos em
//     instance_mods, remove junctions NTFS fisicas, apaga arquivos do deposito e remove registros no banco.
func (m *Manager) DeleteModsBatch(ctx context.Context, workshopIDs []string, forceUnlink bool) (DeleteBatchResult, error) {
	if m.Cfg == nil || strings.TrimSpace(m.Cfg.DepotDir) == "" {
		return DeleteBatchResult{}, fmt.Errorf("depot: diretorio do deposito nao configurado")
	}
	if len(workshopIDs) == 0 {
		return DeleteBatchResult{}, usage("informe ao menos um workshop_id")
	}
	if len(workshopIDs) > MaxDeleteBatchIDs {
		return DeleteBatchResult{}, usage("maximo de %d mods por lote", MaxDeleteBatchIDs)
	}

	uniqueIDs := make([]string, 0, len(workshopIDs))
	seen := make(map[string]struct{}, len(workshopIDs))
	for _, raw := range workshopIDs {
		id := strings.TrimSpace(raw)
		if !isValidWorkshopID(id) {
			return DeleteBatchResult{}, usage("workshop_id invalido: %q", raw)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}

	res := DeleteBatchResult{
		ForceUnlink: forceUnlink,
		Items:       make([]DeleteBatchItem, 0, len(uniqueIDs)),
		Summary: DeleteBatchSummary{
			Requested: len(uniqueIDs),
		},
	}

	for _, wid := range uniqueIDs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		item := m.deleteBatchItem(ctx, wid, forceUnlink)
		res.Items = append(res.Items, item)
		switch item.Status {
		case DeleteStatusDeleted:
			res.Summary.Deleted++
			res.Summary.VersionsRemoved += item.VersionsRemoved
			res.Summary.FreedBytes += item.FreedBytes
			res.Summary.UnlinkedLinks += len(item.UnlinkedInstances)
			res.Summary.JunctionsRemoved += item.JunctionsRemoved
		case DeleteStatusRequiresConfirmation:
			res.Summary.RequiresConfirmation++
		case DeleteStatusInstanceRunning, DeleteStatusJobActive:
			res.Summary.Blocked++
		case DeleteStatusNotFound:
			res.Summary.NotFound++
		default:
			res.Summary.Errors++
		}
	}

	return res, nil
}

type affectedInstInfo struct {
	ID        string
	Name      string
	Status    string
	RootPath  string
	hasDBLink bool
}

var errBatchItemAbort = errors.New("batch item aborted")

func toAffectedInstances(list []affectedInstInfo) []AffectedInstance {
	out := make([]AffectedInstance, 0, len(list))
	for _, a := range list {
		out = append(out, AffectedInstance{
			ID:     a.ID,
			Name:   a.Name,
			Status: a.Status,
		})
	}
	return out
}

func activeAffectedInstances(list []affectedInstInfo) []AffectedInstance {
	out := make([]AffectedInstance, 0)
	for _, a := range list {
		if !isStoppedStatus(a.Status) {
			out = append(out, AffectedInstance{
				ID:     a.ID,
				Name:   a.Name,
				Status: a.Status,
			})
		}
	}
	return out
}

func formatActiveInstances(active []AffectedInstance) string {
	parts := make([]string, 0, len(active))
	for _, a := range active {
		parts = append(parts, fmt.Sprintf("%s (%s)", a.ID, a.Status))
	}
	return strings.Join(parts, ", ")
}

func (m *Manager) deleteBatchItem(ctx context.Context, workshopID string, forceUnlink bool) DeleteBatchItem {
	var (
		mod          dbq.Mod
		linkedRows   []dbq.ListAffectedInstancesByModRow
		allInstances []dbq.Instance
		earlyItem    *DeleteBatchItem
	)

	// 1. Snapshot consistente no ord.db (sem I/O de disco durante a transacao).
	err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		var qerr error
		mod, qerr = q.GetMod(ctx, workshopID)
		if qerr != nil {
			if IsNotFound(qerr) {
				earlyItem = &DeleteBatchItem{
					WorkshopID: workshopID,
					Status:     DeleteStatusNotFound,
					Error:      fmt.Sprintf("mod %s nao esta cadastrado no deposito", workshopID),
				}
				return errBatchItemAbort
			}
			return qerr
		}
		if existing, jerr := q.PendingModDownloadJobByWorkshopID(ctx, workshopID); jerr == nil {
			earlyItem = &DeleteBatchItem{
				WorkshopID: mod.WorkshopID,
				Name:       mod.Name,
				Source:     mod.Source,
				Status:     DeleteStatusJobActive,
				JobID:      existing.ID,
				Error:      fmt.Sprintf("mod %s possui download/reparo em andamento (job %s)", mod.WorkshopID, existing.ID),
			}
			return errBatchItemAbort
		}
		linkedRows, qerr = q.ListAffectedInstancesByMod(ctx, workshopID)
		if qerr != nil {
			return qerr
		}
		allInstances, qerr = q.ListInstances(ctx)
		return qerr
	})
	if errors.Is(err, errBatchItemAbort) && earlyItem != nil {
		return *earlyItem
	}
	if err != nil {
		return DeleteBatchItem{
			WorkshopID: workshopID,
			Name:       mod.Name,
			Source:     mod.Source,
			Status:     DeleteStatusError,
			Error:      err.Error(),
		}
	}

	linkedByID := make(map[string]struct{}, len(linkedRows))
	for _, r := range linkedRows {
		linkedByID[r.ID] = struct{}{}
	}

	// 2. Verifica junctions NTFS gerenciadas em todas as instancias (fora da transacao SQLite).
	affected := make([]affectedInstInfo, 0, len(linkedRows))
	junctionOnlyIDs := make([]string, 0)
	for _, inst := range allInstances {
		_, hasLink := linkedByID[inst.ID]
		juncs, jerr := depot.FindModJunctions(filepath.Join(inst.RootPath, "server"), m.Cfg.DepotDir, workshopID)
		if jerr != nil {
			return DeleteBatchItem{
				WorkshopID: mod.WorkshopID,
				Name:       mod.Name,
				Source:     mod.Source,
				Status:     DeleteStatusError,
				Error:      jerr.Error(),
			}
		}
		if hasLink || len(juncs) > 0 {
			affected = append(affected, affectedInstInfo{
				ID:        inst.ID,
				Name:      inst.Name,
				Status:    inst.Status,
				RootPath:  inst.RootPath,
				hasDBLink: hasLink,
			})
			if !hasLink {
				junctionOnlyIDs = append(junctionOnlyIDs, inst.ID)
			}
		}
	}

	if len(affected) > 0 {
		if !forceUnlink {
			return DeleteBatchItem{
				WorkshopID:        mod.WorkshopID,
				Name:              mod.Name,
				Source:            mod.Source,
				Status:            DeleteStatusRequiresConfirmation,
				AffectedInstances: toAffectedInstances(affected),
				Error:             fmt.Sprintf("mod %s possui vinculo ou junction em %d instancia(s); confirme com force_unlink=true", mod.WorkshopID, len(affected)),
			}
		}
		if active := activeAffectedInstances(affected); len(active) > 0 {
			return DeleteBatchItem{
				WorkshopID:        mod.WorkshopID,
				Name:              mod.Name,
				Source:            mod.Source,
				Status:            DeleteStatusInstanceRunning,
				AffectedInstances: toAffectedInstances(affected),
				ActiveInstances:   active,
				Error:             fmt.Sprintf("mod %s bloqueado: instancia(s) ativa(s): %s", mod.WorkshopID, formatActiveInstances(active)),
			}
		}
	}

	// 3. Revalidacao atomica (TOCTOU) + desvinculacao em instance_mods (se forceUnlink) + gc_pending.
	var (
		versions         []dbq.ModVersion
		currentAffected  []affectedInstInfo
		unlinkedInstIDs  []string
		knownLinksByInst = map[string][]depot.ModLink{}
	)
	earlyItem = nil
	err = m.Store.InTx(ctx, func(q *dbq.Queries) error {
		if _, qerr := q.GetMod(ctx, workshopID); qerr != nil {
			if IsNotFound(qerr) {
				earlyItem = &DeleteBatchItem{
					WorkshopID: workshopID,
					Status:     DeleteStatusNotFound,
					Error:      fmt.Sprintf("mod %s nao esta cadastrado no deposito", workshopID),
				}
				return errBatchItemAbort
			}
			return qerr
		}
		if existing, jerr := q.PendingModDownloadJobByWorkshopID(ctx, workshopID); jerr == nil {
			earlyItem = &DeleteBatchItem{
				WorkshopID: mod.WorkshopID,
				Name:       mod.Name,
				Source:     mod.Source,
				Status:     DeleteStatusJobActive,
				JobID:      existing.ID,
				Error:      fmt.Sprintf("mod %s possui download/reparo em andamento (job %s)", mod.WorkshopID, existing.ID),
			}
			return errBatchItemAbort
		}

		curLinked, qerr := q.ListAffectedInstancesByMod(ctx, workshopID)
		if qerr != nil {
			return qerr
		}
		seenAffected := make(map[string]struct{}, len(curLinked)+len(junctionOnlyIDs))
		for _, r := range curLinked {
			seenAffected[r.ID] = struct{}{}
			currentAffected = append(currentAffected, affectedInstInfo{
				ID:        r.ID,
				Name:      r.Name,
				Status:    r.Status,
				RootPath:  r.RootPath,
				hasDBLink: true,
			})
		}
		for _, instID := range junctionOnlyIDs {
			if _, ok := seenAffected[instID]; ok {
				continue
			}
			inst, ierr := q.GetInstance(ctx, instID)
			if ierr != nil {
				if IsNotFound(ierr) {
					continue
				}
				return ierr
			}
			seenAffected[inst.ID] = struct{}{}
			currentAffected = append(currentAffected, affectedInstInfo{
				ID:        inst.ID,
				Name:      inst.Name,
				Status:    inst.Status,
				RootPath:  inst.RootPath,
				hasDBLink: false,
			})
		}

		if len(currentAffected) > 0 {
			if !forceUnlink {
				earlyItem = &DeleteBatchItem{
					WorkshopID:        mod.WorkshopID,
					Name:              mod.Name,
					Source:            mod.Source,
					Status:            DeleteStatusRequiresConfirmation,
					AffectedInstances: toAffectedInstances(currentAffected),
					Error:             fmt.Sprintf("mod %s possui vinculo ou junction em %d instancia(s); confirme com force_unlink=true", mod.WorkshopID, len(currentAffected)),
				}
				return errBatchItemAbort
			}
			if active := activeAffectedInstances(currentAffected); len(active) > 0 {
				earlyItem = &DeleteBatchItem{
					WorkshopID:        mod.WorkshopID,
					Name:              mod.Name,
					Source:            mod.Source,
					Status:            DeleteStatusInstanceRunning,
					AffectedInstances: toAffectedInstances(currentAffected),
					ActiveInstances:   active,
					Error:             fmt.Sprintf("mod %s bloqueado: instancia(s) ativa(s): %s", mod.WorkshopID, formatActiveInstances(active)),
				}
				return errBatchItemAbort
			}

			// Captura a lista de mods habilitados de cada instancia afetada antes de desvincular,
			// permitindo resolver com precisao os nomes de junctions (@<NomeDoMod>) via ResolveLinkNames.
			for _, a := range currentAffected {
				enabledMods, lerr := q.ListEnabledMods(ctx, a.ID)
				if lerr != nil {
					return lerr
				}
				links := make([]depot.ModLink, 0, len(enabledMods))
				for _, em := range enabledMods {
					v := ""
					if em.ActiveVersion != nil {
						v = *em.ActiveVersion
					}
					links = append(links, depot.ModLink{
						WorkshopID:    em.WorkshopID,
						Name:          em.Name,
						ActiveVersion: v,
					})
				}
				knownLinksByInst[a.ID] = links
				if a.hasDBLink {
					unlinkedInstIDs = append(unlinkedInstIDs, a.ID)
				}
			}
			if len(unlinkedInstIDs) > 0 {
				if _, derr := q.DeleteInstanceModsByWorkshopID(ctx, workshopID); derr != nil {
					return derr
				}
			}
		}

		versions, qerr = q.ListModVersions(ctx, workshopID)
		if qerr != nil {
			return qerr
		}
		for _, v := range versions {
			if merr := q.MarkVersionGCPending(ctx, dbq.MarkVersionGCPendingParams{
				WorkshopID: v.WorkshopID,
				Version:    v.Version,
			}); merr != nil {
				return merr
			}
		}
		return nil
	})
	if errors.Is(err, errBatchItemAbort) && earlyItem != nil {
		return *earlyItem
	}
	if err != nil {
		return DeleteBatchItem{
			WorkshopID: mod.WorkshopID,
			Name:       mod.Name,
			Source:     mod.Source,
			Status:     DeleteStatusError,
			Error:      err.Error(),
		}
	}

	// 4. Remove junctions NTFS fisicas nas instancias afetadas (todas paradas) via depot.RemoveJunction.
	junctionsRemoved := 0
	if forceUnlink {
		for _, a := range currentAffected {
			removedLinks, jerr := depot.RemoveModJunctions(filepath.Join(a.RootPath, "server"), m.Cfg.DepotDir, workshopID, knownLinksByInst[a.ID])
			if jerr != nil {
				return DeleteBatchItem{
					WorkshopID:        mod.WorkshopID,
					Name:              mod.Name,
					Source:            mod.Source,
					Status:            DeleteStatusError,
					UnlinkedInstances: unlinkedInstIDs,
					JunctionsRemoved:  junctionsRemoved,
					Error:             fmt.Sprintf("removendo junction em %s: %v", a.ID, jerr),
				}
			}
			junctionsRemoved += len(removedLinks)
		}
	}

	// 5. Remove arquivos do deposito com seguranca via depot.RemoveModDir.
	versionPaths := make([]string, 0, len(versions))
	var freedBytes int64
	for _, v := range versions {
		versionPaths = append(versionPaths, v.Path)
		freedBytes += v.SizeBytes
	}
	if err := depot.RemoveModDir(m.Cfg.DepotDir, workshopID, versionPaths); err != nil {
		return DeleteBatchItem{
			WorkshopID:        mod.WorkshopID,
			Name:              mod.Name,
			Source:            mod.Source,
			Status:            DeleteStatusError,
			UnlinkedInstances: unlinkedInstIDs,
			JunctionsRemoved:  junctionsRemoved,
			Error:             fmt.Sprintf("depot delete: %v", err),
		}
	}

	// 6. Finaliza remocao de mod_versions e mods no ord.db.
	if err := m.Store.InTx(ctx, func(q *dbq.Queries) error {
		using, qerr := q.ListInstancesUsingMod(ctx, workshopID)
		if qerr != nil {
			return qerr
		}
		if len(using) > 0 {
			ids := make([]string, 0, len(using))
			for _, u := range using {
				ids = append(ids, u.InstanceID)
			}
			return cli.Codef(cli.ExitConflict, "mod %s voltou a ser vinculado a %d instancia(s): %s", workshopID, len(using), strings.Join(ids, ", "))
		}
		if qerr := q.DeleteModVersionsByWorkshopID(ctx, workshopID); qerr != nil {
			return qerr
		}
		_, qerr = q.DeleteMod(ctx, workshopID)
		return qerr
	}); err != nil {
		return DeleteBatchItem{
			WorkshopID:        mod.WorkshopID,
			Name:              mod.Name,
			Source:            mod.Source,
			Status:            DeleteStatusError,
			UnlinkedInstances: unlinkedInstIDs,
			JunctionsRemoved:  junctionsRemoved,
			Error:             err.Error(),
		}
	}

	m.log().Info("mod excluido em lote do deposito",
		"workshop_id", mod.WorkshopID,
		"source", mod.Source,
		"force_unlink", forceUnlink,
		"unlinked_instances", len(unlinkedInstIDs),
		"junctions_removed", junctionsRemoved,
		"versions_removed", len(versions),
		"freed_bytes", freedBytes,
	)

	return DeleteBatchItem{
		WorkshopID:        mod.WorkshopID,
		Name:              mod.Name,
		Source:            mod.Source,
		Status:            DeleteStatusDeleted,
		VersionsRemoved:   len(versions),
		FreedBytes:        freedBytes,
		UnlinkedInstances: unlinkedInstIDs,
		JunctionsRemoved:  junctionsRemoved,
	}
}
