package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func newServiceHarness(t *testing.T) (http.Handler, *remote, *servicecontrol.Controller, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	svc := &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now }}
	_, enr, err := svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	var restarts, stops atomic.Int32
	var updPaused, livePaused atomic.Bool
	ctrl := servicecontrol.New(servicecontrol.Options{
		Version:           "0.1.0",
		Commit:            "deadbee",
		NamedPipe:         `\\.\pipe\ordd`,
		HTTPBind:          "127.0.0.1:8740",
		TLSEnabled:        false,
		DiscordConfigured: true,
		RunningAsService:  true,
		ActionDelay:       5 * time.Millisecond,
		Now:               func() time.Time { return now },
		QueryService: func() (service.Status, error) {
			return service.Status{Installed: true, State: "running", StartType: "automatic", Account: `NT SERVICE\ToxicLoopZDaemon`, Binary: `C:\ToxicLoopZ\bin\ordd.exe`}, nil
		},
		SelfMemoryBytes: func() (uint64, error) { return 20 * (1 << 20), nil },
		SpawnRestart: func(string, int, string, string) error {
			restarts.Add(1)
			return nil
		},
		StopService: func() error {
			stops.Add(1)
			return nil
		},
		RunDoctor: func(context.Context) servicecontrol.DoctorSummary {
			return servicecontrol.DoctorSummary{OK: 5, Warn: 0, Error: 0, CheckedAt: now.UnixMilli()}
		},
		Subsystems: []servicecontrol.Subsystem{
			{ID: "updates", Name: "Atualizações", SetPaused: updPaused.Store, IsPaused: updPaused.Load},
			{ID: "liveness", Name: "Liveness", RequiresMFAStop: true, SetPaused: livePaused.Store, IsPaused: livePaused.Load},
		},
	})
	ctrl.RefreshDoctor(ctx)

	sup := &fakeSup{st: st}
	srv := &api.Server{Store: st, Sup: sup, Audit: audit.New(st), Auth: svc, Service: ctrl, Version: "0.1.0"}
	return srv.RemoteHandler(), &remote{t: t, st: st, svc: svc, sup: sup, totp: enr.Secret, now: &now}, ctrl, &restarts, &stops
}

func doRec(t *testing.T, h http.Handler, method, path, token string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "http://ordd"+path, nil)
	req.RemoteAddr = "127.0.0.1:12345"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.Bytes()
}

