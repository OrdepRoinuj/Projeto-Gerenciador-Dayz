package mods_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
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
