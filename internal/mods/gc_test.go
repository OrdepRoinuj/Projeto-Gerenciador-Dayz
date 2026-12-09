package mods_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestDepotGC(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()
	e.cfg.DepotKeepVersions = 1
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('111', 'CF', 'steam')`)
	require.NoError(t, err)
	for i, v := range []string{"1", "2", "3", "4"} {
		dir := depot.VersionDir(e.cfg.DepotDir, "111", v)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x.pbo"), []byte(v), 0o640))
		_, err := e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('111', ?, ?, 1, 'h', ?)`, v, dir, i+1)
		require.NoError(t, err)
	}
	// "1" ativa numa instancia, "2" fixada em outra, "4" e a mais recente (KEEP=1): sobra so a "3".
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','111','mod',1,1,'1')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version, pinned_version) VALUES ('enoch_1','111','mod',1,1,'4','2')`)
	require.NoError(t, err)

	st, err := e.m.DepotStatus(ctx)
	require.NoError(t, err)
	require.Len(t, st, 4)

	dry, err := e.m.GC(ctx, true)
	require.NoError(t, err)
	require.Len(t, dry, 1)
	assert.Equal(t, "3", dry[0].Version)
	assert.DirExists(t, depot.VersionDir(e.cfg.DepotDir, "111", "3"), "dry-run nao apaga")

	done, err := e.m.GC(ctx, false)
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.NoDirExists(t, depot.VersionDir(e.cfg.DepotDir, "111", "3"))
	for _, v := range []string{"1", "2", "4"} {
		assert.DirExists(t, depot.VersionDir(e.cfg.DepotDir, "111", v), "versao em uso ou recente fica")
	}
	vs, _ := e.m.Versions(ctx, "111")
	assert.Len(t, vs, 3)
}

func TestDepotGCDynamicPolicyAndRace(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()
	e.cfg.DepotKeepVersions = 2
	pol := store.NewOperationalPolicies(e.st, e.cfg)
	require.NoError(t, pol.Load(ctx))
	e.m.Policies = pol

	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('222', 'DABS', 'steam')`)
	require.NoError(t, err)
	for i, v := range []string{"1", "2", "3"} {
		dir := depot.VersionDir(e.cfg.DepotDir, "222", v)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x.pbo"), []byte(v), 0o640))
		_, err := e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('222', ?, ?, 1, 'h', ?)`, v, dir, i+1)
		require.NoError(t, err)
	}

	// Com padrao=2, apenas a versao "1" (3a mais nova) e candidata a coleta.
	dry, err := e.m.GC(ctx, true)
	require.NoError(t, err)
	require.Len(t, dry, 1)
	assert.Equal(t, "1", dry[0].Version)

	// Override para keep=1 passa a coletar "2" e "1" sem reiniciar o servico.
	keepOne := int64(1)
	_, _, err = pol.Update(ctx, store.OperationalPoliciesPatch{DepotKeepVersions: &keepOne}, "owner")
	require.NoError(t, err)
	dry, err = e.m.GC(ctx, true)
	require.NoError(t, err)
	require.Len(t, dry, 2)

	// Concorrencia sob -race: atualizacoes de politica enquanto DepotStatus le dinamicamente.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 25 {
			k := int64(1 + (i % 3))
			_, _, uerr := pol.Update(ctx, store.OperationalPoliciesPatch{DepotKeepVersions: &k}, "owner")
			assert.NoError(t, uerr)
		}
	}()
	go func() {
		defer wg.Done()
		for range 25 {
			_, serr := e.m.DepotStatus(ctx)
			assert.NoError(t, serr)
		}
	}()
	wg.Wait()

	// Restaurar para o padrao volta para keep=2.
	_, _, err = pol.Reset(ctx, store.PolicyDepotKeepVersions)
	require.NoError(t, err)
	dry, err = e.m.GC(ctx, true)
	require.NoError(t, err)
	require.Len(t, dry, 1)
}

