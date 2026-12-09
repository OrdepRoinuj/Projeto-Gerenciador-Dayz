package backup_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// locker imita supervisor.WithStopped lendo o status do banco.
type locker struct{ st *store.Store }

func (l locker) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	inst, err := l.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	if inst.Status != "stopped" {
		return cli.Codef(cli.ExitPrecondition, "instancia precisa estar parada")
	}
	return fn(inst)
}

type env struct {
	st   *store.Store
	svc  *backup.Service
	root string
	now  time.Time
}

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o640))
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	root := filepath.Join(dir, "i1")
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "i1", Name: "i1", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: 0, GamePort: 2302,
		QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{InstanceID: "i1", Hostname: "h", AdminPasswordEnc: "x", MaxPlayers: 4}))

	mission := filepath.Join(root, "server", "mpmissions", "ord.chernarusplus")
	write(t, filepath.Join(mission, "db", "types.xml"), "<types>original</types>")
	write(t, filepath.Join(mission, "storage_1", "players.db"), "jogadores")
	write(t, filepath.Join(mission, "storage_1", "players.db-wal"), "wal")
	write(t, filepath.Join(mission, "storage_1", "data", "dynamic_000.bin"), "mundo")
	write(t, filepath.Join(root, "profiles", "ExpansionMod", "settings.json"), "{}")
	write(t, filepath.Join(root, "profiles", "DayZServer_x64_1.RPT"), "log")
	write(t, filepath.Join(root, "profiles", "crash.mdmp"), strings.Repeat("x", 100))
	write(t, filepath.Join(root, "keys_extra", "manual.bikey"), "k")
	write(t, filepath.Join(root, "configs", "serverDZ.cfg"), "hostname = \"h\";")

	e := &env{st: st, root: root, now: time.Date(2026, 11, 25, 12, 0, 0, 0, time.Local)}
	e.svc = &backup.Service{Cfg: &config.Config{LogRetentionDays: 14, WipeRetentionDays: 30}, Store: st, Lock: locker{st}, Now: func() time.Time { return e.now }}
	return e
}

func (e *env) setStatus(t *testing.T, s string) {
	_, err := e.st.Write.Exec("UPDATE instances SET status=? WHERE id='i1'", s)
	require.NoError(t, err)
}

func zipNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	zr, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer func() { _ = zr.Close() }()
	out := map[string]bool{}
	for _, f := range zr.File {
		out[f.Name] = true
	}
	return out
}

func TestCreateContentAndConsistency(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	b, err := e.svc.Create(ctx, "i1", backup.KindManual, "antes do wipe", false, "admin")
	require.NoError(t, err)
	assert.Equal(t, "consistent", b.Consistency)
	names := zipNames(t, b.Path)
	for _, n := range []string{"mission/db/types.xml", "mission/storage_1/players.db", "profiles/ExpansionMod/settings.json",
		"keys_extra/manual.bikey", "configs/serverDZ.cfg", "manifest.json"} {
		assert.True(t, names[n], n)
	}
	assert.False(t, names["profiles/DayZServer_x64_1.RPT"], "logs fora do backup")
	assert.False(t, names["profiles/crash.mdmp"], "minidumps fora do backup")

	row, err := e.st.R.GetBackup(ctx, b.ID)
	require.NoError(t, err)
	var m backup.Manifest
	require.NoError(t, json.Unmarshal([]byte(row.ManifestJson), &m))
	assert.Equal(t, "ord.chernarusplus", m.MissionFolder)
	assert.Len(t, m.Files, b.Files)
	require.NotNil(t, row.Label)

	e.setStatus(t, "running")
	_, err = e.svc.Create(ctx, "i1", backup.KindManual, "", false, "admin")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "consistente exige instancia parada")
	b, err = e.svc.Create(ctx, "i1", backup.KindManual, "", true, "admin")
	require.NoError(t, err)
	assert.Equal(t, "best_effort", b.Consistency, "--online com a instancia rodando")
}

