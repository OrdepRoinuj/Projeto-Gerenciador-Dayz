// Package backup cuida de backups, restore, wipe reversivel e limpeza de disco (spec §5.7, §5.8, §5.9).
package backup

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Tipos de backup (backups.kind).
const (
	KindPreUpdate  = "pre_update"
	KindPreRestore = "pre_restore"
	KindManual     = "manual"
	KindScheduled  = "scheduled"
)

// Locker da acesso exclusivo a uma instancia parada (supervisor.WithStopped).
type Locker interface {
	WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error
}

// Service implementa as operacoes.
type Service struct {
	Cfg      *config.Config
	Store    *store.Store
	Policies *store.OperationalPolicies // opcional: leitura dinamica de log_retention_days e wipe_retention_days
	Lock     Locker
	Log      *slog.Logger
	Now      func() time.Time

	paused   atomic.Bool
	draining atomic.Bool
	renameFn func(oldpath, newpath string) error // opcional em testes para simular falha de os.Rename
}

func (s *Service) rename(oldpath, newpath string) error {
	if s.renameFn != nil {
		return s.renameFn(oldpath, newpath)
	}
	return os.Rename(oldpath, newpath)
}

func (s *Service) logRetentionDays() int {
	if s.Policies != nil {
		return max(s.Policies.LogRetentionDays(), 1)
	}
	if s.Cfg != nil && s.Cfg.LogRetentionDays > 0 {
		return s.Cfg.LogRetentionDays
	}
	return int(store.DefaultLogRetentionDays)
}

func (s *Service) wipeRetentionDays() int {
	if s.Policies != nil {
		return max(s.Policies.WipeRetentionDays(), 1)
	}
	if s.Cfg != nil && s.Cfg.WipeRetentionDays > 0 {
		return s.Cfg.WipeRetentionDays
	}
	return int(store.DefaultWipeRetentionDays)
}

// SetPaused pausa ou retoma backups agendados e limpezas diarias sem cancelar execucoes em curso.
func (s *Service) SetPaused(p bool) { s.paused.Store(p) }

// Paused informa se os backups agendados e limpezas diarias estao pausados.
func (s *Service) Paused() bool { return s.paused.Load() }

// Drain entra em modo de drenagem (PRESHUTDOWN): impede novos backups agendados e limpezas (C1).
func (s *Service) Drain() {
	s.draining.Store(true)
	s.paused.Store(true)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log.With("component", "backup")
}

func precondition(format string, a ...any) error {
	return cli.Codef(cli.ExitPrecondition, format, a...)
}

// Manifest descreve o conteudo de um backup (manifest.json dentro do zip).
type Manifest struct {
	Format        int            `json:"format"`
	Instance      string         `json:"instance"`
	Kind          string         `json:"kind"`
	Consistency   string         `json:"consistency"`
	CreatedAt     int64          `json:"created_at"`
	ServerAppID   int64          `json:"server_app_id"`
	ServerBuildID *string        `json:"server_build_id"`
	MissionFolder string         `json:"mission_folder"`
	InstanceIDCfg int64          `json:"instance_id_cfg"`
	Mods          []ManifestMod  `json:"mods"`
	Files         []ManifestFile `json:"files"`
	Skipped       []string       `json:"skipped"` // arquivos em uso num backup online
}

type ManifestMod struct {
	WorkshopID string  `json:"workshop_id"`
	Type       string  `json:"type"`
	Version    *string `json:"version"`
}

type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Backup e o resultado de Create.
type Backup struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Consistency string `json:"consistency"`
	Path        string `json:"path"`
	SizeBytes   int64  `json:"size_bytes"`
	Files       int    `json:"files"`
	Skipped     int    `json:"skipped"`
}

// Extensoes fora do backup de profiles/ (minidumps podem passar de 1 GB).
var profileExcluded = []string{".rpt", ".log", ".adm", ".mdmp", ".bidmp"}

// Create faz um backup. Sem online exige a instancia parada (consistente); online grava
// best_effort se ela estiver rodando.
func (s *Service) Create(ctx context.Context, id, kind, label string, online bool, by string) (Backup, error) {
	if online {
		inst, err := s.Store.R.GetInstance(ctx, id)
		if err != nil {
			return Backup{}, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id)
		}
		consistency := "consistent"
		if inst.Status != "stopped" && inst.Status != "crashed" && inst.Status != "crash_loop" {
			consistency = "best_effort"
		}
		return s.create(ctx, inst, kind, label, consistency, by)
	}
	var out Backup
	err := s.Lock.WithStopped(ctx, id, func(inst dbq.Instance) error {
		var err error
		out, err = s.create(ctx, inst, kind, label, "consistent", by)
		return err
	})
	return out, err
}

