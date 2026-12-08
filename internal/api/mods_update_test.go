package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestModsUpdateEndpointsRBACAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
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
	admUser, _, err := authSvc.CreateUser(ctx, "admin_mods", "senha-adm-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, admUser.ID, "", auth.RoleAdmin))

	q := jobs.New(st, nil)
	q.SetPaused(true)
	mm := &mods.Manager{
		Cfg:   &config.Config{DepotDir: filepath.Join(dir, "depot")},
		Store: st,
		Queue: q,
	}

	_, err = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, remote_updated_at, remote_status, last_checked_at)
		VALUES ('1559212036', 'CF', 'steam', 2000000, 'ok', ?),
		       ('1564026768', 'COT', 'steam', 3000000, 'ok', ?)`, now.UnixMilli(), now.UnixMilli())
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at)
		VALUES ('1559212036', '1000', 'C:\depot\mods\1559212036\1000', 100, 'h1', 1),
		       ('1564026768', '1000', 'C:\depot\mods\1564026768\1000', 200, 'h2', 1)`)
	require.NoError(t, err)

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
	admTok, _ := h.login("admin_mods", "senha-adm-12345")

	// Moderator nao pode disparar update individual, em lote nem repair (403).
	resp, _ := h.do("POST", "/v1/mods/1559212036/update", modTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/update-pending", modTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/mods/1559212036/repair", modTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Admin dispara update individual (202) e repeticao deduplica.
	resp, body := h.do("POST", "/v1/mods/1559212036/update", admTok, nil, nil)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var first mods.UpdateResult
	require.NoError(t, json.Unmarshal(body, &first))
	assert.Equal(t, "1559212036", first.WorkshopID)
	assert.False(t, first.Deduplicated)
	assert.NotEmpty(t, first.JobID)

	resp, body = h.do("POST", "/v1/mods/1559212036/update", admTok, nil, nil)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var second mods.UpdateResult
	require.NoError(t, json.Unmarshal(body, &second))
	assert.True(t, second.Deduplicated)
	assert.Equal(t, first.JobID, second.JobID)

	// Admin dispara update-pending: 1559212036 deduplica, 1564026768 enfileira novo.
	resp, body = h.do("POST", "/v1/mods/update-pending", admTok, nil, nil)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var batch mods.PendingUpdatesResult
	require.NoError(t, json.Unmarshal(body, &batch))
	require.Len(t, batch.Enqueued, 1)
	assert.Equal(t, "1564026768", batch.Enqueued[0].WorkshopID)
	require.Len(t, batch.Deduplicated, 1)
	assert.Equal(t, "1559212036", batch.Deduplicated[0].WorkshopID)

	// Admin dispara repair para 1559212036: promove o job queued existente para repair.
	resp, body = h.do("POST", "/v1/mods/1559212036/repair", admTok, nil, nil)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var rep mods.RepairResult
	require.NoError(t, json.Unmarshal(body, &rep))
	assert.Equal(t, first.JobID, rep.JobID)
	assert.True(t, rep.Deduplicated)
	assert.True(t, rep.Promoted)

	// GET /v1/jobs e GET /v1/jobs/{id} expoem workshop_id e repair para download_mod (ADR-05).
	resp, body = h.do("GET", "/v1/jobs?queue=steamcmd&limit=10", admTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var listed []api.Job
	require.NoError(t, json.Unmarshal(body, &listed))
	byID := map[string]api.Job{}
	for _, j := range listed {
		byID[j.ID] = j
	}
	assert.Equal(t, "1559212036", byID[first.JobID].WorkshopID)
	assert.True(t, byID[first.JobID].Repair)
	assert.Equal(t, "1564026768", byID[batch.Enqueued[0].JobID].WorkshopID)
	assert.False(t, byID[batch.Enqueued[0].JobID].Repair)

	resp, body = h.do("GET", "/v1/jobs/"+first.JobID, admTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var single api.Job
	require.NoError(t, json.Unmarshal(body, &single))
	assert.Equal(t, "1559212036", single.WorkshopID)
	assert.True(t, single.Repair)

	// Cadeia de auditoria integra e eventos gravados.
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 4)
}

func TestApplyInstanceModsEndpointRBACValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus 1", RootPath: filepath.Join(dir, "chernarus_1"),
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err = st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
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
	require.NoError(t, authSvc.SetRole(ctx, modUser.ID, "chernarus_1", auth.RoleModerator))
	admUser, _, err := authSvc.CreateUser(ctx, "admin_inst", "senha-adm-12345", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, admUser.ID, "chernarus_1", auth.RoleAdmin))

	q := jobs.New(st, nil)
	q.SetPaused(true)
	mm := &mods.Manager{
		Cfg:   &config.Config{DepotDir: filepath.Join(dir, "depot")},
		Store: st,
		Queue: q,
	}

	_, err = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, remote_updated_at, remote_status)
		VALUES ('1559212036', 'CF', 'steam', 2000000, 'ok'),
		       ('1564026768', 'COT', 'steam', 3000000, 'ok')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at)
		VALUES ('1559212036', '1000', 'C:\depot\mods\1559212036\1000', 100, 'h1', 1)`)
	require.NoError(t, err)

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
	admTok, _ := h.login("admin_inst", "senha-adm-12345")

	// Moderator nao pode aplicar lista de mods da instancia (403).
	resp, _ := h.do("PUT", "/v1/instances/chernarus_1/mods", modTok, map[string]any{"mods": []any{}}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Payload invalido (duplicata) retorna 400.
	resp, _ = h.do("PUT", "/v1/instances/chernarus_1/mods", admTok, map[string]any{
		"mods": []map[string]any{
			{"ref": "1559212036", "type": "mod"},
			{"ref": "1559212036", "type": "servermod"},
		},
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Admin da instancia aplica 2 mods (1 desabilitado com versao pronta, 1 habilitado sem versao -> download).
	resp, body := h.do("PUT", "/v1/instances/chernarus_1/mods", admTok, map[string]any{
		"mods": []map[string]any{
			{"ref": "1559212036", "type": "mod", "enabled": false},
			{"ref": "1564026768", "type": "servermod", "enabled": true},
		},
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var applied mods.ApplyInstanceModsResult
	require.NoError(t, json.Unmarshal(body, &applied))
	assert.Equal(t, 2, applied.Added)
	assert.Equal(t, 0, applied.Removed)
	assert.True(t, applied.ConfigPendingRestart)
	require.Len(t, applied.Downloads, 1)
	assert.Equal(t, "1564026768", applied.Downloads[0].WorkshopID)

	// Cadeia de auditoria integra.
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 2)
}