func TestRetentionPerKind(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, _ = e.st.Write.Exec("UPDATE instances SET backup_retention=2 WHERE id='i1'")
	var paths []string
	for range 3 {
		b, err := e.svc.Create(ctx, "i1", backup.KindManual, "", false, "a")
		require.NoError(t, err)
		paths = append(paths, b.Path)
		e.now = e.now.Add(time.Minute)
	}
	list, _ := e.svc.List(ctx, "i1")
	assert.Len(t, list, 2)
	assert.NoFileExists(t, paths[0], "o mais antigo saiu pela retencao")
	for range 3 {
		_, err := e.svc.CreateLocked(ctx, "i1", backup.KindPreRestore, "", "a")
		require.NoError(t, err)
	}
	list, _ = e.svc.List(ctx, "i1")
	assert.Len(t, list, 5, "pre_restore nao entra na retencao")
}

func TestRestore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	b, err := e.svc.Create(ctx, "i1", backup.KindManual, "", false, "a")
	require.NoError(t, err)

	mission := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus")
	write(t, filepath.Join(mission, "db", "types.xml"), "<types>estragado</types>")
	require.NoError(t, os.Remove(filepath.Join(mission, "storage_1", "data", "dynamic_000.bin")))
	write(t, filepath.Join(e.root, "profiles", "DayZServer_x64_2.RPT"), "log novo")

	e.setStatus(t, "running")
	_, err = e.svc.Restore(ctx, "i1", b.ID, "a")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	e.setStatus(t, "stopped")

	pre, err := e.svc.Restore(ctx, "i1", b.ID, "a")
	require.NoError(t, err)
	assert.Equal(t, backup.KindPreRestore, pre.Kind)
	assert.Equal(t, "<types>original</types>", read(t, filepath.Join(mission, "db", "types.xml")))
	assert.Equal(t, "mundo", read(t, filepath.Join(mission, "storage_1", "data", "dynamic_000.bin")))
	assert.FileExists(t, filepath.Join(e.root, "profiles", "DayZServer_x64_2.RPT"), "logs atuais preservados")
	assert.NoDirExists(t, mission+".ord-old")

	// O pre_restore guardou o estado estragado.
	assert.True(t, zipNames(t, pre.Path)["mission/db/types.xml"])
}

func TestRestoreRejectsCorruptionAndZipSlip(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	b, err := e.svc.Create(ctx, "i1", backup.KindManual, "", false, "a")
	require.NoError(t, err)
	mission := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus")
	write(t, filepath.Join(mission, "db", "types.xml"), "<types>atual</types>")

	f, err := os.OpenFile(b.Path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, _ = f.WriteString("lixo")
	_ = f.Close()
	_, err = e.svc.Restore(ctx, "i1", b.ID, "a")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "SHA-256 do zip nao confere")
	assert.Equal(t, "<types>atual</types>", read(t, filepath.Join(mission, "db", "types.xml")), "nada mudou")

	// zip com caminho de escape, registrado no banco com o hash certo
	evil := filepath.Join(e.root, "backups", "evil.zip")
	zf, _ := os.Create(evil)
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("mission/../../../evil.txt")
	_, _ = w.Write([]byte("x"))
	mw, _ := zw.Create("manifest.json")
	_, _ = mw.Write([]byte(`{"format":1,"files":[{"path":"mission/../../../evil.txt","size":1,"sha256":"x"}]}`))
	_ = zw.Close()
	_ = zf.Close()
	sum, size := shaOf(t, evil)
	require.NoError(t, e.st.W.InsertBackup(ctx, dbq.InsertBackupParams{ID: "EVIL", InstanceID: "i1", Kind: "manual", Consistency: "consistent",
		Path: evil, SizeBytes: size, Sha256: sum, ManifestJson: "{}", CreatedBy: "x", CreatedAt: 1}))
	_, err = e.svc.Restore(ctx, "i1", "EVIL", "a")
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(e.root), "evil.txt"))
}

func shaOf(t *testing.T, path string) (string, int64) {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return sha256hex(b), int64(len(b))
}

