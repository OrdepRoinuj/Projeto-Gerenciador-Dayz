package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
)

type precheckFakeSup struct {
	fakeSup
	rconErr error
}

func (f *precheckFakeSup) RCon(ctx context.Context, id, cmd string) (string, error) {
	f.mu.Lock()
	err := f.rconErr
	f.mu.Unlock()
	if err != nil {
		return "", err
	}
	return f.fakeSup.RCon(ctx, id, cmd)
}

func TestInstanceUpdatePrecheckStatesAndRBAC(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	secretRoot := `C:\ToxicLoopZ\secret_root\chernarus_1`
	for idx, id := range []string{"chernarus_1", "deerisle_1"} {
		slot := int64(idx)
		rootPath := secretRoot
		if idx == 1 {
			rootPath = `C:\ToxicLoopZ\secret_root\deerisle_1`
		}
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
			ID: id, Name: id, RootPath: rootPath,
			MissionTemplate: "t", MissionFolder: "f",
			PortSlot: slot, GamePort: 2302 + 100*slot, QueryPort: 27016 + 10*slot,
			RconPort: 2310 + 100*slot, RconPasswordEnc: "RCON_SECRET_DO_NOT_LEAK",
			CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
		}))
		require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
			InstanceID: id, Hostname: id, AdminPasswordEnc: "ADMIN_SECRET", MaxPlayers: 60,
		}))
	}
	// chernarus_1 inicia rodando para testar sonda RCon.
	_, err = st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	authSvc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	_, enr, err := authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	q := jobs.New(st, nil)
	sup := &precheckFakeSup{fakeSup: fakeSup{st: st}}
	var diskFree uint64 = 20 << 30 // 20 GiB
	var diskErr error

	srv := &api.Server{
		Store:   st,
		Sup:     sup,
		Jobs:    q,
		Audit:   audit.New(st),
		Auth:    authSvc,
		Version: "teste",
		DiskFree: func(string) (uint64, error) {
			return diskFree, diskErr
		},
	}
	hs := httptest.NewServer(srv.RemoteHandler())
	t.Cleanup(hs.Close)

	h := &remote{t: t, url: hs.URL, st: st, svc: authSvc, totp: enr.Secret, now: &now}
	ownerTok, _ := h.login("dono", ownerPW)

	createUser := func(username, pw, instID, role string) string {
		now = now.Add(30 * time.Second)
		code, oerr := totp.GenerateCode(enr.Secret, now)
		require.NoError(t, oerr)
		resp, body := h.do(http.MethodPost, "/v1/auth/users", ownerTok, api.UserCreate{Username: username, Password: pw}, map[string]string{api.OTPHeader: code})
		require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
		var cu api.UserCreated
		require.NoError(t, json.Unmarshal(body, &cu))
		var hdr map[string]string
		if role == "admin" || role == "owner" {
			now = now.Add(30 * time.Second)
			code2, oerr := totp.GenerateCode(enr.Secret, now)
			require.NoError(t, oerr)
			hdr = map[string]string{api.OTPHeader: code2}
		}
		resp, body = h.do(http.MethodPost, "/v1/auth/users/"+cu.User.ID+"/roles", ownerTok, api.RoleSet{InstanceID: instID, Role: role}, hdr)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		tok, _ := h.login(username, pw)
		return tok
	}

	viewerTok := createUser("viewer1", "senha-viewer-123", "chernarus_1", "viewer")
	modTok := createUser("mod1", "senha-mod-123", "chernarus_1", "moderator")
	adminChernTok := createUser("adm_ch", "senha-adm-123", "chernarus_1", "admin")
	adminDeerTok := createUser("adm_de", "senha-adm2-123", "deerisle_1", "admin")

	getPrecheck := func(instID, tok string) (*http.Response, []byte) {
		req, rerr := http.NewRequest(http.MethodGet, hs.URL+"/v1/instances/"+instID+"/updates/precheck", nil)
		require.NoError(t, rerr)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, rerr := hs.Client().Do(req)
		require.NoError(t, rerr)
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}

	// 1. RBAC: sem token -> 401; viewer -> 403; moderator -> 403; admin de outra instancia -> 403; admin da instancia -> 200.
	resp, _ := getPrecheck("chernarus_1", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp, _ = getPrecheck("chernarus_1", viewerTok)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = getPrecheck("chernarus_1", modTok)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = getPrecheck("chernarus_1", adminDeerTok)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 2. Fila livre, RCon OK, disco suficiente -> ready: true, warnings vazio.
	resp, body := getPrecheck("chernarus_1", adminChernTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var pc api.UpdatePrecheck
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.True(t, pc.Ready)
	assert.False(t, pc.SteamCMDQueue.Paused)
	assert.False(t, pc.SteamCMDQueue.Busy)
	assert.Empty(t, pc.SteamCMDQueue.ActiveJobType)
	assert.Zero(t, pc.SteamCMDQueue.QueuedCount)
	assert.True(t, pc.RCon.OK)
	assert.Equal(t, "conectado", pc.RCon.Detail)
	assert.True(t, pc.Disk.Sufficient)
	assert.Equal(t, uint64(20<<30), pc.Disk.FreeBytes)
	assert.Empty(t, pc.Disk.Warning)
	assert.Empty(t, pc.Warnings)

	// 3. Fila pausada -> ready: false + alerta explicito.
	q.SetPaused(true)
	resp, body = getPrecheck("chernarus_1", adminChernTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.False(t, pc.Ready)
	assert.True(t, pc.SteamCMDQueue.Paused)
	assert.NotEmpty(t, pc.Warnings)
	q.SetPaused(false)

	// 4. Fila ocupada por download_mod em andamento + 1 job enfileirado -> busy: true, ready: true + aviso.
	j1, err := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "1"}, RequestedBy: "dono"})
	require.NoError(t, err)
	nowMs := time.Now().UnixMilli()
	_, err = st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: &nowMs, ID: j1})
	require.NoError(t, err)
	_, err = q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "2"}, RequestedBy: "dono"})
	require.NoError(t, err)

	resp, body = getPrecheck("chernarus_1", ownerTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.True(t, pc.Ready)
	assert.False(t, pc.SteamCMDQueue.Paused)
	assert.True(t, pc.SteamCMDQueue.Busy)
	assert.Equal(t, "download_mod", pc.SteamCMDQueue.ActiveJobType)
	assert.Equal(t, 1, pc.SteamCMDQueue.QueuedCount)
	assert.NotEmpty(t, pc.Warnings)

	// 5. RCon indisponivel (com erro simulado contendo texto sensivel) -> ready: false, rcon.ok: false, sem vazamento (ADR-05).
	sup.mu.Lock()
	sup.rconErr = fmt.Errorf("falha interna RCON_SECRET_DO_NOT_LEAK %w", rcon.ErrTimeout)
	sup.mu.Unlock()
	resp, body = getPrecheck("chernarus_1", adminChernTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), "RCON_SECRET_DO_NOT_LEAK")
	assert.NotContains(t, string(body), secretRoot)
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.False(t, pc.Ready)
	assert.False(t, pc.RCon.OK)
	assert.Equal(t, "sem resposta RCon (timeout)", pc.RCon.Detail)

	// Restaura RCon e testa disco baixo (< 5 GiB) + instancia parada.
	sup.mu.Lock()
	sup.rconErr = errors.New("nao deveria chamar RCon em instancia parada")
	sup.mu.Unlock()
	diskFree = 2 << 30 // 2 GiB
	resp, body = getPrecheck("deerisle_1", ownerTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), "secret_root")
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.True(t, pc.RCon.OK, "instancia parada nao precisa de RCon")
	assert.False(t, pc.Disk.Sufficient)
	assert.Equal(t, uint64(2<<30), pc.Disk.FreeBytes)
	assert.NotEmpty(t, pc.Disk.Warning)
	assert.True(t, pc.Ready)

	// Instancia inexistente -> 404.
	resp, _ = getPrecheck("nao_existe", ownerTok)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	// Instancia em estado transitorio ('updating') -> ready: false.
	_, err = st.Write.Exec(`UPDATE instances SET status = ? WHERE id = 'deerisle_1'`, supervisor.StatusUpdating)
	require.NoError(t, err)
	resp, body = getPrecheck("deerisle_1", ownerTok)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &pc))
	assert.False(t, pc.Ready)
	assert.False(t, pc.RCon.OK)
}