func TestServiceEndpointsRBACMFAAndSubsystems(t *testing.T) {
	handler, h, _, restarts, stops := newServiceHarness(t)
	ctx := context.Background()

	ownerSess, err := h.svc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)
	ownerTok := ownerSess.AccessToken

	// Cria usuarios admin e moderator + API key admin.
	adm, _, err := h.svc.CreateUser(ctx, "adm", "senha-do-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, adm.ID, "", auth.RoleAdmin))
	admSess, err := h.svc.Login(ctx, "adm", "senha-do-admin-123", "127.0.0.1")
	require.NoError(t, err)

	mod, _, err := h.svc.CreateUser(ctx, "mod", "senha-do-mod-1234", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, mod.ID, "", auth.RoleModerator))
	modSess, err := h.svc.Login(ctx, "mod", "senha-do-mod-1234", "127.0.0.1")
	require.NoError(t, err)

	// API Key (nao pode executar acoes com MFA).
	createdKey, err := h.svc.CreateAPIKey(ctx, ownerSess.UserID, "ci", auth.RoleAdmin, "", 0)
	require.NoError(t, err)
	apiKey := createdKey.Plain

	// GET /v1/service/status: Moderator -> 403; Admin -> 200 com payload canonico.
	resp, _ := doRec(t, handler, http.MethodGet, "/v1/service/status", modSess.AccessToken, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	resp, body := doRec(t, handler, http.MethodGet, "/v1/service/status", admSess.AccessToken, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var st servicecontrol.Status
	require.NoError(t, json.Unmarshal(body, &st))
	assert.Equal(t, 40, st.Process.MemoryBudgetMB)
	assert.Equal(t, `\\.\pipe\ordd`, st.Listeners.NamedPipe)
	assert.Equal(t, "127.0.0.1:8740", st.Listeners.HTTPBind)
	assert.True(t, st.Listeners.DiscordConfigured)
	require.NotNil(t, st.DoctorSummary)
	assert.Equal(t, 5, st.DoctorSummary.OK)

	// T-38: restart/stop sem MFA, com Admin ou com API Key -> 403 e sem alterar servico.
	for _, tc := range []struct {
		name string
		path string
		tok  string
	}{
		{"restart_sem_mfa", "/v1/service/restart", ownerTok},
		{"stop_sem_mfa", "/v1/service/stop", ownerTok},
		{"restart_admin", "/v1/service/restart", admSess.AccessToken},
		{"stop_admin", "/v1/service/stop", admSess.AccessToken},
		{"restart_apikey", "/v1/service/restart", apiKey},
		{"stop_apikey", "/v1/service/stop", apiKey},
		{"liveness_stop_sem_mfa", "/v1/service/subsystems/liveness/stop", ownerTok},
		{"liveness_stop_apikey", "/v1/service/subsystems/liveness/stop", apiKey},
	} {
		r, _ := doRec(t, handler, http.MethodPost, tc.path, tc.tok, nil)
		assert.Equal(t, http.StatusForbidden, r.StatusCode, tc.name)
	}
	assert.Zero(t, restarts.Load())
	assert.Zero(t, stops.Load())

	// T-37: POST /v1/service/restart com Owner + MFA -> 202 Accepted e aciona restart-self.
	otp1, err := totp.GenerateCode(h.totp, *h.now)
	require.NoError(t, err)
	resp, _ = doRec(t, handler, http.MethodPost, "/v1/service/restart", ownerTok, map[string]string{api.OTPHeader: otp1})
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Eventually(t, func() bool { return restarts.Load() == 1 }, time.Second, 10*time.Millisecond)

	// T-39: pausar e retomar updates (Owner, sem MFA).
	resp, body = doRec(t, handler, http.MethodPost, "/v1/service/subsystems/updates/stop", ownerTok, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var sub servicecontrol.SubsystemState
	require.NoError(t, json.Unmarshal(body, &sub))
	assert.Equal(t, "stopped", sub.Status)
	require.NotNil(t, sub.PausedSince)
	require.NotNil(t, sub.PausedBy)

	resp, body = doRec(t, handler, http.MethodPost, "/v1/service/subsystems/updates/start", ownerTok, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &sub))
	assert.Equal(t, "running", sub.Status)

	// T-40: pausar liveness exige MFA -> funciona no proximo passo TOTP (+30s).
	*h.now = h.now.Add(30 * time.Second)
	otp2, err := totp.GenerateCode(h.totp, *h.now)
	require.NoError(t, err)
	resp, body = doRec(t, handler, http.MethodPost, "/v1/service/subsystems/liveness/stop", ownerTok, map[string]string{api.OTPHeader: otp2})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &sub))
	assert.Equal(t, "stopped", sub.Status)
	assert.True(t, sub.RequiresMFAStop)

	// Caminho feliz de POST /v1/service/stop (Owner + MFA -> 202 Accepted + service.stop auditado).
	*h.now = h.now.Add(30 * time.Second)
	otp3, err := totp.GenerateCode(h.totp, *h.now)
	require.NoError(t, err)
	resp, _ = doRec(t, handler, http.MethodPost, "/v1/service/stop", ownerTok, map[string]string{api.OTPHeader: otp3})
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Eventually(t, func() bool { return stops.Load() == 1 }, time.Second, 10*time.Millisecond)

	// Verifica auditoria: service.restart, service.stop, subsistemas e access.denied registrados.
	rows, err := h.st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	actions := map[string]bool{}
	for _, row := range rows {
		actions[row.Action] = true
	}
	assert.True(t, actions["service.restart"])
	assert.True(t, actions["service.stop"])
	assert.True(t, actions["service.subsystem.stop"])
	assert.True(t, actions["service.subsystem.start"])
	assert.True(t, actions["access.denied"])
}