func TestDeleteModRulesAndJunctionSafety(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()

	// 1. Mod vinculado a instancia -> 409 (ExitConflict) sem apagar nada.
	vLinked := depot.VersionDir(e.cfg.DepotDir, "333", "1")
	require.NoError(t, os.MkdirAll(vLinked, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(vLinked, "a.pbo"), []byte("data"), 0o640))
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('333', 'Linked', 'steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('333', '1', ?, 10, 'h', 1)`, vLinked)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('chernarus_1', '333', 'mod', 1, 0, 1, '1')`)
	require.NoError(t, err)

	_, err = e.m.DeleteMod(ctx, "333")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.DirExists(t, vLinked)

	// 2. Mod sem registro em instance_mods, mas com junction NTFS ativa em server\ -> 409 (ExitConflict) sem apagar nada.
	vJunc := depot.VersionDir(e.cfg.DepotDir, "444", "1")
	require.NoError(t, os.MkdirAll(vJunc, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(vJunc, "b.pbo"), []byte("data"), 0o640))
	_, err = e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('444', 'Junctioned', 'steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('444', '1', ?, 20, 'h', 1)`, vJunc)
	require.NoError(t, err)

	inst, err := e.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	srvDir := filepath.Join(inst.RootPath, "server")
	require.NoError(t, os.MkdirAll(srvDir, 0o750))
	juncLink := filepath.Join(srvDir, "@Junctioned")
	require.NoError(t, depot.CreateJunction(juncLink, vJunc))
	t.Cleanup(func() { _ = depot.RemoveJunction(juncLink) })

	_, err = e.m.DeleteMod(ctx, "444")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.DirExists(t, vJunc)

	// Remove a junction e agora o mod pode ser excluido com sucesso.
	require.NoError(t, depot.RemoveJunction(juncLink))
	res, err := e.m.DeleteMod(ctx, "444")
	require.NoError(t, err)
	assert.Equal(t, "444", res.WorkshopID)
	assert.Equal(t, 1, res.VersionsRemoved)
	assert.Equal(t, int64(20), res.FreedBytes)
	assert.NoDirExists(t, filepath.Join(e.cfg.DepotDir, "mods", "444"))

	// 3. Mod com job download_mod pendente na fila -> 409 (ExitConflict).
	vQueued := depot.VersionDir(e.cfg.DepotDir, "555", "1")
	require.NoError(t, os.MkdirAll(vQueued, 0o750))
	_, err = e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('555', 'Queued', 'steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('555', '1', ?, 30, 'h', 1)`, vQueued)
	require.NoError(t, err)
	_, err = e.m.Queue.Add(ctx, jobs.Enqueue{
		JobType:     "download_mod",
		Payload:     map[string]any{"workshop_id": "555"},
		RequestedBy: "admin",
	})
	require.NoError(t, err)

	_, err = e.m.DeleteMod(ctx, "555")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.DirExists(t, vQueued)
}

func TestDeleteModsBatchValidationAndFlows(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()

	// 1. Validacao de entrada (vazio, > 100, ID invalido).
	_, err := e.m.DeleteModsBatch(ctx, nil, false)
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	tooMany := make([]string, mods.MaxDeleteBatchIDs+1)
	for i := range tooMany {
		tooMany[i] = "1000"
	}
	_, err = e.m.DeleteModsBatch(ctx, tooMany, false)
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	_, err = e.m.DeleteModsBatch(ctx, []string{"111", "../escape"}, false)
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Prepara instancias: chernarus_1 (stopped) e enoch_1 (running).
	chernarus, err := e.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	enoch, err := e.st.R.GetInstance(ctx, "enoch_1")
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`UPDATE instances SET status = 'stopped', name = 'Chernarus Stopped' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`UPDATE instances SET status = 'running', desired_state = 'running', name = 'Enoch Live' WHERE id = 'enoch_1'`)
	require.NoError(t, err)

	chernarusSrv := filepath.Join(chernarus.RootPath, "server")
	chernarusMission := filepath.Join(chernarusSrv, "mpmissions", "ord.chernarusplus")
	enochSrv := filepath.Join(enoch.RootPath, "server")
	require.NoError(t, os.MkdirAll(chernarusMission, 0o750))
	require.NoError(t, os.MkdirAll(enochSrv, 0o750))
	missionMarker := filepath.Join(chernarusMission, "init.c")
	require.NoError(t, os.WriteFile(missionMarker, []byte("// untouched"), 0o640))

	seedMod := func(id, name string, size int64) string {
		vDir := depot.VersionDir(e.cfg.DepotDir, id, "1")
		require.NoError(t, os.MkdirAll(vDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(vDir, "mod.pbo"), []byte(id), 0o640))
		_, ierr := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES (?, ?, 'steam')`, id, name)
		require.NoError(t, ierr)
		_, ierr = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES (?, '1', ?, ?, 'h', 1)`, id, vDir, size)
		require.NoError(t, ierr)
		return vDir
	}

	vFreeA := seedMod("1001", "Free Mod A", 100)
	vFreeB := seedMod("1002", "Free Mod B", 200)
	vStoppedLinked := seedMod("1003", "Stopped Mod", 300)
	vResidualJunc := seedMod("1004", "Residual Mod", 400)
	vRunningLinked := seedMod("1005", "Running Mod", 500)
	vQueuedJob := seedMod("1006", "Queued Mod", 600)
	vKeepOther := seedMod("1007", "Keep Other", 700)

	// Vinculos + junctions fisicas.
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('chernarus_1', '1003', 'mod', 1, 1, 1, '1')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('chernarus_1', '1007', 'mod', 2, 1, 1, '1')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('enoch_1', '1005', 'mod', 1, 1, 1, '1')`)
	require.NoError(t, err)

	jStopped := filepath.Join(chernarusSrv, "@Stopped_Mod")
	jResidual := filepath.Join(chernarusSrv, "@Residual_Mod")
	jOther := filepath.Join(chernarusSrv, "@Keep_Other")
	jRunning := filepath.Join(enochSrv, "@Running_Mod")
	require.NoError(t, depot.CreateJunction(jStopped, vStoppedLinked))
	require.NoError(t, depot.CreateJunction(jResidual, vResidualJunc))
	require.NoError(t, depot.CreateJunction(jOther, vKeepOther))
	require.NoError(t, depot.CreateJunction(jRunning, vRunningLinked))
	t.Cleanup(func() {
		_ = depot.RemoveJunction(jStopped)
		_ = depot.RemoveJunction(jResidual)
		_ = depot.RemoveJunction(jOther)
		_ = depot.RemoveJunction(jRunning)
	})

	// Job ativo para 1006 (queued).
	_, err = e.st.Write.Exec(`INSERT INTO jobs (id, queue, job_type, status, payload_json, requested_by, created_at) VALUES ('job-active-1006', 'steamcmd', 'download_mod', 'running', '{"workshop_id":"1006"}', 'admin', 1)`)
	require.NoError(t, err)

	// 2. Lote so sem vinculo com deduplicacao preservando ordem.
	resFree, err := e.m.DeleteModsBatch(ctx, []string{" 1001 ", "1002", "1001"}, false)
	require.NoError(t, err)
	assert.False(t, resFree.ForceUnlink)
	assert.Equal(t, 2, resFree.Summary.Requested)
	assert.Equal(t, 2, resFree.Summary.Deleted)
	assert.Equal(t, int64(300), resFree.Summary.FreedBytes)
	require.Len(t, resFree.Items, 2)
	assert.Equal(t, "1001", resFree.Items[0].WorkshopID)
	assert.Equal(t, mods.DeleteStatusDeleted, resFree.Items[0].Status)
	assert.Equal(t, "1002", resFree.Items[1].WorkshopID)
	assert.Equal(t, mods.DeleteStatusDeleted, resFree.Items[1].Status)
	assert.NoDirExists(t, vFreeA)
	assert.NoDirExists(t, vFreeB)

	// 3. Lote misto com force_unlink=false: livre exclui, vinculados/junction pedem confirmacao, job ativo rejeita, inexistente not_found.
	vFreeC := seedMod("1008", "Free Mod C", 150)
	resMixed, err := e.m.DeleteModsBatch(ctx, []string{"1008", "1003", "1004", "1006", "999999"}, false)
	require.NoError(t, err)
	assert.Equal(t, 5, resMixed.Summary.Requested)
	assert.Equal(t, 1, resMixed.Summary.Deleted)
	assert.Equal(t, 2, resMixed.Summary.RequiresConfirmation)
	assert.Equal(t, 1, resMixed.Summary.Blocked)
	assert.Equal(t, 1, resMixed.Summary.NotFound)

	assert.Equal(t, mods.DeleteStatusDeleted, resMixed.Items[0].Status)
	assert.NoDirExists(t, vFreeC)

	assert.Equal(t, mods.DeleteStatusRequiresConfirmation, resMixed.Items[1].Status)
	require.Len(t, resMixed.Items[1].AffectedInstances, 1)
	assert.Equal(t, mods.AffectedInstance{ID: "chernarus_1", Name: "Chernarus Stopped", Status: "stopped"}, resMixed.Items[1].AffectedInstances[0])
	assert.DirExists(t, vStoppedLinked)
	assert.True(t, depot.IsJunction(jStopped))

	assert.Equal(t, mods.DeleteStatusRequiresConfirmation, resMixed.Items[2].Status)
	require.Len(t, resMixed.Items[2].AffectedInstances, 1)
	assert.Equal(t, "chernarus_1", resMixed.Items[2].AffectedInstances[0].ID)
	assert.DirExists(t, vResidualJunc)
	assert.True(t, depot.IsJunction(jResidual))

	assert.Equal(t, mods.DeleteStatusJobActive, resMixed.Items[3].Status)
	assert.Equal(t, "job-active-1006", resMixed.Items[3].JobID)
	assert.DirExists(t, vQueuedJob)

	assert.Equal(t, mods.DeleteStatusNotFound, resMixed.Items[4].Status)

	// 4. Lote misto com force_unlink=true:
	// - 1003 (vinculado a parada) e 1004 (junction residual em parada) sao excluidos, removendo instance_mods + junctions + arquivos + banco;
	// - 1005 (instancia running) e bloqueado com instance_running sem tocar em nada;
	// - 1006 (job ativo) continua bloqueado com job_active.
	resForce, err := e.m.DeleteModsBatch(ctx, []string{"1003", "1004", "1005", "1006"}, true)
	require.NoError(t, err)
	assert.True(t, resForce.ForceUnlink)
	assert.Equal(t, 2, resForce.Summary.Deleted)
	assert.Equal(t, 2, resForce.Summary.Blocked)
	assert.Equal(t, 1, resForce.Summary.UnlinkedLinks)
	assert.Equal(t, 2, resForce.Summary.JunctionsRemoved)

	assert.Equal(t, mods.DeleteStatusDeleted, resForce.Items[0].Status)
	assert.Equal(t, []string{"chernarus_1"}, resForce.Items[0].UnlinkedInstances)
	assert.Equal(t, 1, resForce.Items[0].JunctionsRemoved)
	assert.NoDirExists(t, filepath.Join(e.cfg.DepotDir, "mods", "1003"))
	assert.False(t, depot.IsJunction(jStopped))
	_, err = e.st.R.GetMod(ctx, "1003")
	assert.True(t, mods.IsNotFound(err))

	assert.Equal(t, mods.DeleteStatusDeleted, resForce.Items[1].Status)
	assert.Empty(t, resForce.Items[1].UnlinkedInstances)
	assert.Equal(t, 1, resForce.Items[1].JunctionsRemoved)
	assert.NoDirExists(t, filepath.Join(e.cfg.DepotDir, "mods", "1004"))
	assert.False(t, depot.IsJunction(jResidual))

	assert.Equal(t, mods.DeleteStatusInstanceRunning, resForce.Items[2].Status)
	require.Len(t, resForce.Items[2].ActiveInstances, 1)
	assert.Equal(t, mods.AffectedInstance{ID: "enoch_1", Name: "Enoch Live", Status: "running"}, resForce.Items[2].ActiveInstances[0])
	assert.DirExists(t, vRunningLinked)
	assert.True(t, depot.IsJunction(jRunning))

	assert.Equal(t, mods.DeleteStatusJobActive, resForce.Items[3].Status)
	assert.DirExists(t, vQueuedJob)

	// Outro mod, instancia running e mpmissions permanecem intactos (ADR-03).
	assert.True(t, depot.IsJunction(jOther))
	assert.DirExists(t, vKeepOther)
	enochAfter, err := e.st.R.GetInstance(ctx, "enoch_1")
	require.NoError(t, err)
	assert.Equal(t, "running", enochAfter.Status)
	missionBytes, err := os.ReadFile(missionMarker)
	require.NoError(t, err)
	assert.Equal(t, "// untouched", string(missionBytes))
}

func TestGCConcurrentPinRaceAndAtomicGuards(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()
	e.cfg.DepotKeepVersions = 1

	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('700', 'RaceMod', 'steam')`)
	require.NoError(t, err)
	for i, v := range []string{"1", "2"} {
		dir := depot.VersionDir(e.cfg.DepotDir, "700", v)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x.pbo"), []byte(v), 0o640))
		_, err := e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('700', ?, ?, 1, 'h', ?)`, v, dir, i+1)
		require.NoError(t, err)
	}
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1', '700', 'mod', 1, 1, '2')`)
	require.NoError(t, err)

	// 1. Corrida deterministica: versao "1" entra na lista do GC, mas e fixada por Pin antes de MarkVersionGCPendingIfUnused.
	e.m.SetBeforeGCClaimForTest(func(wid, ver string) {
		if wid == "700" && ver == "1" {
			pinned, perr := e.m.Pin(ctx, "chernarus_1", "700", "1")
			assert.NoError(t, perr)
			assert.Equal(t, "1", pinned)
		}
	})
	removed, err := e.m.GC(ctx, false)
	e.m.SetBeforeGCClaimForTest(nil)
	require.NoError(t, err)
	assert.Empty(t, removed, "GC nao pode remover versao fixada concorrentemente")
	assert.DirExists(t, depot.VersionDir(e.cfg.DepotDir, "700", "1"))
	mv, err := e.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: "700", Version: "1"})
	require.NoError(t, err)
	assert.Equal(t, "ready", mv.Status)

	// Solta o pin para os proximos cenarios.
	require.NoError(t, e.m.Unpin(ctx, "chernarus_1", "700"))

	// 2. Falha de os.Rename (simula arquivo aberto no Windows): reverte status gc_pending -> ready e preserva pasta/linha.
	e.m.SetRenameForTest(func(_, _ string) error {
		return errors.New("simulado: sharing violation (arquivo aberto)")
	})
	removed, err = e.m.GC(ctx, false)
	e.m.SetRenameForTest(nil)
	require.NoError(t, err)
	assert.Empty(t, removed)
	assert.DirExists(t, depot.VersionDir(e.cfg.DepotDir, "700", "1"))
	mv, err = e.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: "700", Version: "1"})
	require.NoError(t, err)
	assert.Equal(t, "ready", mv.Status, "falha de rename deve reverter gc_pending para ready")

	// 3. Junction ativa em disco apontando especificamente para a versao "1": GC pula e reverte para ready.
	inst, err := e.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	srvDir := filepath.Join(inst.RootPath, "server")
	require.NoError(t, os.MkdirAll(srvDir, 0o750))
	juncV1 := filepath.Join(srvDir, "@RaceMod")
	require.NoError(t, depot.CreateJunction(juncV1, depot.VersionDir(e.cfg.DepotDir, "700", "1")))
	t.Cleanup(func() { _ = depot.RemoveJunction(juncV1) })

	removed, err = e.m.GC(ctx, false)
	require.NoError(t, err)
	assert.Empty(t, removed, "junction ativa em disco para v1 bloqueia GC")
	assert.DirExists(t, depot.VersionDir(e.cfg.DepotDir, "700", "1"))
	mv, err = e.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: "700", Version: "1"})
	require.NoError(t, err)
	assert.Equal(t, "ready", mv.Status)
	require.NoError(t, depot.RemoveJunction(juncV1))

	// 4. Corrida real em goroutines sob -race entre Pin e GC: invariante de consistencia sempre preservada.
	for round := range 10 {
		ver := "10" + string(rune('a'+round))
		dir := depot.VersionDir(e.cfg.DepotDir, "700", ver)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x.pbo"), []byte(ver), 0o640))
		_, err := e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('700', ?, ?, 1, 'h', 0)`, ver, dir)
		require.NoError(t, err)

		start := make(chan struct{})
		var pinErr, gcErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, pinErr = e.m.Pin(ctx, "chernarus_1", "700", ver)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, gcErr = e.m.GC(ctx, false)
		}()
		close(start)
		wg.Wait()

		require.NoError(t, gcErr)
		if pinErr == nil {
			// Se Pin venceu, a versao DEVE existir no banco (ready) e em disco.
			mvCheck, qerr := e.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: "700", Version: ver})
			require.NoError(t, qerr, "versao fixada nunca pode ser removida pelo GC")
			assert.Equal(t, "ready", mvCheck.Status)
			assert.DirExists(t, dir)
			require.NoError(t, e.m.Unpin(ctx, "chernarus_1", "700"))
		} else {
			// Se GC venceu, Pin foi rejeitado com Precondition e nao existe referencia pendente.
			assert.Equal(t, cli.ExitPrecondition, cli.Code(pinErr))
		}
	}
}

func TestPinAndApplyRejectGCPending(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()

	dir := depot.VersionDir(e.cfg.DepotDir, "800", "1")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('800', 'PendingMod', 'steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, status, installed_at) VALUES ('800', '1', ?, 1, 'h', 'gc_pending', 1)`, dir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1', '800', 'mod', 1, 1, NULL)`)
	require.NoError(t, err)

	_, err = e.m.Pin(ctx, "chernarus_1", "800", "1")
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Contains(t, err.Error(), "gc_pending")

	v1 := "1"
	_, err = e.m.ApplyInstanceMods(ctx, mods.ApplyInstanceModsRequest{
		Instance: "chernarus_1",
		Mods: []mods.InstanceModInput{
			{Ref: "800", Type: "mod", PinnedVersion: &v1},
		},
	})
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Contains(t, err.Error(), "gc_pending")
}
