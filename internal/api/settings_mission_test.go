package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type missionAPIHarness struct {
	t        *testing.T
	handler  http.Handler
	st       *store.Store
	authSvc  *auth.Service
	instRoot string
	cfgPath  string
	now      *time.Time
	adminPW  string
	rconPW   string
	joinPW   string
}

func newMissionAPIHarness(t *testing.T) *missionAPIHarness {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)

	adminPW := "SegredoAdmin#99"
	rconPW := "SegredoRCon#88"
	joinPW := "SegredoJoin#77"
	adminEnc, err := box.Encrypt(adminPW)
	require.NoError(t, err)
	rconEnc, err := box.Encrypt(rconPW)
	require.NoError(t, err)
	joinEnc, err := box.Encrypt(joinPW)
	require.NoError(t, err)

	instRoot := filepath.Join(dir, "instances", "chernarus_1")
	mpDir := filepath.Join(instRoot, "server", "mpmissions")
	cfgDir := filepath.Join(instRoot, "configs")
	require.NoError(t, os.MkdirAll(cfgDir, 0o750))

	// Missao inicial com storage_1 e arquivos completos.
	m1 := filepath.Join(mpDir, "dayzOffline.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(m1, "db"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(m1, "storage_1"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(m1, "init.c"), []byte("void main() {}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(m1, "cfgeconomycore.xml"), []byte("<economycore/>\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(m1, "db", "types.xml"), []byte("<types/>\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(m1, "storage_1", "players.db"), []byte("persistencia-intacta"), 0o600))

	// Segunda missao elegivel (sem storage_1 e sem cfgeconomycore.xml).
	m2 := filepath.Join(mpDir, "custom.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(m2, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(m2, "init.c"), []byte("void main() { /* custom */ }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(m2, "db", "types.xml"), []byte("<types/>\n"), 0o600))

	cfgPath := filepath.Join(cfgDir, "serverDZ.cfg")
	initialCfg := strings.Join([]string{
		`hostname = "ToxicLoopZ Teste";`,
		`passwordAdmin = "` + adminPW + `";`,
		`maxPlayers = 60;`,
		`class Missions`,
		`{`,
		`	class DayZ`,
		`	{`,
		`		template = "dayzOffline.chernarusplus";`,
		`	};`,
		`};`,
		``,
	}, "\r\n")
	require.NoError(t, os.WriteFile(cfgPath, []byte(initialCfg), 0o600))

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID:              "chernarus_1",
		Name:            "Chernarus 1",
		RootPath:        instRoot,
		MissionTemplate: "chernarusplus",
		MissionFolder:   "dayzOffline.chernarusplus",
		PortSlot:        0,
		GamePort:        2302,
		QueryPort:       27016,
		RconPort:        2310,
		RconPasswordEnc: rconEnc,
		CpuCount:        4,
		LimitFps:        60,
		CreatedAt:       1,
		UpdatedAt:       1,
	}))
	require.NoError(t, st.W.SetInstanceStatus(ctx, dbq.SetInstanceStatusParams{
		Status:    "running",
		UpdatedAt: 1,
		ID:        "chernarus_1",
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID:       "chernarus_1",
		Hostname:         "ToxicLoopZ Teste",
		PasswordEnc:      &joinEnc,
		AdminPasswordEnc: adminEnc,
		PasswordVer:      1,
		MaxPlayers:       60,
	}))

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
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

	cfg := &config.Config{InstancesDir: filepath.Join(dir, "instances")}
	setSvc := &settings.Service{Cfg: cfg, Store: st, Box: box, Now: func() time.Time { return now }}
	sup := &fakeSup{st: st}
	srv := &api.Server{
		Store:    st,
		Sup:      sup,
		Settings: setSvc,
		Audit:    audit.New(st),
		Auth:     authSvc,
		Version:  "teste",
	}
	return &missionAPIHarness{
		t:        t,
		handler:  srv.RemoteHandler(),
		st:       st,
		authSvc:  authSvc,
		instRoot: instRoot,
		cfgPath:  cfgPath,
		now:      &now,
		adminPW:  adminPW,
		rconPW:   rconPW,
		joinPW:   joinPW,
	}
}