// CreateLocked faz um backup consistente quando o chamador ja segura a trava com a instancia parada
// (ex.: pre_update dentro do restart do apply_update).
func (s *Service) CreateLocked(ctx context.Context, id, kind, label, by string) (Backup, error) {
	inst, err := s.Store.R.GetInstance(ctx, id)
	if err != nil {
		return Backup{}, err
	}
	return s.create(ctx, inst, kind, label, "consistent", by)
}

func (s *Service) create(ctx context.Context, inst dbq.Instance, kind, label, consistency, by string) (Backup, error) {
	cfg, err := s.Store.R.GetServerCfg(ctx, inst.ID)
	if err != nil {
		return Backup{}, err
	}
	mods, err := s.Store.R.ListEnabledMods(ctx, inst.ID)
	if err != nil {
		return Backup{}, err
	}
	m := Manifest{Format: 1, Instance: inst.ID, Kind: kind, Consistency: consistency, CreatedAt: s.now().UnixMilli(),
		ServerAppID: inst.ServerAppID, ServerBuildID: inst.ServerBuildID, MissionFolder: inst.MissionFolder,
		InstanceIDCfg: cfg.InstanceIDCfg, Mods: []ManifestMod{}, Files: []ManifestFile{}, Skipped: []string{}}
	for _, md := range mods {
		m.Mods = append(m.Mods, ManifestMod{WorkshopID: md.WorkshopID, Type: md.ModType, Version: md.ActiveVersion})
	}

	dir := filepath.Join(inst.RootPath, "backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Backup{}, err
	}
	id := jobs.NewID()
	final := filepath.Join(dir, id+".zip")
	tmp := final + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return Backup{}, err
	}
	hasher := sha256.New()
	var written byteCounter
	zw := zip.NewWriter(io.MultiWriter(f, hasher, &written))
	fail := func(err error) (Backup, error) {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(tmp)
		return Backup{}, err
	}

	sources := []struct {
		prefix, dir string
		skip        func(rel string) bool
	}{
		{"mission", filepath.Join(inst.RootPath, "server", "mpmissions", inst.MissionFolder), nil},
		{"profiles", filepath.Join(inst.RootPath, "profiles"), func(rel string) bool {
			ext := strings.ToLower(filepath.Ext(rel))
			for _, x := range profileExcluded {
				if ext == x {
					return true
				}
			}
			return false
		}},
		{"keys_extra", filepath.Join(inst.RootPath, "keys_extra"), nil},
	}
	for _, src := range sources {
		if err := addTree(ctx, zw, src.prefix, src.dir, src.skip, &m); err != nil {
			return fail(err)
		}
	}
	if err := addFile(zw, "configs/serverDZ.cfg", filepath.Join(inst.RootPath, "configs", "serverDZ.cfg"), &m); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.Skipped = append(m.Skipped, "configs/serverDZ.cfg")
	}
	mj, _ := json.MarshalIndent(m, "", "  ")
	w, err := zw.Create("manifest.json")
	if err != nil {
		return fail(err)
	}
	if _, err := w.Write(mj); err != nil {
		return fail(err)
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return Backup{}, err
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	size := int64(written)
	var lbl *string
	if label != "" {
		lbl = &label
	}
	if err := s.Store.W.InsertBackup(ctx, dbq.InsertBackupParams{ID: id, InstanceID: inst.ID, Kind: kind, Consistency: consistency,
		Label: lbl, Path: final, SizeBytes: size, Sha256: sum, ManifestJson: string(mj), CreatedBy: by, CreatedAt: m.CreatedAt}); err != nil {
		_ = os.Remove(final)
		return Backup{}, err
	}
	s.log().Info("backup criado", "instance", inst.ID, "kind", kind, "consistency", consistency, "files", len(m.Files), "size", size)
	s.prune(ctx, inst, kind)
	return Backup{ID: id, Kind: kind, Consistency: consistency, Path: final, SizeBytes: size, Files: len(m.Files), Skipped: len(m.Skipped)}, nil
}

// prune aplica a retencao por tipo (backup_retention); pre_restore so sai manualmente (spec §5.7).
func (s *Service) prune(ctx context.Context, inst dbq.Instance, kind string) {
	if kind == KindPreRestore || inst.BackupRetention < 1 {
		return
	}
	list, err := s.Store.R.ListBackupsOfKind(ctx, dbq.ListBackupsOfKindParams{InstanceID: inst.ID, Kind: kind})
	if err != nil {
		return
	}
	for i := int(inst.BackupRetention); i < len(list); i++ {
		_ = os.Remove(list[i].Path)
		_ = s.Store.W.DeleteBackup(ctx, list[i].ID)
		s.log().Info("backup removido pela retencao", "instance", inst.ID, "id", list[i].ID)
	}
}