func TestWipeWorldUndoAndRules(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	storage := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus", "storage_1")

	_, err := e.svc.Wipe(ctx, "i1", "tudo", "a")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	w, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "a")
	require.NoError(t, err)
	assert.Equal(t, "server/mpmissions/ord.chernarusplus/storage_1", w.StorageRelPath)
	assert.FileExists(t, filepath.Join(storage, "players.db"), "personagens ficam no wipe world")
	assert.FileExists(t, filepath.Join(storage, "players.db-wal"), "auxiliares do SQLite tambem")
	assert.NoDirExists(t, filepath.Join(storage, "data"))
	assert.FileExists(t, filepath.Join(w.Path, "storage_1", "data", "dynamic_000.bin"), "movido, nunca apagado")

	_, err = e.svc.WipeUndo(ctx, "i1", "a")
	require.NoError(t, err)
	assert.Equal(t, "mundo", read(t, filepath.Join(storage, "data", "dynamic_000.bin")))
	_, err = e.svc.WipeUndo(ctx, "i1", "a")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "ja desfeito")

	_, err = e.svc.Wipe(ctx, "i1", backup.WipeFull, "a")
	require.NoError(t, err)
	assert.NoDirExists(t, storage, "full move tudo")
	e.svc.CountBoot(ctx, "i1") // o servidor subiu depois do wipe
	_, err = e.svc.WipeUndo(ctx, "i1", "a")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "boots_after > 0 bloqueia o undo")
	assert.Contains(t, err.Error(), "estado novo")

	e.setStatus(t, "running")
	_, err = e.svc.Wipe(ctx, "i1", backup.WipeFull, "a")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
}

func TestCleanup(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	prof := filepath.Join(e.root, "profiles")
	old := e.now.Add(-20 * 24 * time.Hour)
	for i, n := range []string{"DayZServer_x64_a.RPT", "DayZServer_x64_b.RPT", "script_a.log"} {
		p := filepath.Join(prof, n)
		write(t, p, "log")
		ts := old.Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(p, ts, ts))
	}
	recent := filepath.Join(prof, "DayZServer_x64_1.RPT")
	require.NoError(t, os.Chtimes(recent, e.now, e.now))

	// dois wipes antigos: o mais recente fica sempre
	_, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "a")
	require.NoError(t, err)
	e.now = e.now.Add(time.Hour)
	write(t, filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus", "storage_1", "data", "x.bin"), "y")
	w2, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "a")
	require.NoError(t, err)
	e.now = e.now.Add(40 * 24 * time.Hour)

	dry, err := e.svc.Cleanup(ctx, "i1", backup.Categories{}, true)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(prof, "crash.mdmp"), "dry-run nao apaga")

	res, err := e.svc.Cleanup(ctx, "i1", backup.Categories{}, false)
	require.NoError(t, err)
	assert.Equal(t, len(dry.Items), len(res.Items))
	cats := map[string]int{}
	for _, it := range res.Items {
		cats[it.Category]++
	}
	assert.Equal(t, 2, cats["logs"], "os dois RPT antigos; o script_*.log e o unico do tipo e fica")
	assert.Equal(t, 1, cats["dumps"])
	assert.Equal(t, 1, cats["wipes"])
	assert.FileExists(t, filepath.Join(prof, "script_a.log"), "o mais recente de cada tipo fica, mesmo antigo")
	assert.DirExists(t, w2.Path, "o snapshot de wipe mais recente fica")
	assert.Positive(t, res.Freed)
}