func (h *missionAPIHarness) req(method, path, token string, rawBody []byte, hdr map[string]string) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if rawBody != nil {
		rd = bytes.NewReader(rawBody)
	}
	req := httptest.NewRequest(method, "http://ordd"+path, rd)
	req.RemoteAddr = "127.0.0.1:44321"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rawBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.Bytes()
}

// T-53: RBAC, MFA/TOTP, exclusividade de payload, auditoria e conflito com rascunho CE.
func TestInstanceMissionEndpointsRBACMFAAuditAndExclusivity(t *testing.T) {
	h := newMissionAPIHarness(t)
	ctx := context.Background()

	// Cria Viewer, Moderator e Admin (com TOTP) na instancia chernarus_1.
	viewer, _, err := h.authSvc.CreateUser(ctx, "visor", "senha-viewer-1234", false)
	require.NoError(t, err)
	require.NoError(t, h.authSvc.SetRole(ctx, viewer.ID, "chernarus_1", auth.RoleViewer))
	viewerSess, err := h.authSvc.Login(ctx, "visor", "senha-viewer-1234", "127.0.0.1")
	require.NoError(t, err)

	mod, _, err := h.authSvc.CreateUser(ctx, "moderador", "senha-mod-123456", false)
	require.NoError(t, err)
	require.NoError(t, h.authSvc.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleModerator))
	modSess, err := h.authSvc.Login(ctx, "moderador", "senha-mod-123456", "127.0.0.1")
	require.NoError(t, err)

	adm, admEnroll, err := h.authSvc.CreateUser(ctx, "admin_mfa", "senha-admin-1234", true)
	require.NoError(t, err)
	require.NoError(t, h.authSvc.SetRole(ctx, adm.ID, "chernarus_1", auth.RoleAdmin))
	admSess, err := h.authSvc.Login(ctx, "admin_mfa", "senha-admin-1234", "127.0.0.1")
	require.NoError(t, err)

	nextAdminOTP := func() string {
		*h.now = h.now.Add(30 * time.Second)
		code, err := totp.GenerateCode(admEnroll.Secret, *h.now)
		require.NoError(t, err)
		return code
	}

	// 1. Viewer e Moderator leem GET /v1/instances/{id}/missions (200) e recebem 403 em PUT .../config/mission.
	for _, tc := range []struct {
		name string
		tok  string
	}{
		{"viewer", viewerSess.AccessToken},
		{"moderator", modSess.AccessToken},
	} {
		resp, body := h.req(http.MethodGet, "/v1/instances/chernarus_1/missions", tc.tok, nil, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, "%s: %s", tc.name, string(body))
		var view settings.MissionsView
		require.NoError(t, json.Unmarshal(body, &view))
		assert.Equal(t, "dayzOffline.chernarusplus", view.Current)
		assert.False(t, view.HasContentDraft)
		require.Len(t, view.Missions, 2)
		assert.Equal(t, "custom.chernarusplus", view.Missions[0].Name)
		assert.True(t, view.Missions[0].HasInit)
		assert.False(t, view.Missions[0].HasEconomyCore)
		assert.True(t, view.Missions[0].HasTypes)
		assert.False(t, view.Missions[0].HasStorage)
		assert.Equal(t, "dayzOffline.chernarusplus", view.Missions[1].Name)
		assert.True(t, view.Missions[1].HasInit)
		assert.True(t, view.Missions[1].HasEconomyCore)
		assert.True(t, view.Missions[1].HasTypes)
		assert.True(t, view.Missions[1].HasStorage)

		resp, body = h.req(http.MethodPut, "/v1/instances/chernarus_1/config/mission", tc.tok, []byte(`{"mission":"custom.chernarusplus"}`), nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s deve receber 403: %s", tc.name, string(body))
	}

	// 2. Admin sem TOTP recebe desafio MFA (403 com mensagem TOTP conforme padrao do servidor).
	resp, body := h.req(http.MethodPut, "/v1/instances/chernarus_1/config/mission", admSess.AccessToken, []byte(`{"mission":"custom.chernarusplus"}`), nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
	assert.Contains(t, string(body), "TOTP")

	// 3. Payload com campo extra retorna 400 Bad Request mesmo com TOTP valido.
	resp, body = h.req(
		http.MethodPut,
		"/v1/instances/chernarus_1/config/mission",
		admSess.AccessToken,
		[]byte(`{"mission":"custom.chernarusplus","hostname":"nao-pode"}`),
		map[string]string{api.OTPHeader: nextAdminOTP()},
	)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	// Nome invalido / path traversal retorna 400 Bad Request.
	resp, body = h.req(
		http.MethodPut,
		"/v1/instances/chernarus_1/config/mission",
		admSess.AccessToken,
		[]byte(`{"mission":"../fora"}`),
		map[string]string{api.OTPHeader: nextAdminOTP()},
	)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	// 4. Endpoint generico POST /v1/instances/{id}/config rejeita chave de missao com 400 Bad Request.
	for _, payload := range []string{
		`{"set":["mission_folder=custom.chernarusplus"]}`,
		`{"set":["template=custom.chernarusplus"]}`,
		`{"set":["hostname=OK","mission=custom.chernarusplus"]}`,
	} {
		resp, body = h.req(http.MethodPost, "/v1/instances/chernarus_1/config", admSess.AccessToken, []byte(payload), nil)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "payload=%s body=%s", payload, string(body))
	}

	// 5. Admin com TOTP valido altera a missao com sucesso (200), atualiza DB + serverDZ.cfg, nao toca em mpmissions/ e grava auditoria valida sem segredos.
	storageFile := filepath.Join(h.instRoot, "server", "mpmissions", "dayzOffline.chernarusplus", "storage_1", "players.db")
	storageBefore, err := os.ReadFile(storageFile)
	require.NoError(t, err)

	resp, body = h.req(
		http.MethodPut,
		"/v1/instances/chernarus_1/config/mission",
		admSess.AccessToken,
		[]byte(`{"mission":"custom.chernarusplus"}`),
		map[string]string{api.OTPHeader: nextAdminOTP()},
	)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res settings.MissionResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.True(t, res.Changed)
	assert.Equal(t, "dayzOffline.chernarusplus", res.PreviousMission)
	assert.Equal(t, "custom.chernarusplus", res.Mission)
	assert.True(t, res.PendingRestart)
	assert.Positive(t, res.Rev)

	// C4: instancia rodando grava apenas pending_mission_folder + config_pending_restart=1 sem alterar mission_folder nem serverDZ.cfg.
	inst, err := h.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "dayzOffline.chernarusplus", inst.MissionFolder)
	assert.Equal(t, "custom.chernarusplus", inst.PendingMissionFolder)
	assert.Equal(t, int64(1), inst.ConfigPendingRestart)
	assert.Equal(t, "running", inst.Status)

	// serverDZ.cfg nao e alterado enquanto a instancia roda (sera regerado na promocao no proximo boot).
	cfgAfter, err := os.ReadFile(h.cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(cfgAfter), `template = "dayzOffline.chernarusplus";`)
	assert.Contains(t, string(cfgAfter), `hostname = "ToxicLoopZ Teste";`)

	// storage_1 na pasta anterior intacto e nenhuma pasta storage_1 criada na nova missao.
	storageAfter, err := os.ReadFile(storageFile)
	require.NoError(t, err)
	assert.Equal(t, storageBefore, storageAfter)
	_, statErr := os.Stat(filepath.Join(h.instRoot, "server", "mpmissions", "custom.chernarusplus", "storage_1"))
	assert.True(t, os.IsNotExist(statErr))

	// Auditoria: cadeia valida (audit.Verify verde) e evento instance.mission_change com metadados esperados e zero segredos.
	nRows, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.Positive(t, nRows)

	auditRows, err := h.st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	var missionEvt *dbq.AuditLog
	for i := range auditRows {
		row := &auditRows[i]
		assert.NotContains(t, row.MetadataJson, h.adminPW)
		assert.NotContains(t, row.MetadataJson, h.rconPW)
		assert.NotContains(t, row.MetadataJson, h.joinPW)
		if row.Action == "instance.mission_change" {
			missionEvt = row
		}
	}
	require.NotNil(t, missionEvt, "evento instance.mission_change deve ser registrado na auditoria")
	assert.Equal(t, "admin_mfa", missionEvt.ActorID)
	require.NotNil(t, missionEvt.InstanceID)
	assert.Equal(t, "chernarus_1", *missionEvt.InstanceID)
	assert.Equal(t, audit.ResultSuccess, missionEvt.Result)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(missionEvt.MetadataJson), &meta))
	assert.Equal(t, "dayzOffline.chernarusplus", meta["previous_mission"])
	assert.Equal(t, "custom.chernarusplus", meta["mission"])

	// 6. Rascunho CE aberto -> GET reporta has_content_draft=true e PUT retorna 409 Conflict.
	require.NoError(t, h.st.W.EnsureDraft(ctx, dbq.EnsureDraftParams{
		InstanceID: "chernarus_1",
		UpdatedAt:  2,
	}))
	require.NoError(t, h.st.W.UpsertDraftFile(ctx, dbq.UpsertDraftFileParams{
		InstanceID: "chernarus_1",
		RelPath:    "db/types.xml",
		NewContent: []byte("<types/>"),
		UpdatedBy:  "admin_mfa",
		UpdatedAt:  2,
	}))

	resp, body = h.req(http.MethodGet, "/v1/instances/chernarus_1/missions", admSess.AccessToken, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var viewWithDraft settings.MissionsView
	require.NoError(t, json.Unmarshal(body, &viewWithDraft))
	assert.True(t, viewWithDraft.HasContentDraft)

	resp, body = h.req(
		http.MethodPut,
		"/v1/instances/chernarus_1/config/mission",
		admSess.AccessToken,
		[]byte(`{"mission":"dayzOffline.chernarusplus"}`),
		map[string]string{api.OTPHeader: nextAdminOTP()},
	)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	// Garante que a missao no banco nao mudou durante o conflito.
	inst, err = h.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "dayzOffline.chernarusplus", inst.MissionFolder)
	assert.Equal(t, "custom.chernarusplus", inst.PendingMissionFolder)
}

