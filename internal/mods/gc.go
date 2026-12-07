package mods

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
