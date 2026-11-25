package mods_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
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