func TestCleanupDynamicRetentionPauseAndRace(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	pol := store.NewOperationalPolicies(e.st, e.svc.Cfg)
	require.NoError(t, pol.Load(ctx))
	e.svc.Policies = pol

	prof := filepath.Join(e.root, "profiles")
	recent := filepath.Join(prof, "DayZServer_x64_1.RPT")
	require.NoError(t, os.Chtimes(recent, e.now, e.now))
	// Log com 5 dias de idade: mantido no padrao (14d), removido quando log_retention_days=2.
	midLog := filepath.Join(prof, "DayZServer_x64_mid.RPT")
	write(t, midLog, "log-5d")
	fiveDaysAgo := e.now.Add(-5 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(midLog, fiveDaysAgo, fiveDaysAgo))

	// Dois wipes: o mais antigo com 10 dias (mantido no padrao de 30d, removido com wipe_retention_days=5).
	w1, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "a")
	require.NoError(t, err)
	e.now = e.now.Add(2 * time.Hour)
	write(t, filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus", "storage_1", "data", "x.bin"), "y")
	w2, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "a")
	require.NoError(t, err)
	e.now = e.now.Add(10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(recent, e.now, e.now))
	require.NoError(t, os.Chtimes(midLog, e.now.Add(-5*24*time.Hour), e.now.Add(-5*24*time.Hour)))

	// Com padrao (14d / 30d), dry-run nao remove o log de 5d nem o wipe de 10d.
	dry, err := e.svc.Cleanup(ctx, "i1", backup.Categories{Logs: true, Wipes: true}, true)
	require.NoError(t, err)
	assert.Empty(t, dry.Items)

	// Override dinamico para 2d / 5d passa a selecionar ambos sem reiniciar o daemon.
	logDays, wipeDays := int64(2), int64(5)
	_, _, err = pol.Update(ctx, store.OperationalPoliciesPatch{
		LogRetentionDays:  &logDays,
		WipeRetentionDays: &wipeDays,
	}, "owner")
	require.NoError(t, err)

	// Se o subsistema de manutencao estiver pausado, RunScheduled nao executa limpeza nem com politica alterada.
	e.svc.SetPaused(true)
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		e.svc.RunScheduled(rctx, 10*time.Millisecond)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	assert.FileExists(t, midLog, "subsistema pausado nao executa limpeza agendada")
	assert.DirExists(t, w1.Path, "subsistema pausado nao remove wipes")
	e.svc.SetPaused(false)

	// Concorrencia sob -race: dry-run Cleanup enquanto politicas sao atualizadas/resetadas.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 20 {
			l := int64(1 + (i % 10))
			w := int64(1 + (i % 20))
			_, _, uerr := pol.Update(ctx, store.OperationalPoliciesPatch{
				LogRetentionDays:  &l,
				WipeRetentionDays: &w,
			}, "owner")
			assert.NoError(t, uerr)
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			_, cerr := e.svc.Cleanup(ctx, "i1", backup.Categories{Logs: true, Wipes: true}, true)
			assert.NoError(t, cerr)
		}
	}()
	wg.Wait()

	// Reaplica 2d / 5d e executa limpeza real.
	_, _, err = pol.Update(ctx, store.OperationalPoliciesPatch{
		LogRetentionDays:  &logDays,
		WipeRetentionDays: &wipeDays,
	}, "owner")
	require.NoError(t, err)
	res, err := e.svc.Cleanup(ctx, "i1", backup.Categories{Logs: true, Wipes: true}, false)
	require.NoError(t, err)
	assert.Len(t, res.Items, 2)
	assert.NoFileExists(t, midLog)
	assert.NoDirExists(t, w1.Path)
	assert.DirExists(t, w2.Path, "wipe mais recente permanece protegido")
}

func TestWipeWorldPartialFailureRollsBackAndMarksFailed(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	storage := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus", "storage_1")
	write(t, filepath.Join(storage, "z_extra", "state.bin"), "estado-extra")

	// Simula falha no 2o os.Rename durante wipe world (ex.: bloqueio de antivirus no Windows).
	renameCalls := 0
	e.svc.SetRenameForTest(func(oldpath, newpath string) error {
		renameCalls++
		if renameCalls == 2 {
			return errors.New("simulado: arquivo bloqueado por antivirus")
		}
		return os.Rename(oldpath, newpath)
	})
	defer e.svc.SetRenameForTest(nil)

	_, err := e.svc.Wipe(ctx, "i1", backup.WipeWorld, "admin")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bloqueado")

	// Todos os arquivos ja movidos foram restaurados para storage_1 e players.db segue intacto.
	assert.Equal(t, "mundo", read(t, filepath.Join(storage, "data", "dynamic_000.bin")))
	assert.Equal(t, "estado-extra", read(t, filepath.Join(storage, "z_extra", "state.bin")))
	assert.Equal(t, "jogadores", read(t, filepath.Join(storage, "players.db")))

	// O registro de diario ficou marcado como 'failed' e WipeUndo nao pode desfaze-lo.
	wipes, err := e.st.R.ListWipes(ctx, "i1")
	require.NoError(t, err)
	require.Len(t, wipes, 1)
	assert.Equal(t, backup.WipeStatusFailed, wipes[0].Status)
	assert.NoDirExists(t, wipes[0].Path)

	_, err = e.svc.WipeUndo(ctx, "i1", "admin")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
}

