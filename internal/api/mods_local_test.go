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
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestLocalModsEndpointsRBACValidationAndAudit(t *testing.T) {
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

	// Instancia em estado running para confirmar que vincular mod local nao altera o processo ativo (ADR-03).
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus 1", RootPath: filepath.Join(instancesDir, "chernarus_1"),
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "dayzOffline.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err = st.Write.Exec(`UPDATE instances SET status = 'running', desired_state = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)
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

	modTok, _ := h.login("moderador", "senha-mod-12345")
	instAdmTok, _ := h.login("inst_admin", "senha-iadm-12345")
	globalAdmTok, _ := h.login("global_admin", "senha-gadm-12345")

	outsideSrc := filepath.Join(dir, "external_tweaks")
	require.NoError(t, os.MkdirAll(filepath.Join(outsideSrc, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outsideSrc, "addons", "tw.pbo"), []byte("payload-outside"), 0o640))

	importsDir := filepath.Join(dataDir, "imports")
	allowedSrc := filepath.Join(importsDir, "server_tweaks")
	require.NoError(t, os.MkdirAll(filepath.Join(allowedSrc, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(allowedSrc, "addons", "tw.pbo"), []byte("payload-v1"), 0o640))

	// 1. RBAC: moderator e admin apenas de instancia nao podem importar no deposito (403).
	resp, _ := h.do("POST", "/v1/mods/local", modTok, api.LocalImport{Slug: "tw", Path: allowedSrc}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/local", instAdmTok, api.LocalImport{Slug: "tw", Path: allowedSrc}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 2. Validacao endurecida: caminho fora de <DataDir>\imports\, na raiz imports\, dentro do DepotDir ou com '..' retorna 400.
	resp, _ = h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{Slug: "tw", Path: outsideSrc}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{Slug: "tw", Path: importsDir}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	inDepot := filepath.Join(depotDir, "proibido")
	require.NoError(t, os.MkdirAll(inDepot, 0o750))
	resp, _ = h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{Slug: "tw", Path: inDepot}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{Slug: "tw", Path: allowedSrc + string(filepath.Separator) + ".." + string(filepath.Separator) + "server_tweaks"}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{Slug: "Bad-Slug", Path: allowedSrc}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 3. Admin global importa mod local de <DataDir>\imports\<pasta> com sucesso (200) -> versao sha256-...
	resp, body := h.do("POST", "/v1/mods/local", globalAdmTok, api.LocalImport{
		Slug: "server_tweaks",
		Path: allowedSrc,
		Name: "Server Tweaks",
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var imported api.LocalImported
	require.NoError(t, json.Unmarshal(body, &imported))
	assert.Equal(t, "local_server_tweaks", imported.WorkshopID)
	assert.Regexp(t, `^sha256-[0-9a-f]{16}$`, imported.Version)

	// 4. Admin da instancia vincula mod local ja presente no deposito (200), sem parar a instancia running.
	resp, body = h.do("POST", "/v1/instances/chernarus_1/mods", instAdmTok, map[string]any{
		"ref":  imported.WorkshopID,
		"type": "servermod",
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var added mods.AddResult
	require.NoError(t, json.Unmarshal(body, &added))
	assert.Equal(t, imported.WorkshopID, added.WorkshopID)
	require.NotNil(t, added.ActiveVersion)
	assert.Equal(t, imported.Version, *added.ActiveVersion)
	assert.Empty(t, added.JobID)

	// Instancia continua running (ADR-03).
	inst, err := st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "running", inst.Status)

	// 5. Vincular o mesmo mod local novamente retorna 409 Conflict.
	resp, _ = h.do("POST", "/v1/instances/chernarus_1/mods", instAdmTok, map[string]any{
		"ref":  imported.WorkshopID,
		"type": "servermod",
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode)

	// 6. Cadeia de auditoria integra (ADR-05).
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 4)
}
