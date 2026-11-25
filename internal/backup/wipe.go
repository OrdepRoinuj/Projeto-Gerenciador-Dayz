package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Modos de wipe (spec §5.8).
const (
	WipeFull  = "full"
	WipeWorld = "world"
)

// WipeResult descreve um wipe feito.
type WipeResult struct {
	ID             string `json:"id"`
	Mode           string `json:"mode"`
	StorageRelPath string `json:"storage_rel_path"`
	Path           string `json:"path"`
	SizeBytes      int64  `json:"size_bytes"`
}

func storageRel(inst dbq.Instance, instanceIDCfg int64) string {
	return filepath.ToSlash(filepath.Join("server", "mpmissions", inst.MissionFolder, fmt.Sprintf("storage_%d", instanceIDCfg)))
}

// isPlayersDB: players.db e os auxiliares do SQLite (-wal, -shm, -journal) ficam no wipe world.
func isPlayersDB(name string) bool { return strings.HasPrefix(strings.ToLower(name), "players.db") }

// Wipe move a persistencia para <root>/wipes/<timestamp>/ (nunca apaga). Exige instancia parada.
func (s *Service) Wipe(ctx context.Context, id, mode, by string) (WipeResult, error) {
	if mode != WipeFull && mode != WipeWorld {
		return WipeResult{}, cli.Codef(cli.ExitUsage, "--mode precisa ser full ou world")
	}
	var out WipeResult
	err := s.Lock.WithStopped(ctx, id, func(inst dbq.Instance) error {
		cfg, err := s.Store.R.GetServerCfg(ctx, id)
		if err != nil {
			return err
		}
		rel := storageRel(inst, cfg.InstanceIDCfg)
		storage := filepath.Join(inst.RootPath, filepath.FromSlash(rel))
		entries, err := os.ReadDir(storage)
		if err != nil {
			return precondition("nao ha persistencia em %s para limpar", rel)
		}
		// Data legivel + sufixo unico: um wipe desfeito libera a pasta, mas a linha em wipes fica.
		wid := jobs.NewID()
		dest := filepath.Join(inst.RootPath, "wipes", s.now().Format("20060102-150405")+"-"+strings.ToLower(wid[len(wid)-6:]))
		target := filepath.Join(dest, filepath.Base(storage))
		if err := os.MkdirAll(dest, 0o750); err != nil {
			return err
		}
		switch mode {
		case WipeFull:
			if err := os.Rename(storage, target); err != nil {
				return fmt.Errorf("movendo %s: %w", rel, err)
			}
		case WipeWorld:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
			for _, e := range entries {
				if isPlayersDB(e.Name()) {
					continue
				}
				if err := os.Rename(filepath.Join(storage, e.Name()), filepath.Join(target, e.Name())); err != nil {
					return fmt.Errorf("movendo %s: %w", e.Name(), err)
				}
			}
		}
		size := dirSize(target)
		if err := s.Store.W.InsertWipe(ctx, dbq.InsertWipeParams{ID: wid, InstanceID: id, Mode: mode, StorageRelPath: rel,
			Path: dest, SizeBytes: size, CreatedBy: by, CreatedAt: s.now().UnixMilli()}); err != nil {
			return err
		}
		out = WipeResult{ID: wid, Mode: mode, StorageRelPath: rel, Path: dest, SizeBytes: size}
		s.log().Info("wipe", "instance", id, "mode", mode, "snapshot", dest)
		return nil
	})
	return out, err
}

// WipeUndo desfaz o ultimo wipe se a instancia esta parada, nao houve boot depois e ele ainda
// nao foi desfeito (spec §5.8).
func (s *Service) WipeUndo(ctx context.Context, id, by string) (WipeResult, error) {
	var out WipeResult
	err := s.Lock.WithStopped(ctx, id, func(inst dbq.Instance) error {
		w, err := s.Store.R.LatestWipe(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return precondition("a instancia %s nao tem wipe para desfazer", id)
		}
		if err != nil {
			return err
		}
		if w.UndoneAt != nil {
			return precondition("o ultimo wipe ja foi desfeito; para voltar mais, restaure um backup")
		}
		if w.BootsAfter > 0 {
			return precondition("o servidor ja subiu %d vez(es) depois do wipe e gerou estado novo; restaure um backup se precisar", w.BootsAfter)
		}
		cfg, err := s.Store.R.GetServerCfg(ctx, id)
		if err != nil {
			return err
		}
		if rel := storageRel(inst, cfg.InstanceIDCfg); rel != w.StorageRelPath {
			return precondition("o destino mudou (%s, gravado %s): instance_id ou missao divergem do momento do wipe", rel, w.StorageRelPath)
		}
		storage := filepath.Join(inst.RootPath, filepath.FromSlash(w.StorageRelPath))
		src := filepath.Join(w.Path, filepath.Base(storage))
		entries, err := os.ReadDir(src)
		if err != nil {
			return precondition("snapshot do wipe ausente em %s", src)
		}
		if err := os.MkdirAll(storage, 0o750); err != nil {
			return err
		}
		// Confere colisoes antes de mover qualquer coisa.
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(storage, e.Name())); err == nil {
				return precondition("%s ja existe em %s; nada foi movido", e.Name(), w.StorageRelPath)
			}
		}
		for _, e := range entries {
			if err := os.Rename(filepath.Join(src, e.Name()), filepath.Join(storage, e.Name())); err != nil {
				return fmt.Errorf("restaurando %s: %w", e.Name(), err)
			}
		}
		_ = os.Remove(src)
		_ = os.Remove(w.Path)
		now := s.now().UnixMilli()
		if err := s.Store.W.MarkWipeUndone(ctx, dbq.MarkWipeUndoneParams{UndoneAt: &now, ID: w.ID}); err != nil {
			return err
		}
		out = WipeResult{ID: w.ID, Mode: w.Mode, StorageRelPath: w.StorageRelPath, Path: w.Path, SizeBytes: w.SizeBytes}
		s.log().Info("wipe desfeito", "instance", id, "wipe", w.ID, "by", by)
		return nil
	})
	return out, err
}