func TestRecoverWipesOnBoot(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	storage := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus", "storage_1")
	write(t, filepath.Join(storage, "z_extra", "state.bin"), "estado-extra")

	// 1. Wipe world interrompido no meio: 'data' ja movida para o snapshot, 'z_extra' ainda em storage_1.
	snapPartial := filepath.Join(e.root, "wipes", "20261208-partial")
	targetPartial := filepath.Join(snapPartial, "storage_1")
	require.NoError(t, os.MkdirAll(targetPartial, 0o750))
	require.NoError(t, os.Rename(filepath.Join(storage, "data"), filepath.Join(targetPartial, "data")))
	require.NoError(t, e.st.W.InsertWipe(ctx, dbq.InsertWipeParams{
		ID: "WIPE_PARTIAL", InstanceID: "i1", Mode: backup.WipeWorld,
		StorageRelPath: "server/mpmissions/ord.chernarusplus/storage_1",
		Path:           snapPartial, SizeBytes: 0, Status: backup.WipeStatusInProgress,
		CreatedBy: "admin", CreatedAt: 1000,
	}))

	require.NoError(t, e.svc.RecoverWipes(ctx))
	assert.Equal(t, "mundo", read(t, filepath.Join(storage, "data", "dynamic_000.bin")), "pasta parcialmente movida deve voltar para storage_1")
	assert.Equal(t, "estado-extra", read(t, filepath.Join(storage, "z_extra", "state.bin")))
	assert.NoDirExists(t, snapPartial)

	wipes, err := e.st.R.ListWipes(ctx, "i1")
	require.NoError(t, err)
	require.Len(t, wipes, 1)
	assert.Equal(t, backup.WipeStatusFailed, wipes[0].Status)

	// 2. Wipe full que concluiu no disco antes da queda de energia: RecoverWipes finaliza como 'completed'.
	snapFull := filepath.Join(e.root, "wipes", "20261208-full")
	targetFull := filepath.Join(snapFull, "storage_1")
	require.NoError(t, os.MkdirAll(snapFull, 0o750))
	require.NoError(t, os.Rename(storage, targetFull))
	require.NoError(t, e.st.W.InsertWipe(ctx, dbq.InsertWipeParams{
		ID: "WIPE_FULL_DONE", InstanceID: "i1", Mode: backup.WipeFull,
		StorageRelPath: "server/mpmissions/ord.chernarusplus/storage_1",
		Path:           snapFull, SizeBytes: 0, Status: backup.WipeStatusInProgress,
		CreatedBy: "admin", CreatedAt: 2000,
	}))

	require.NoError(t, e.svc.RecoverWipes(ctx))
	latest, err := e.st.R.LatestWipe(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "WIPE_FULL_DONE", latest.ID)
	assert.Equal(t, backup.WipeStatusCompleted, latest.Status)
	assert.Positive(t, latest.SizeBytes)
}

