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
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type testInstanceLocker struct {
	st *store.Store
}

func (l testInstanceLocker) WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error {
	inst, err := l.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	switch inst.Status {
	case "stopped", "crashed", "crash_loop":
		return fn(inst)
	default:
		return cli.Codef(cli.ExitPrecondition, "instancia %s precisa estar parada (status %s)", id, inst.Status)
	}
}

func TestDeleteInstancePurgeFilesRBACRunningAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	instancesDir := filepath.Join(dataDir, "instances")
	depotDir := filepath.Join(dataDir, "depot")
	require.NoError(t, os.MkdirAll(instancesDir, 0o750))
	require.NoError(t, os.MkdirAll(depotDir, 0o750))

	st, err := store.Open(ctx, filepath.Join(dataDir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	mkInst := func(id, status string, slot int64) string {
		root := filepath.Join(instancesDir, id)
		missionDir := filepath.Join(root, "server", "mpmissions", "dayzOffline.chernarusplus")
		require.NoError(t, os.MkdirAll(missionDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(missionDir, "init.c"), []byte("// "+id), 0o640))
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
			ID: id, Name: id, RootPath: root,
			MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "dayzOffline.chernarusplus",
			PortSlot: slot, GamePort: 2302 + 100*slot, QueryPort: 27016 + 10*slot, RconPort: 2310 + 100*slot,
			RconPasswordEnc: "SEGREDO_RCON", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
		}))
		_, err = st.Write.Exec(`UPDATE instances SET status = ?, desired_state = ? WHERE id = ?`, status, status, id)
		require.NoError(t, err)
		return root
	}

	keepRoot := mkInst("inst_keep", "stopped", 0)
	purgeQueryRoot := mkInst("inst_purge_q", "stopped", 1)
	purgeBodyRoot := mkInst("inst_purge_b", "stopped", 2)
	runningRoot := mkInst("inst_running", "running", 3)
	otherRoot := mkInst("inst_other", "stopped", 4)

	// Mod no deposito vinculado por junction a inst_purge_q: purge nao pode tocar no deposito.
	modDir := depot.VersionDir(depotDir, "1559212036", "1700000000")
	require.NoError(t, os.MkdirAll(modDir, 0o750))
	modFile := filepath.Join(modDir, "cf.pbo")
	require.NoError(t, os.WriteFile(modFile, []byte("pbo-intacto"), 0o640))
	require.NoError(t, depot.CreateJunction(filepath.Join(purgeQueryRoot, "server", "@1559212036"), modDir))

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	authSvc := &auth.Service{
		Store:      st,
		Box:        box,
		Secret:     []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL:  15 * time.Minute,
		RefreshTTL: time.Hour,
		Now:        func() time.Time { return now },
	}
	_, enr, err := authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	adminUser, _, err := authSvc.CreateUser(ctx, "adm", "senha-adm-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, adminUser.ID, "", auth.RoleAdmin))

	viewerUser, _, err := authSvc.CreateUser(ctx, "leitor", "senha-view-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, viewerUser.ID, "", auth.RoleViewer))

	prov := &provision.Provisioner{
		Cfg:   &config.Config{DataDir: dataDir, InstancesDir: instancesDir, DepotDir: depotDir},
		Store: st,
		Box:   box,
		Lock:  testInstanceLocker{st: st},
		Now:   func() time.Time { return now },
	}

	srv := &api.Server{
		Store:   st,
		Sup:     &fakeSup{st: st},
		Prov:    prov,
		Audit:   audit.New(st),
		Auth:    authSvc,
		Version: "teste",
	}
	hs := httptest.NewServer(srv.RemoteHandler())
	t.Cleanup(hs.Close)
	h := &remote{t: t, url: hs.URL, st: st, svc: authSvc, totp: enr.Secret, now: &now}

	ownerTok, _ := h.login("dono", ownerPW)
	adminTok, _ := h.login("adm", "senha-adm-12345")
	viewerTok, _ := h.login("leitor", "senha-view-12345")

	// 1. Sem autenticacao -> 401 Unauthorized.
	resp, _ := h.do("DELETE", "/v1/instances/inst_keep", "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// 2. Viewer e Admin global nao podem excluir instancia (exige Owner + MFA) -> 403 Forbidden.
	resp, _ = h.do("DELETE", "/v1/instances/inst_keep", viewerTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("DELETE", "/v1/instances/inst_keep?purge_files=true", adminTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 3. Owner sem TOTP -> 403 Forbidden exigindo TOTP.
	resp, body := h.do("DELETE", "/v1/instances/inst_keep", ownerTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Contains(t, string(body), "TOTP")

	// 4. Instancia ativa nao pode ser excluida (mesmo com purge_files=true) -> 412 Precondition Failed.
	resp, body = h.do("DELETE", "/v1/instances/inst_running?purge_files=true", ownerTok, nil, map[string]string{api.OTPHeader: h.otp()})
	assert.Equal(t, http.StatusPreconditionFailed, resp.StatusCode, string(body))
	assert.DirExists(t, runningRoot, "pasta de instancia ativa nao pode ser removida")
	_, err = st.R.GetInstance(ctx, "inst_running")
	require.NoError(t, err)

	// 5. Exclusao padrao (sem purge_files) preserva arquivos no disco.
	resp, body = h.do("DELETE", "/v1/instances/inst_keep", ownerTok, nil, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var delKeep provision.Deleted
	require.NoError(t, json.Unmarshal(body, &delKeep))
	assert.Equal(t, "inst_keep", delKeep.ID)
	assert.False(t, delKeep.Purged)
	assert.DirExists(t, keepRoot, "exclusao padrao deve preservar pasta no disco")
	assert.FileExists(t, filepath.Join(keepRoot, "server", "mpmissions", "dayzOffline.chernarusplus", "init.c"))
	_, err = st.R.GetInstance(ctx, "inst_keep")
	require.Error(t, err)

	// 6. Exclusao com purge_files=true via query remove apenas a pasta da instancia alvo,
	// preservando o deposito de mods e outras instancias.
	resp, body = h.do("DELETE", "/v1/instances/inst_purge_q?purge_files=true", ownerTok, nil, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var delPurgeQ provision.Deleted
	require.NoError(t, json.Unmarshal(body, &delPurgeQ))
	assert.Equal(t, "inst_purge_q", delPurgeQ.ID)
	assert.True(t, delPurgeQ.Purged)
	assert.NoDirExists(t, purgeQueryRoot, "pasta da instancia alvo deve ser removida com purge_files=true")
	assert.FileExists(t, modFile, "deposito de mods deve permanecer intacto")
	assert.DirExists(t, otherRoot, "outras instancias devem permanecer intactas")
	assert.DirExists(t, runningRoot, "instancia ativa deve permanecer intacta")

	// 7. Exclusao com purge_files=true via JSON body tambem e aceita.
	resp, body = h.do("DELETE", "/v1/instances/inst_purge_b", ownerTok, map[string]bool{"purge_files": true}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var delPurgeB provision.Deleted
	require.NoError(t, json.Unmarshal(body, &delPurgeB))
	assert.True(t, delPurgeB.Purged)
	assert.NoDirExists(t, purgeBodyRoot)
	assert.DirExists(t, otherRoot)

	// 8. Auditoria registra indicador purge_files sem vazar segredos e cadeia SHA-256 permanece integra.
	events, err := st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "instance.delete", Lim: 20})
	require.NoError(t, err)
	byInstance := map[string]map[string]any{}
	for _, ev := range events {
		if ev.InstanceID == nil || ev.Result != audit.ResultSuccess {
			continue
		}
		var meta map[string]any
		require.NoError(t, json.Unmarshal([]byte(ev.MetadataJson), &meta))
		byInstance[*ev.InstanceID] = meta
		assert.NotContains(t, ev.MetadataJson, "SEGREDO_RCON")
	}
	require.Contains(t, byInstance, "inst_keep")
	assert.Equal(t, false, byInstance["inst_keep"]["purge_files"])
	require.Contains(t, byInstance, "inst_purge_q")
	assert.Equal(t, true, byInstance["inst_purge_q"]["purge_files"])
	require.Contains(t, byInstance, "inst_purge_b")
	assert.Equal(t, true, byInstance["inst_purge_b"]["purge_files"])

	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 4, "cadeia de auditoria deve permanecer integra")
}
