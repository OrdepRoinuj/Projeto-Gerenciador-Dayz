package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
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

func TestDeleteDepotModsBatchRBACFlowsConflictAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	instancesDir := filepath.Join(dataDir, "instances")
	depotDir := filepath.Join(dataDir, "depot")
	runningRoot := filepath.Join(instancesDir, "chernarus_live")
	stoppedRoot := filepath.Join(instancesDir, "enoch_stop")
	crashedRoot := filepath.Join(instancesDir, "sakhal_crash")

	stoppedMission := filepath.Join(stoppedRoot, "server", "mpmissions", "dayzOffline.enoch")
	require.NoError(t, os.MkdirAll(filepath.Join(runningRoot, "server"), 0o750))
	require.NoError(t, os.MkdirAll(stoppedMission, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(crashedRoot, "server"), 0o750))
	require.NoError(t, os.MkdirAll(depotDir, 0o750))
	missionFile := filepath.Join(stoppedMission, "init.c")
	require.NoError(t, os.WriteFile(missionFile, []byte("// mission intact"), 0o640))

	st, err := store.Open(ctx, filepath.Join(dataDir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_live", Name: "Chernarus Live", RootPath: runningRoot,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "dayzOffline.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "enoch_stop", Name: "Enoch Stop", RootPath: stoppedRoot,
		MissionTemplate: "dayzOffline.enoch", MissionFolder: "dayzOffline.enoch",
		PortSlot: 1, GamePort: 2402, QueryPort: 27026, RconPort: 2410, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "sakhal_crash", Name: "Sakhal Crash", RootPath: crashedRoot,
		MissionTemplate: "dayzOffline.sakhal", MissionFolder: "dayzOffline.sakhal",
		PortSlot: 2, GamePort: 2502, QueryPort: 27036, RconPort: 2510, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err = st.Write.Exec(`UPDATE instances SET status = 'running', desired_state = 'running' WHERE id = 'chernarus_live'`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`UPDATE instances SET status = 'crashed' WHERE id = 'sakhal_crash'`)
	require.NoError(t, err)

	seedMod := func(id, name string, size int64) string {
		vDir := depot.VersionDir(depotDir, id, "1700000000")
		require.NoError(t, os.MkdirAll(vDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(vDir, "addon.pbo"), []byte(id), 0o640))
		_, ierr := st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES (?, ?, 'steam')`, id, name)
		require.NoError(t, ierr)
		_, ierr = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES (?, '1700000000', ?, ?, 'h', 1)`, id, vDir, size)
		require.NoError(t, ierr)
		return vDir
	}

	vFree1 := seedMod("2001", "Free One", 1000)
	vFree2 := seedMod("2002", "Free Two", 2000)
	vFree3 := seedMod("2003", "Free Three", 3000)
	vLinkedStop := seedMod("2004", "Community Framework", 4000)
	vLinkedLive := seedMod("2005", "Live Only Mod", 5000)
	vOtherKeep := seedMod("2006", "Preserved Mod", 6000)

	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('enoch_stop', '2004', 'mod', 1, 1, 1, '1700000000')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('sakhal_crash', '2004', 'mod', 1, 1, 1, '1700000000')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('enoch_stop', '2006', 'mod', 2, 1, 1, '1700000000')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version) VALUES ('chernarus_live', '2005', 'mod', 1, 1, 1, '1700000000')`)
	require.NoError(t, err)

	jStop := filepath.Join(stoppedRoot, "server", "@Community_Framework")
	jCrash := filepath.Join(crashedRoot, "server", "@Community_Framework")
	jKeep := filepath.Join(stoppedRoot, "server", "@Preserved_Mod")
	jLive := filepath.Join(runningRoot, "server", "@Live_Only_Mod")
	require.NoError(t, depot.CreateJunction(jStop, vLinkedStop))
	require.NoError(t, depot.CreateJunction(jCrash, vLinkedStop))
	require.NoError(t, depot.CreateJunction(jKeep, vOtherKeep))
	require.NoError(t, depot.CreateJunction(jLive, vLinkedLive))
	t.Cleanup(func() {
		_ = depot.RemoveJunction(jStop)
		_ = depot.RemoveJunction(jCrash)
		_ = depot.RemoveJunction(jKeep)
		_ = depot.RemoveJunction(jLive)
	})

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 8, 19, 0, 0, 0, time.UTC)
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
	require.NoError(t, authSvc.SetRole(ctx, instAdm.ID, "enoch_stop", auth.RoleAdmin))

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

	// 1. RBAC: sem auth -> 401; viewer, moderator e admin de instancia -> 403.
	reqBody := api.DeleteModsBatchRequest{WorkshopIDs: []string{"2001"}}
	resp, _ := h.do("POST", "/v1/mods/delete-batch", "", reqBody, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	for _, tok := range []string{viewerTok, modTok, instAdmTok} {
		resp, _ = h.do("POST", "/v1/mods/delete-batch", tok, reqBody, nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	assert.DirExists(t, vFree1, "401/403 nao pode excluir arquivos")

	// 2. Payload invalido -> 400 Bad Request (vazio, > 100, ID com path traversal).
	resp, _ = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{WorkshopIDs: []string{}}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	overLimit := make([]string, mods.MaxDeleteBatchIDs+1)
	for i := range overLimit {
		overLimit[i] = "2001"
	}
	resp, _ = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{WorkshopIDs: overLimit}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	resp, _ = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{WorkshopIDs: []string{"../bad"}}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 3. Lote so sem vinculo (com duplicata) -> 200 OK, exclusao direta.
	resp, body := h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{
		WorkshopIDs: []string{"2001", "2002", "2001"},
		ForceUnlink: false,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var batchRes mods.DeleteBatchResult
	require.NoError(t, json.Unmarshal(body, &batchRes))
	assert.Equal(t, 2, batchRes.Summary.Requested)
	assert.Equal(t, 2, batchRes.Summary.Deleted)
	assert.Equal(t, int64(3000), batchRes.Summary.FreedBytes)
	assert.NoDirExists(t, vFree1)
	assert.NoDirExists(t, vFree2)

	// 4. Lote misto com force_unlink=false: 2003 excluido, 2004 retorna requires_confirmation com instancias afetadas.
	resp, body = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{
		WorkshopIDs: []string{"2003", "2004"},
		ForceUnlink: false,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	batchRes = mods.DeleteBatchResult{}
	require.NoError(t, json.Unmarshal(body, &batchRes))
	assert.Equal(t, 1, batchRes.Summary.Deleted)
	assert.Equal(t, 1, batchRes.Summary.RequiresConfirmation)
	require.Len(t, batchRes.Items, 2)
	assert.Equal(t, mods.DeleteStatusDeleted, batchRes.Items[0].Status)
	assert.Equal(t, mods.DeleteStatusRequiresConfirmation, batchRes.Items[1].Status)
	require.Len(t, batchRes.Items[1].AffectedInstances, 2)
	assert.Equal(t, mods.AffectedInstance{ID: "enoch_stop", Name: "Enoch Stop", Status: "stopped"}, batchRes.Items[1].AffectedInstances[0])
	assert.Equal(t, mods.AffectedInstance{ID: "sakhal_crash", Name: "Sakhal Crash", Status: "crashed"}, batchRes.Items[1].AffectedInstances[1])
	assert.NoDirExists(t, vFree3)
	assert.DirExists(t, vLinkedStop)
	assert.True(t, depot.IsJunction(jStop))
	assert.True(t, depot.IsJunction(jCrash))

	// 5. Lote com force_unlink=true em instancias paradas (stopped + crashed): remove instance_mods, junctions, arquivos e banco.
	resp, body = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{
		WorkshopIDs: []string{"2004"},
		ForceUnlink: true,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	batchRes = mods.DeleteBatchResult{}
	require.NoError(t, json.Unmarshal(body, &batchRes))
	assert.Equal(t, 1, batchRes.Summary.Deleted)
	assert.Equal(t, 2, batchRes.Summary.UnlinkedLinks)
	assert.Equal(t, 2, batchRes.Summary.JunctionsRemoved)
	assert.NoDirExists(t, filepath.Join(depotDir, "mods", "2004"))
	assert.False(t, depot.IsJunction(jStop))
	assert.False(t, depot.IsJunction(jCrash))
	_, err = st.R.GetMod(ctx, "2004")
	assert.True(t, mods.IsNotFound(err))
	enochMods, err := st.R.ListInstanceMods(ctx, "enoch_stop")
	require.NoError(t, err)
	require.Len(t, enochMods, 1)
	assert.Equal(t, "2006", enochMods[0].WorkshopID)
	assert.True(t, depot.IsJunction(jKeep), "outro mod da instancia preservado")

	// 6. Bloqueio 409 com instancia rodando (force_unlink=true).
	resp, body = h.do("POST", "/v1/mods/delete-batch", globalAdmTok, api.DeleteModsBatchRequest{
		WorkshopIDs: []string{"2005"},
		ForceUnlink: true,
	}, nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode, string(body))
	var conflict api.DeleteModsBatchConflictResponse
	require.NoError(t, json.Unmarshal(body, &conflict))
	assert.Equal(t, cli.ExitConflict, conflict.ExitCode)
	assert.NotEmpty(t, conflict.Error)
	require.Len(t, conflict.Items, 1)
	assert.Equal(t, mods.DeleteStatusInstanceRunning, conflict.Items[0].Status)
	require.Len(t, conflict.Items[0].ActiveInstances, 1)
	assert.Equal(t, "chernarus_live", conflict.Items[0].ActiveInstances[0].ID)
	assert.DirExists(t, vLinkedLive)
	assert.True(t, depot.IsJunction(jLive))
	liveInst, err := st.R.GetInstance(ctx, "chernarus_live")
	require.NoError(t, err)
	assert.Equal(t, "running", liveInst.Status)

	// mpmissions preservado.
	missionBytes, err := os.ReadFile(missionFile)
	require.NoError(t, err)
	assert.Equal(t, "// mission intact", string(missionBytes))

	// 7. Valida tambem via api.Client no pipe local (200 e conflito 409 -> ExitConflict).
	vClientFree := seedMod("2007", "Client Free", 777)
	name := pipeName(t)
	ln, err := api.Listen(name)
	require.NoError(t, err)
	pipeCtx, cancelPipe := context.WithCancel(ctx)
	donePipe := make(chan struct{})
	go func() { _ = srv.Serve(pipeCtx, ln); close(donePipe) }()
	t.Cleanup(func() { cancelPipe(); <-donePipe })

	client, err := api.NewClient("pipe:" + name)
	require.NoError(t, err)

	cRes, err := client.DeleteModsBatch(ctxT(t), api.DeleteModsBatchRequest{WorkshopIDs: []string{"2007"}})
	require.NoError(t, err)
	assert.Equal(t, 1, cRes.Summary.Deleted)
	assert.NoDirExists(t, vClientFree)

	_, err = client.DeleteModsBatch(ctxT(t), api.DeleteModsBatchRequest{WorkshopIDs: []string{"2005"}, ForceUnlink: true})
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// 8. Auditoria integra (ADR-05) com evento mod.delete_batch e metadados sanitizados (zero segredos).
	verified, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, verified, 6)

	rows, err := st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "mod.delete_batch", Lim: 20})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rows), 5)

	var foundUnlinkSuccess, foundConflictFailure bool
	for _, r := range rows {
		assert.NotEmpty(t, r.ActorID)
		assert.NotContains(t, r.MetadataJson, "token")
		assert.NotContains(t, r.MetadataJson, "password")
		assert.NotContains(t, r.MetadataJson, "secret")
		if r.Result == audit.ResultSuccess && r.ActorID == "global_admin" {
			var meta map[string]any
			require.NoError(t, json.Unmarshal([]byte(r.MetadataJson), &meta))
			if meta["force_unlink"] == true {
				foundUnlinkSuccess = true
				assert.Contains(t, r.MetadataJson, `"deleted_ids":["2004"]`)
				assert.Contains(t, r.MetadataJson, `"enoch_stop"`)
				assert.Contains(t, r.MetadataJson, `"sakhal_crash"`)
			}
		}
		if r.Result == audit.ResultFailure && r.ActorID == "global_admin" && strings.Contains(r.MetadataJson, `"blocked_ids":["2005"]`) {
			foundConflictFailure = true
		}
	}
	assert.True(t, foundUnlinkSuccess, "evento de auditoria de desvinculacao em lote encontrado")
	assert.True(t, foundConflictFailure, "evento de auditoria de bloqueio 409 encontrado")
}