func TestSwapDirProtectsOrphanOldAndRestoreRollsBackOnPromotionFailure(t *testing.T) {
	// 1. swapDir quando dst NAO existe e dst.ord-old EXISTE: nunca apagar .ord-old (protege unica copia).
	tmp := t.TempDir()
	src := filepath.Join(tmp, "staging", "mission")
	dst := filepath.Join(tmp, "mission")
	old := dst + ".ord-old"
	write(t, filepath.Join(src, "types.xml"), "<new/>")
	write(t, filepath.Join(old, "types.xml"), "<unica-copia-anterior/>")

	err := backup.SwapDirForTest(src, dst)
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Equal(t, "<unica-copia-anterior/>", read(t, filepath.Join(old, "types.xml")), "dst.ord-old nao pode ser apagado quando dst nao existe")
	assert.Equal(t, "<new/>", read(t, filepath.Join(src, "types.xml")))
	assert.NoDirExists(t, dst)

	// 2. Restore em 2 fases: se a promocao de keys_extra falhar depois que mission foi promovida,
	// ambos (mission e keys_extra) sofrem rollback completo para o estado original.
	e := setup(t)
	ctx := context.Background()
	b, err := e.svc.Create(ctx, "i1", backup.KindManual, "base", false, "a")
	require.NoError(t, err)

	mission := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus")
	keysExtra := filepath.Join(e.root, "keys_extra")
	write(t, filepath.Join(mission, "db", "types.xml"), "<types>atual-antes-restore</types>")
	write(t, filepath.Join(keysExtra, "manual.bikey"), "chave-atual")

	// Fase 1: 2 renames (mission -> .ord-old, keys_extra -> .ord-old).
	// Fase 2: 3o rename promove staging/mission -> mission; 4o rename promove staging/keys_extra -> keys_extra (falha!).
	calls := 0
	e.svc.SetRenameForTest(func(oldpath, newpath string) error {
		calls++
		if calls == 4 {
			return errors.New("simulado: falha ao promover keys_extra")
		}
		return os.Rename(oldpath, newpath)
	})
	defer e.svc.SetRenameForTest(nil)

	_, err = e.svc.Restore(ctx, "i1", b.ID, "a")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keys_extra")

	assert.Equal(t, "<types>atual-antes-restore</types>", read(t, filepath.Join(mission, "db", "types.xml")), "mission restaurada no rollback")
	assert.Equal(t, "chave-atual", read(t, filepath.Join(keysExtra, "manual.bikey")), "keys_extra restaurado no rollback")
	assert.NoDirExists(t, mission+".ord-old")
	assert.NoDirExists(t, keysExtra+".ord-old")
}

func TestCreateStreamsSHA256MatchesDiskAndRestores(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	b, err := e.svc.Create(ctx, "i1", backup.KindManual, "stream-hash", false, "admin")
	require.NoError(t, err)
	assert.NoFileExists(t, b.Path+".tmp", "arquivo temporario deve ser promovido atomicamente")

	row, err := e.st.R.GetBackup(ctx, b.ID)
	require.NoError(t, err)

	diskSum, diskSize := shaOf(t, b.Path)
	assert.Equal(t, diskSum, row.Sha256, "SHA-256 calculado em fluxo deve coincidir exatamente com o .zip final em disco")
	assert.Equal(t, diskSize, row.SizeBytes, "tamanho em bytes gravado no banco deve coincidir com o .zip final")
	assert.Equal(t, diskSize, b.SizeBytes)

	// Confirma que Restore valida o SHA-256 gravado e restaura o conteudo original.
	mission := filepath.Join(e.root, "server", "mpmissions", "ord.chernarusplus")
	write(t, filepath.Join(mission, "db", "types.xml"), "<types>alterado</types>")
	pre, err := e.svc.Restore(ctx, "i1", b.ID, "admin")
	require.NoError(t, err)
	assert.Equal(t, "<types>original</types>", read(t, filepath.Join(mission, "db", "types.xml")))

	// O pre_restore tambem deve ter SHA-256 e tamanho exatos em disco.
	preRow, err := e.st.R.GetBackup(ctx, pre.ID)
	require.NoError(t, err)
	preSum, preSize := shaOf(t, pre.Path)
	assert.Equal(t, preSum, preRow.Sha256)
	assert.Equal(t, preSize, preRow.SizeBytes)
}