func TestStepUpRejectsOwnerAPIKey(t *testing.T) {
	srv := &api.Server{}
	req := httptest.NewRequest(http.MethodPost, "http://ordd/v1/service/restart", nil)
	req.Header.Set(api.OTPHeader, "123456")

	err := srv.StepUpForTest(req, auth.Principal{
		Kind:    auth.KindAPIKey,
		ID:      "key-owner",
		Name:    "ci-owner",
		Global:  auth.RoleOwner,
		HasTOTP: true,
	})
	require.Error(t, err)
	assert.Equal(t, cli.ExitAuth, cli.Code(err))
	assert.Contains(t, err.Error(), "API key")
}

func doJSONRec(t *testing.T, h http.Handler, method, path, token, rawBody string) (*http.Response, []byte) {
	t.Helper()
	var bodyReader *bytes.Reader
	if rawBody != "" {
		bodyReader = bytes.NewReader([]byte(rawBody))
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://ordd"+path, bodyReader)
	req.RemoteAddr = "127.0.0.1:12345"
	if rawBody != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.Bytes()
}

func policyByKey(t *testing.T, resp api.ServiceConfigResponse, key string) api.ServicePolicyView {
	t.Helper()
	for _, p := range resp.Policies {
		if p.Key == key {
			return p
		}
	}
	t.Fatalf("politica %q ausente na resposta", key)
	return api.ServicePolicyView{}
}

func TestServiceConfigRBACValidationResetAndAudit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	// Chave de agendamento de internal/updates deve permanecer intocada mesmo apos reset_all.
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: "mod_check_interval_sec", Value: "300", UpdatedBy: "adm", UpdatedAt: 1000,
	}))

	const (
		jwtSecret  = "0123456789abcdef0123456789abcdef"
		webhookURL = "https://discord.com/api/webhooks/12345/super-secret-token"
	)
	cfg := &config.Config{
		ClientUpdateMaxDelay: 30 * time.Minute,
		DepotKeepVersions:    2,
		LogRetentionDays:     14,
		WipeRetentionDays:    30,
		SteamCMDRetries:      3,
		JWTSecret:            jwtSecret,
		DiscordWebhookURL:    webhookURL,
	}
	pol := store.NewOperationalPolicies(st, cfg)
	require.NoError(t, pol.Load(ctx))

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	authSvc := &auth.Service{
		Store: st, Box: box, Secret: []byte(jwtSecret),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	_, enr, err := authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	ownerSess, err := authSvc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)

	mkUser := func(username, pass string, role auth.Role) string {
		u, _, uerr := authSvc.CreateUser(ctx, username, pass, false)
		require.NoError(t, uerr)
		require.NoError(t, authSvc.SetRole(ctx, u.ID, "", role))
		sess, lerr := authSvc.Login(ctx, username, pass, "127.0.0.1")
		require.NoError(t, lerr)
		return sess.AccessToken
	}
	admTok := mkUser("adm", "senha-do-admin-123", auth.RoleAdmin)
	modTok := mkUser("mod", "senha-do-mod-1234", auth.RoleModerator)
	viewTok := mkUser("viewer", "senha-do-viewer-12", auth.RoleViewer)

	var restarts, stops atomic.Int32
	ctrl := servicecontrol.New(servicecontrol.Options{
		RunningAsService: true,
		SpawnRestart:     func(string, int, string, string) error { restarts.Add(1); return nil },
		StopService:      func() error { stops.Add(1); return nil },
	})
	srv := &api.Server{
		Store: st, Sup: &fakeSup{st: st}, Audit: audit.New(st), Auth: authSvc,
		Service: ctrl, Policies: pol, Version: "0.2.0",
	}
	handler := srv.RemoteHandler()

	// 1) Sem autenticacao -> 401 Unauthorized (ADR-08).
	resp, _ := doJSONRec(t, handler, http.MethodGet, "/v1/service/config", "", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp, _ = doJSONRec(t, handler, http.MethodPut, "/v1/service/config", "", `{"steamcmd_retries":4}`)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// 2) RBAC em GET /v1/service/config: Viewer/Moderator -> 403; Admin/Owner -> 200.
	for _, tok := range []string{viewTok, modTok} {
		resp, _ = doJSONRec(t, handler, http.MethodGet, "/v1/service/config", tok, "")
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	for _, tok := range []string{admTok, ownerSess.AccessToken} {
		resp, body := doJSONRec(t, handler, http.MethodGet, "/v1/service/config", tok, "")
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out api.ServiceConfigResponse
		require.NoError(t, json.Unmarshal(body, &out))
		require.Len(t, out.Policies, 5)
		pDelay := policyByKey(t, out, store.PolicyClientUpdateMaxDelaySec)
		assert.EqualValues(t, 1800, pDelay.Value)
		assert.EqualValues(t, 1800, pDelay.DefaultValue)
		assert.Nil(t, pDelay.OverrideValue)
		assert.Equal(t, store.SourceDefault, pDelay.Source)
		assert.Equal(t, "updates", pDelay.Subsystem)
		assert.True(t, pDelay.AllowZero)
		// ADR-05: resposta nunca contem segredos ou campos fora do recorte.
		bodyText := string(body)
		for _, secret := range []string{jwtSecret, webhookURL, ownerPW, enr.Secret, "liveness", "master_key"} {
			assert.NotContains(t, bodyText, secret)
		}
	}

	// 3) RBAC em PUT /v1/service/config: Viewer/Moderator/Admin -> 403.
	for _, tok := range []string{viewTok, modTok, admTok} {
		resp, _ = doJSONRec(t, handler, http.MethodPut, "/v1/service/config", tok, `{"steamcmd_retries":4}`)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	assert.Equal(t, 3, pol.SteamCMDRetries(), "acesso negado nao altera estado")

	// 4) Validacao estrita -> 400 Bad Request para payload malformado, desconhecido ou fora da faixa.
	badBodies := []string{
		`{invalido`,
		`{"steamcmd_retries":2}{}`,
		`{}`,
		`{"jwt_secret":"segredo"}`,
		`{"mod_check_interval_sec":300}`,
		`{"liveness_failures":2}`,
		`{"client_update_max_delay_sec":30}`,
		`{"client_update_max_delay_sec":-1}`,
		`{"client_update_max_delay_sec":86401}`,
		`{"depot_keep_versions":0}`,
		`{"depot_keep_versions":21}`,
		`{"log_retention_days":0}`,
		`{"log_retention_days":366}`,
		`{"wipe_retention_days":0}`,
		`{"wipe_retention_days":366}`,
		`{"steamcmd_retries":-1}`,
		`{"steamcmd_retries":11}`,
		`{"reset":["mod_check_interval_sec"]}`,
		`{"reset":["discord_webhook_url"]}`,
		`{"reset_all":true,"steamcmd_retries":4}`,
		`{"reset_all":true,"reset":["steamcmd_retries"]}`,
		`{"steamcmd_retries":4,"reset":["steamcmd_retries"]}`,
		// Mistura reset valido com campo invalido: nada pode ser gravado.
		`{"depot_keep_versions":5,"steamcmd_retries":99}`,
	}
	for _, raw := range badBodies {
		resp, _ = doJSONRec(t, handler, http.MethodPut, "/v1/service/config", ownerSess.AccessToken, raw)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "payload: %s", raw)
	}
	assert.Equal(t, 2, pol.DepotKeepVersions())
	assert.Equal(t, 3, pol.SteamCMDRetries())

	// 5) Owner atualiza politicas validas -> 200 OK e leitura dinamica imediata (sem reiniciar servico).
	resp, body := doJSONRec(t, handler, http.MethodPut, "/v1/service/config", ownerSess.AccessToken, `{
		"client_update_max_delay_sec": 0,
		"depot_keep_versions": 6,
		"log_retention_days": 7,
		"wipe_retention_days": 15,
		"steamcmd_retries": 5
	}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var updated api.ServiceConfigResponse
	require.NoError(t, json.Unmarshal(body, &updated))
	pKeep := policyByKey(t, updated, store.PolicyDepotKeepVersions)
	assert.EqualValues(t, 6, pKeep.Value)
	assert.EqualValues(t, 2, pKeep.DefaultValue)
	require.NotNil(t, pKeep.OverrideValue)
	assert.EqualValues(t, 6, *pKeep.OverrideValue)
	assert.Equal(t, store.SourceOverride, pKeep.Source)
	assert.Equal(t, "dono", pKeep.UpdatedBy)
	require.NotNil(t, pKeep.UpdatedAt)

	assert.Equal(t, time.Duration(0), pol.ClientUpdateMaxDelay())
	assert.Equal(t, 6, pol.DepotKeepVersions())
	assert.Equal(t, 7, pol.LogRetentionDays())
	assert.Equal(t, 15, pol.WipeRetentionDays())
	assert.Equal(t, 5, pol.SteamCMDRetries())

	// 6) Atualizacao + reset seletivo na mesma requisicao.
	resp, body = doJSONRec(t, handler, http.MethodPut, "/v1/service/config", ownerSess.AccessToken, `{
		"steamcmd_retries": 1,
		"reset": ["depot_keep_versions"]
	}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &updated))
	pKeep = policyByKey(t, updated, store.PolicyDepotKeepVersions)
	assert.EqualValues(t, 2, pKeep.Value)
	assert.Nil(t, pKeep.OverrideValue)
	assert.Equal(t, store.SourceDefault, pKeep.Source)
	pRetries := policyByKey(t, updated, store.PolicySteamCMDRetries)
	assert.EqualValues(t, 1, pRetries.Value)
	assert.Equal(t, store.SourceOverride, pRetries.Source)
	assert.Equal(t, 2, pol.DepotKeepVersions())
	assert.Equal(t, 1, pol.SteamCMDRetries())

	// 7) Reset total restaura as 5 chaves sem apagar mod_check_interval_sec.
	resp, body = doJSONRec(t, handler, http.MethodPut, "/v1/service/config", ownerSess.AccessToken, `{"reset_all":true}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &updated))
	for _, p := range updated.Policies {
		assert.Equal(t, store.SourceDefault, p.Source)
		assert.Nil(t, p.OverrideValue)
		assert.Equal(t, p.DefaultValue, p.Value)
	}
	modSetting, err := st.R.GetDaemonSetting(ctx, "mod_check_interval_sec")
	require.NoError(t, err)
	assert.Equal(t, "300", modSetting.Value)

	// ADR-03: nenhum restart/stop do daemon foi disparado.
	assert.Zero(t, restarts.Load())
	assert.Zero(t, stops.Load())

	// 8) Integridade da cadeia de auditoria + evento service.config.update com diff sanitizado e sem segredos.
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.Positive(t, n)

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	configUpdates := 0
	for _, row := range rows {
		for _, secret := range []string{jwtSecret, webhookURL, ownerPW, enr.Secret} {
			assert.NotContains(t, row.MetadataJson, secret, "audit_logs nao pode conter segredos")
		}
		if row.Action == "service.config.update" {
			configUpdates++
			assert.Equal(t, audit.ResultSuccess, row.Result)
			assert.Equal(t, "dono", row.ActorID)
			assert.Contains(t, row.MetadataJson, `"changed"`)
		}
	}
	assert.Equal(t, 3, configUpdates)
}