func TestInstanceConfigAutoRestartAndJoinPasswordSecurity(t *testing.T) {
	h := newMissionAPIHarness(t)
	ctx := context.Background()

	// Coloca a instancia como running para testar ADR-03 e config_pending_restart.
	_, err := h.st.Write.ExecContext(ctx, `UPDATE instances SET status='running', desired_state='running', config_pending_restart=0 WHERE id='chernarus_1'`)
	require.NoError(t, err)

	mod, _, err := h.authSvc.CreateUser(ctx, "mod_cfg", "senha-mod-cfg-123", false)
	require.NoError(t, err)
	require.NoError(t, h.authSvc.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleModerator))
	modSess, err := h.authSvc.Login(ctx, "mod_cfg", "senha-mod-cfg-123", "127.0.0.1")
	require.NoError(t, err)

	adm, admEnroll, err := h.authSvc.CreateUser(ctx, "adm_cfg", "senha-adm-cfg-123", true)
	require.NoError(t, err)
	require.NoError(t, h.authSvc.SetRole(ctx, adm.ID, "chernarus_1", auth.RoleAdmin))
	admSess, err := h.authSvc.Login(ctx, "adm_cfg", "senha-adm-cfg-123", "127.0.0.1")
	require.NoError(t, err)
	admSecret := admEnroll.Secret
	nextOTP := func() string {
		*h.now = h.now.Add(35 * time.Second)
		code, err := totp.GenerateCode(admSecret, *h.now)
		require.NoError(t, err)
		return code
	}

	// 1. GET /v1/instances/{id} e /config expoem auto_restart=false e has_password=true sem vazar segredos.
	resp, body := h.req(http.MethodGet, "/v1/instances/chernarus_1", modSess.AccessToken, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	for _, secret := range []string{h.joinPW, h.adminPW, h.rconPW, "_enc"} {
		assert.NotContains(t, string(body), secret)
	}
	var instView api.Instance
	require.NoError(t, json.Unmarshal(body, &instView))
	assert.False(t, instView.Runtime.AutoRestart)
	assert.True(t, instView.ServerCfg.HasPassword)

	resp, body = h.req(http.MethodGet, "/v1/instances/chernarus_1/config", modSess.AccessToken, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	for _, secret := range []string{h.joinPW, h.adminPW, h.rconPW, "_enc"} {
		assert.NotContains(t, string(body), secret)
	}
	var cfgView api.ConfigView
	require.NoError(t, json.Unmarshal(body, &cfgView))
	assert.False(t, cfgView.Snapshot.Instance.AutoRestart)
	assert.True(t, cfgView.Snapshot.Secrets.HasPassword)

	// 2. Moderator recebe 403 ao tentar alterar auto_restart ou password.
	resp, _ = h.req(http.MethodPost, "/v1/instances/chernarus_1/config", modSess.AccessToken, []byte(`{"set":["auto_restart=true"]}`), nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 3. Admin alterna auto_restart sem TOTP e sem marcar config_pending_restart.
	resp, body = h.req(http.MethodPost, "/v1/instances/chernarus_1/config", admSess.AccessToken, []byte(`{"set":["auto_restart=true"],"reason":"ativar no boot"}`), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var setRes settings.Result
	require.NoError(t, json.Unmarshal(body, &setRes))
	assert.True(t, setRes.Snapshot.Instance.AutoRestart)
	assert.False(t, setRes.PendingRestart)

	// 4. Alterar senha de entrada EXIGE TOTP inclusive com caixa mista/espacos (evita bypass de MFA).
	const newJoinPW = "NovaSenhaEntrada#2026"
	for _, payload := range []string{
		`{"set":["password=` + newJoinPW + `"]}`,
		`{"set":["Password=` + newJoinPW + `"]}`,
		`{"set":[" password=` + newJoinPW + `"]}`,
	} {
		resp, body = h.req(http.MethodPost, "/v1/instances/chernarus_1/config", admSess.AccessToken, []byte(payload), nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, payload)
		assert.Contains(t, string(body), "TOTP")
		assert.NotContains(t, string(body), newJoinPW)
	}

	// 5. Com TOTP valido, salva senha de entrada, marca pending_restart e nao vaza em resposta, revisoes ou audit_logs.
	resp, body = h.req(
		http.MethodPost,
		"/v1/instances/chernarus_1/config",
		admSess.AccessToken,
		[]byte(`{"set":["password=`+newJoinPW+`"],"reason":"trocar entrada"}`),
		map[string]string{api.OTPHeader: nextOTP()},
	)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), newJoinPW)
	var pwRes settings.Result
	require.NoError(t, json.Unmarshal(body, &pwRes))
	assert.True(t, pwRes.PendingRestart)
	assert.True(t, pwRes.Snapshot.Secrets.HasPassword)

	// 6. Remover senha de entrada tambem exige TOTP e limpa password_enc.
	resp, _ = h.req(http.MethodPost, "/v1/instances/chernarus_1/config", admSess.AccessToken, []byte(`{"set":["password="]}`), nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, body = h.req(
		http.MethodPost,
		"/v1/instances/chernarus_1/config",
		admSess.AccessToken,
		[]byte(`{"set":["password="],"reason":"remover entrada"}`),
		map[string]string{api.OTPHeader: nextOTP()},
	)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var rmRes settings.Result
	require.NoError(t, json.Unmarshal(body, &rmRes))
	assert.False(t, rmRes.Snapshot.Secrets.HasPassword)

	// 7. Verifica zero vazamento em audit_logs e config_revisions (ADR-05).
	audits, err := h.st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	for _, a := range audits {
		for _, secret := range []string{h.joinPW, newJoinPW, h.adminPW, h.rconPW} {
			assert.NotContains(t, a.MetadataJson, secret)
		}
	}
	revs, err := h.st.R.ListRevisions(ctx, "chernarus_1")
	require.NoError(t, err)
	for _, rv := range revs {
		for _, secret := range []string{h.joinPW, newJoinPW, h.adminPW, h.rconPW, "_enc"} {
			assert.NotContains(t, rv.SnapshotJson, secret)
		}
	}
}
