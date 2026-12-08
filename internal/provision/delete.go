package provision

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Locker da acesso exclusivo a uma instancia parada (supervisor.WithStopped).
type Locker interface {
	WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error
}

// Deleted descreve uma exclusao.
type Deleted struct {
	ID        string `json:"id"`
	Root      string `json:"root"`
	Purged    bool   `json:"purged"`
	Cancelled int64  `json:"cancelled_jobs"`
}

// Delete remove a instancia do banco (cascata em configs, mods vinculados, backups, wipes e
// historico; a auditoria fica). Exige instancia parada e nenhum job em execucao; jobs na fila sao
// cancelados. Com purge apaga a pasta da instancia: as junctions dos mods sao desfeitas antes e a
// arvore e conferida, para nunca apagar o conteudo do deposito.
func (p *Provisioner) Delete(ctx context.Context, id string, purge bool) (Deleted, error) {
	if p.Lock == nil {
		return Deleted{}, fmt.Errorf("provision: trava de instancia nao configurada")
	}
	var out Deleted
	err := p.Lock.WithStopped(ctx, id, func(inst dbq.Instance) error {
		n, err := p.Store.R.CountRunningInstanceJobs(ctx, &id)
		if err != nil {
			return err
		}
		if n > 0 {
			return cli.Codef(cli.ExitPrecondition, "ha %d job(s) em execucao para %s; espere terminarem", n, id)
		}
		now := p.now().UnixMilli()
		cancelled, err := p.Store.W.CancelInstanceQueuedJobs(ctx, dbq.CancelInstanceQueuedJobsParams{FinishedAt: &now, InstanceID: &id})
		if err != nil {
			return err
		}
		if purge {
			if err := purgeRoot(inst.RootPath, p.Cfg.InstancesDir); err != nil {
				return err
			}
		}
		if _, err := p.Store.W.DeleteInstance(ctx, id); err != nil {
			return err
		}
		out = Deleted{ID: id, Root: inst.RootPath, Purged: purge, Cancelled: cancelled}
		p.log().Info("instancia excluida", "instance", id, "purge", purge, "root", inst.RootPath)
		return nil
	})
	return out, err
}

// purgeRoot apaga a pasta da instancia com seguranca:
//  1. so dentro de ORD_INSTANCES_DIR;
//  2. desfaz as junctions server/@* (so o link);
//  3. confere que nao sobrou nenhum reparse point na arvore antes do RemoveAll.
func purgeRoot(root, instancesDir string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	absBase, err := filepath.Abs(instancesDir)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.ToLower(absRoot), strings.ToLower(absBase)+string(filepath.Separator)) {
		return cli.Codef(cli.ExitPrecondition, "a pasta %s esta fora de ORD_INSTANCES_DIR (%s); apague-a manualmente", absRoot, absBase)
	}
	fi, err := os.Lstat(absRoot)
	if err != nil {
		return nil // ja nao existe
	}
	if fi.Mode()&fs.ModeSymlink != 0 || depot.IsJunction(absRoot) {
		return cli.Codef(cli.ExitPrecondition, "a pasta da instancia %s e um link/junction; nada foi apagado", absRoot)
	}
	server := filepath.Join(absRoot, "server")
	if entries, err := os.ReadDir(server); err == nil {
		for _, e := range entries {
			p := filepath.Join(server, e.Name())
			if depot.IsJunction(p) {
				if err := depot.RemoveJunction(p); err != nil {
					return err
				}
			}
		}
	}
	var links []string
	_ = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != absRoot && depot.IsJunction(path) {
			links = append(links, path)
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			links = append(links, path)
		}
		return nil
	})
	if len(links) > 0 {
		return cli.Codef(cli.ExitPrecondition, "a pasta da instancia ainda tem links (%s); nada foi apagado", strings.Join(links, ", "))
	}
	if err := os.RemoveAll(absRoot); err != nil {
		return fmt.Errorf("provision: apagando %s: %w", absRoot, err)
	}
	return nil
}
