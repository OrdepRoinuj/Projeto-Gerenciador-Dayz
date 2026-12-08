package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestDeleteDepotModRBACConflictAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	instancesDir := filepath.Join(dataDir, "instances")
	depotDir := filepath.Join(dataDir, "depot")
	instRoot := filepath.Join(instancesDir, "chernarus_1")
	missionDir := filepath.Join(instRoot, "server", "mpmissions", "dayzOffline.chernarusplus")
	require.NoError(t, os.MkdirAll(missionDir, 0o750))
	require.NoError(t, os.MkdirAll(depotDir, 0o750))
	missionFile := filepath.Join(missionDir, "init.c")
	require.NoError(t, os.WriteFile(missionFile, []byte("// intact"), 0o640))

	st, err := store.Open(ctx, filepath.Join(dataDir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus 1", RootPath: instRoot,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "dayzOffline.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err = st.Write.Exec(`UPDATE instances SET status = 'running', desired_state = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	// Mod 1: vinculado a chernarus_1 (nao pode ser excluido -> 409).
	vLinked := depot.VersionDir(depotDir, "1559212036", "1700000000")
	require.NoError(t, os.MkdirAll(vLinked, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(vLinked, "cf.pbo"), []byte("cf"), 0o640))
	_, err = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('1559212036', 'CF', 'steam')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('1559212036', '1700000000', ?, 2048, 'h1', 1)`, vLinked)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1', '1559212036', 'mod', 1, 1, '1700000000')`)
	require.NoError(t, err)

	// Mod 2: sem instancias vinculadas (pode ser excluido por Admin+ global -> 200).
	vFree1 := depot.VersionDir(depotDir, "999999", "1700000001")
	vFree2 := depot.VersionDir(depotDir, "999999", "1700000002")
	require.NoError(t, os.MkdirAll(vFree1, 0o750))
	require.NoError(t, os.MkdirAll(vFree2, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(vFree1, "a.pbo"), []byte("a"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(vFree2, "b.pbo"), []byte("b"), 0o640))
	_, err = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('999999', 'Unused Mod', 'steam')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('999999', '1700000001', ?, 1000, 'h2', 1)`, vFree1)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('999999', '1700000002', ?, 3000, 'h3', 2)`, vFree2)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	authSvc := &auth.Service{
		Store:      st,
		Box:        box,
		Secret:     []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL:  15 * time.Minute,
		RefreshTTL: time.Hour,
		Now:        func() time.Time { return now },
	}
	_, _, err = authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	viewerUser, _, err := authSvc.CreateUser(ctx, "leitor", "senha-view-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, viewerUser.ID, "", auth.RoleViewer))

	modUser, _, err := authSvc.CreateUser(ctx, "moderador", "senha-mod-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, modUser.ID, "", auth.RoleModerator))

	instAdm, _, err := authSvc.CreateUser(ctx, "inst_admin", "senha-iadm-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, instAdm.ID, "chernarus_1", auth.RoleAdmin))

	globalAdm, _, err := authSvc.CreateUser(ctx, "global_admin", "senha-gadm-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, globalAdm.ID, "", auth.RoleAdmin))

	q := jobs.New(st, nil)
	mm := &mods.Manager{
		Cfg: &config.Config{
			DataDir:      dataDir,
			InstancesDir: instancesDir,
			DepotDir:     depotDir,
		},
		Store: st,
		Queue: q,
	}

	srv := &api.Server{
		Store:   st,
		Sup:     &fakeSup{st: st},
		Mods:    mm,
		Jobs:    q,
		Audit:   audit.New(st),
		Auth:    authSvc,
		Version: "teste",
	}
	hs := httptest.NewServer(srv.RemoteHandler())
	t.Cleanup(hs.Close)
	h := &remote{t: t, url: hs.URL, st: st, svc: authSvc, now: &now}

	viewerTok, _ := h.login("leitor", "senha-view-12345")
	modTok, _ := h.login("moderador", "senha-mod-12345")
	instAdmTok, _ := h.login("inst_admin", "senha-iadm-12345")
	globalAdmTok, _ := h.login("global_admin", "senha-gadm-12345")

	// 1. Sem autenticacao -> 401 Unauthorized.
	resp, _ := h.do("DELETE", "/v1/mods/999999", "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// 2. RBAC: viewer, moderator e admin apenas de instancia -> 403 Forbidden.
	resp, _ = h.do("DELETE", "/v1/mods/999999", viewerTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("DELETE", "/v1/mods/999999", modTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("DELETE", "/v1/mods/999999", instAdmTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.DirExists(t, vFree1, "403 nao pode apagar arquivos")

	// 3. Mod vinculado a instancia -> 409 Conflict e arquivos preservados.
	resp, _ = h.do("DELETE", "/v1/mods/1559212036", globalAdmTok, nil, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	assert.DirExists(t, vLinked, "mod vinculado nao pode ser apagado")

	// 4. Admin global exclui mod sem instancias -> 200 OK.
	resp, body := h.do("DELETE", "/v1/mods/999999", globalAdmTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var deleted mods.DeleteResult
	require.NoError(t, json.Unmarshal(body, &deleted))
	assert.Equal(t, "999999", deleted.WorkshopID)
	assert.Equal(t, "Unused Mod", deleted.Name)
	assert.Equal(t, "steam", deleted.Source)
	assert.Equal(t, 2, deleted.VersionsRemoved)
	assert.Equal(t, int64(4000), deleted.FreedBytes)

	assert.NoDirExists(t, filepath.Join(depotDir, "mods", "999999"))
	_, err = st.R.GetMod(ctx, "999999")
	assert.True(t, mods.IsNotFound(err))

	// Instancia ativa e mpmissions permanecem intactas (ADR-03).
	inst, err := st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "running", inst.Status)
	missionBytes, err := os.ReadFile(missionFile)
	require.NoError(t, err)
	assert.Equal(t, "// intact", string(missionBytes))

	// 5. Auditoria integra (ADR-05) com evento mod.delete registrado e sem segredos.
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 2)

	rows, err := st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "mod.delete", Lim: 10})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rows), 2)
	assert.Equal(t, audit.ResultSuccess, rows[0].Result)
	assert.Contains(t, rows[0].MetadataJson, `"workshop_id":"999999"`)
	assert.Contains(t, rows[0].MetadataJson, `"versions_removed":2`)
	assert.NotContains(t, rows[0].MetadataJson, "token")
	assert.NotContains(t, rows[0].MetadataJson, "password")
}
