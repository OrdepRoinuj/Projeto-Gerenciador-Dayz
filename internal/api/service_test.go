package api_test

import (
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
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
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
