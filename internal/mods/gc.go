package mods

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
			SizeBytes: v.SizeBytes, UsedBy: users, Collect: len(users) == 0 && rank[v.WorkshopID] > keep,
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

// GC remove as versoes sem uso fora das ORD_DEPOT_KEEP_VERSIONS mais recentes de cada mod.
// Com dryRun so lista. Apaga apenas pastas dentro de <depot>/mods.
func (m *Manager) GC(ctx context.Context, dryRun bool) ([]VersionInfo, error) {
	st, err := m.DepotStatus(ctx)
	if err != nil {
		return nil, err
	}
	modsRoot, err := filepath.Abs(filepath.Join(m.Cfg.DepotDir, "mods"))
	if err != nil {
		return nil, err
	}
	var removed []VersionInfo
	for _, v := range st {
		if !v.Collect {
			continue
		}
		removed = append(removed, v)
		if dryRun {
			continue
		}
		abs, err := filepath.Abs(v.Path)
		if err != nil || !strings.HasPrefix(strings.ToLower(abs), strings.ToLower(modsRoot)+string(filepath.Separator)) {
			return removed, fmt.Errorf("depot gc: %s esta fora de %s; nada removido", v.Path, modsRoot)
		}
		if err := m.Store.W.MarkVersionGCPending(ctx, dbq.MarkVersionGCPendingParams{WorkshopID: v.WorkshopID, Version: v.Version}); err != nil {
			return removed, err
		}
		if err := os.RemoveAll(abs); err != nil {
			return removed, fmt.Errorf("depot gc: removendo %s: %w", abs, err)
		}
		if err := m.Store.W.DeleteModVersion(ctx, dbq.DeleteModVersionParams{WorkshopID: v.WorkshopID, Version: v.Version}); err != nil {
			return removed, err
		}
		m.log().Info("versao removida pelo GC", "workshop_id", v.WorkshopID, "version", v.Version, "size", v.SizeBytes)
	}
	if !dryRun {
		// Sobras de publicacoes interrompidas.
		tmps, _ := filepath.Glob(filepath.Join(modsRoot, "*", "*.tmp"))
		for _, t := range tmps {
			_ = os.RemoveAll(t)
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

// DeleteMod exclui manualmente um mod do deposito (todas as versoes em disco e registros no ord.db)
// somente quando nenhuma instancia esta vinculada a ele, nao ha download/reparo pendente e nao ha
// junction NTFS gerenciada apontando para o mod em server\ de nenhuma instancia.
func (m *Manager) DeleteMod(ctx context.Context, workshopID string) (DeleteResult, error) {
	workshopID = strings.TrimSpace(workshopID)
	if workshopID == "" || workshopID == "." || workshopID == ".." || strings.Contains(workshopID, "..") || strings.ContainsAny(workshopID, `\/:`) {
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