// CountBoot incrementa boots_after do wipe mais recente (gancho AfterBoot do supervisor).
func (s *Service) CountBoot(ctx context.Context, id string) {
	_ = s.Store.W.CountBootAfterWipe(ctx, id)
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Categorias de limpeza.
type Categories struct {
	Logs, Dumps, Wipes bool
}

// CleanupItem e algo removido (ou que seria, em dry-run).
type CleanupItem struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
}

// CleanupResult resume a limpeza.
type CleanupResult struct {
	Items   []CleanupItem `json:"items"`
	Freed   int64         `json:"freed_bytes"`
	Skipped []string      `json:"skipped"` // arquivos em uso
}

var logTypes = []string{"*.RPT", "*.ADM", "script_*.log", "error_*.log"}

// Cleanup remove logs antigos (mantendo o mais recente de cada tipo), crash dumps e snapshots de
// wipe fora da retencao (mantendo o mais recente). Arquivos em uso sao pulados (spec §5.9).
func (s *Service) Cleanup(ctx context.Context, id string, cat Categories, dryRun bool) (CleanupResult, error) {
	inst, err := s.Store.R.GetInstance(ctx, id)
	if err != nil {
		return CleanupResult{}, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id)
	}
	if !cat.Logs && !cat.Dumps && !cat.Wipes {
		cat = Categories{true, true, true}
	}
	res := CleanupResult{Items: []CleanupItem{}, Skipped: []string{}}
	remove := func(category, path string, size int64, isDir bool) {
		res.Items = append(res.Items, CleanupItem{Category: category, Path: path, Size: size})
		if dryRun {
			res.Freed += size
			return
		}
		var err error
		if isDir {
			err = os.RemoveAll(path)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			res.Items = res.Items[:len(res.Items)-1]
			res.Skipped = append(res.Skipped, path)
			return
		}
		res.Freed += size
	}
	profiles := filepath.Join(inst.RootPath, "profiles")
	now := s.now()

	if cat.Logs {
		limit := now.Add(-time.Duration(max(s.Cfg.LogRetentionDays, 1)) * 24 * time.Hour)
		for _, pat := range logTypes {
			files, _ := filepath.Glob(filepath.Join(profiles, pat))
			type fi struct {
				path string
				mod  time.Time
				size int64
			}
			var list []fi
			for _, f := range files {
				if st, err := os.Stat(f); err == nil && !st.IsDir() {
					list = append(list, fi{f, st.ModTime(), st.Size()})
				}
			}
			sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
			for i, f := range list {
				if i == 0 || !f.mod.Before(limit) {
					continue // o mais recente de cada tipo fica sempre
				}
				remove("logs", f.path, f.size, false)
			}
		}
	}
	if cat.Dumps {
		for _, pat := range []string{"*.mdmp", "*.bidmp", "crash_*.log"} {
			files, _ := filepath.Glob(filepath.Join(profiles, pat))
			for _, f := range files {
				if st, err := os.Stat(f); err == nil && !st.IsDir() {
					remove("dumps", f, st.Size(), false)
				}
			}
		}
	}
	if cat.Wipes {
		wipes, err := s.Store.R.ListWipes(ctx, id)
		if err != nil {
			return res, err
		}
		limit := now.Add(-time.Duration(max(s.Cfg.WipeRetentionDays, 1)) * 24 * time.Hour).UnixMilli()
		for i, w := range wipes {
			if i == 0 || w.CreatedAt >= limit {
				continue // o snapshot mais recente fica sempre
			}
			if _, err := os.Stat(w.Path); err == nil {
				before := len(res.Items)
				remove("wipes", w.Path, w.SizeBytes, true)
				if len(res.Items) == before {
					continue // em uso: a linha fica para a proxima limpeza
				}
			}
			if !dryRun {
				_ = s.Store.W.DeleteWipe(ctx, w.ID)
			}
		}
	}
	return res, nil
}