func addTree(ctx context.Context, zw *zip.Writer, prefix, dir string, skip func(string) bool, m *Manifest) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		if skip != nil && skip(rel) {
			return nil
		}
		if err := addFile(zw, prefix+"/"+rel, path, m); err != nil {
			m.Skipped = append(m.Skipped, prefix+"/"+rel) // arquivo em uso num backup online
		}
		return nil
	})
}

func addFile(zw *zip.Writer, name, path string, m *Manifest) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: st.ModTime()}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), f)
	if err != nil {
		return err
	}
	m.Files = append(m.Files, ManifestFile{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	return nil
}

type byteCounter int64

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

func fileSHA(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// List devolve os backups da instancia, do mais novo ao mais antigo.
func (s *Service) List(ctx context.Context, id string) ([]dbq.Backup, error) {
	return s.Store.R.ListBackups(ctx, id)
}

// Restore restaura um backup com a instancia parada, criando antes um pre_restore (spec §5.7).
// Os arquivos sao extraidos e conferidos (SHA-256 do manifest) numa area temporaria antes de trocar
// qualquer coisa; serverDZ.cfg nao e restaurado porque e regerado do banco a cada boot.
func (s *Service) Restore(ctx context.Context, id, backupID, by string) (Backup, error) {
	b, err := s.Store.R.GetBackup(ctx, backupID)
	if err != nil || b.InstanceID != id {
		return Backup{}, cli.Codef(cli.ExitUsage, "backup %s nao existe para a instancia %s", backupID, id)
	}
	var pre Backup
	err = s.Lock.WithStopped(ctx, id, func(inst dbq.Instance) error {
		if sum, _, err := fileSHA(b.Path); err != nil || sum != b.Sha256 {
			return precondition("o arquivo do backup %s esta ausente ou corrompido (SHA-256 nao confere)", backupID)
		}
		staging := filepath.Join(inst.RootPath, "backups", ".restore-"+backupID)
		_ = os.RemoveAll(staging)
		defer func() { _ = os.RemoveAll(staging) }()
		if err := extractVerified(b.Path, staging); err != nil {
			return err
		}
		pre, err = s.create(ctx, inst, KindPreRestore, "antes do restore de "+backupID, "consistent", by)
		if err != nil {
			return fmt.Errorf("criando o pre_restore: %w", err)
		}
		mission := filepath.Join(inst.RootPath, "server", "mpmissions", inst.MissionFolder)
		swaps := []dirSwap{
			{src: filepath.Join(staging, "mission"), dst: mission},
			{src: filepath.Join(staging, "keys_extra"), dst: filepath.Join(inst.RootPath, "keys_extra")},
		}
		if err := swapDirs(swaps, s.rename); err != nil {
			return fmt.Errorf("restaurando diretorios do backup: %w", err)
		}
		// profiles/: sobrescreve os arquivos do backup e preserva logs e o resto.
		if err := mergeDir(filepath.Join(staging, "profiles"), filepath.Join(inst.RootPath, "profiles")); err != nil {
			return fmt.Errorf("restaurando profiles: %w", err)
		}
		s.log().Info("backup restaurado", "instance", id, "backup", backupID, "pre_restore", pre.ID)
		return nil
	})
	return pre, err
}

// extractVerified extrai o zip conferindo caminhos (sem zip-slip) e o SHA-256 de cada arquivo.
func extractVerified(zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	var m Manifest
	want := map[string]string{}
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = json.NewDecoder(rc).Decode(&m)
		_ = rc.Close()
		if err != nil {
			return fmt.Errorf("manifest.json invalido: %w", err)
		}
	}
	if m.Format != 1 {
		return precondition("backup sem manifest.json valido")
	}
	for _, mf := range m.Files {
		want[mf.Path] = mf.SHA256
	}
	allowed := []string{"mission/", "profiles/", "keys_extra/", "configs/"}
	for _, f := range zr.File {
		if f.Name == "manifest.json" || strings.HasSuffix(f.Name, "/") {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(f.Name))
		ok := false
		for _, p := range allowed {
			if strings.HasPrefix(clean, p) {
				ok = true
			}
		}
		if !ok || strings.Contains(clean, "..") || filepath.IsAbs(clean) || strings.Contains(clean, ":") {
			return precondition("entrada invalida no backup: %q", f.Name)
		}
		exp, listed := want[f.Name]
		if !listed {
			return precondition("arquivo %s fora do manifest", f.Name)
		}
		if strings.HasPrefix(clean, "configs/") {
			continue // regerado do banco no boot
		}
		target := filepath.Join(dst, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			_ = rc.Close()
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(rc, 8<<30))
		_ = rc.Close()
		cerr := out.Close()
		if err != nil || cerr != nil {
			return errors.Join(err, cerr)
		}
		if hex.EncodeToString(h.Sum(nil)) != exp {
			return precondition("SHA-256 de %s nao confere com o manifest; restore abortado sem alterar nada", f.Name)
		}
	}
	return nil
}

type dirSwap struct {
	src string
	dst string
}

type activeSwap struct {
	src       string
	dst       string
	old       string
	dstExists bool
	oldExists bool
}

// swapDir troca dst por src (se src existir), guardando o antigo em dst.ord-old ate a troca
// terminar. Nunca executa RemoveAll(dst.ord-old) se dst nao existir (C5).
func swapDir(src, dst string) error {
	return swapDirs([]dirSwap{{src: src, dst: dst}}, os.Rename)
}

// swapDirs executa troca segura em 2 fases sobre todos os pares ativos (onde src existe):
//   - Pre-checagem: recusa operar se dst nao existe mas dst.ord-old existe (protege a unica copia
//     restante apos queda numa troca anterior).
//   - Fase 1: renomeia todos os dst existentes para <dst>.ord-old (em erro, desfaz os ja movidos).
//   - Fase 2: promove todos os src de staging para dst (em erro, devolve todos os promovidos para
//     staging e restaura todos os .ord-old para dst).
//   - Limpeza: so remove os .ord-old criados na fase 1 apos todas as promocoes terem sucesso.
func swapDirs(pairs []dirSwap, rename func(oldpath, newpath string) error) error {
	if rename == nil {
		rename = os.Rename
	}
	active := make([]activeSwap, 0, len(pairs))
	for _, p := range pairs {
		if _, err := os.Stat(p.src); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		old := p.dst + ".ord-old"
		_, dstErr := os.Stat(p.dst)
		dstExists := dstErr == nil
		if dstErr != nil && !errors.Is(dstErr, fs.ErrNotExist) {
			return dstErr
		}
		_, oldErr := os.Stat(old)
		oldExists := oldErr == nil
		if oldErr != nil && !errors.Is(oldErr, fs.ErrNotExist) {
			return oldErr
		}
		// Protecao C5: nunca apagar .ord-old quando dst nao existe (unica copia apos queda anterior).
		if !dstExists && oldExists {
			return precondition("destino %s ausente com copia anterior em %s; recupere ou remova %s antes de restaurar", p.dst, old, old)
		}
		active = append(active, activeSwap{
			src:       p.src,
			dst:       p.dst,
			old:       old,
			dstExists: dstExists,
			oldExists: oldExists,
		})
	}
	if len(active) == 0 {
		return nil
	}

	// Fase 1: move todos os destinos existentes para <dst>.ord-old.
	backedUp := make([]activeSwap, 0, len(active))
	for _, a := range active {
		if err := os.MkdirAll(filepath.Dir(a.dst), 0o750); err != nil {
			rollbackSwapPhase1(backedUp)
			return err
		}
		if !a.dstExists {
			continue
		}
		if a.oldExists {
			// Seguro: dst existe e contem os dados atuais.
			if err := os.RemoveAll(a.old); err != nil {
				rollbackSwapPhase1(backedUp)
				return err
			}
		}
		if err := rename(a.dst, a.old); err != nil {
			rollbackSwapPhase1(backedUp)
			return err
		}
		backedUp = append(backedUp, a)
	}

	// Fase 2: promove todos os diretorios de staging para os destinos finais.
	promoted := make([]activeSwap, 0, len(active))
	for _, a := range active {
		if err := rename(a.src, a.dst); err != nil {
			// Rollback completo: devolve os ja promovidos para staging e restaura todos os .ord-old.
			for i := len(promoted) - 1; i >= 0; i-- {
				_ = os.Rename(promoted[i].dst, promoted[i].src)
			}
			rollbackSwapPhase1(backedUp)
			return err
		}
		promoted = append(promoted, a)
	}

	// Limpeza: apenas apos todas as promocoes terem sucesso.
	for _, b := range backedUp {
		if err := os.RemoveAll(b.old); err != nil {
			return err
		}
	}
	return nil
}

func rollbackSwapPhase1(backedUp []activeSwap) {
	for i := len(backedUp) - 1; i >= 0; i-- {
		_ = os.Rename(backedUp[i].old, backedUp[i].dst)
	}
}

func mergeDir(src, dst string) error {
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		_ = os.Remove(target)
		return os.Rename(path, target) //nolint:gosec // src e a area de staging do ToxicLoopZ, extraida so com arquivos regulares do zip verificado
	})
}
