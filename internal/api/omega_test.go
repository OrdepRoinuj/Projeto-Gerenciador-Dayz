package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func TestOmegaMigrationAPI_RBAC_MFA_AuditAndNoSecretLeak(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	authSvc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	_, _, err = authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	// Create Admin (with TOTP) and Moderator users.
	adm, admEnr, err := authSvc.CreateUser(ctx, "admin1", "AdminPass!1234", true)
	require.NoError(t, err)
	require.NotEmpty(t, admEnr.Secret)
	require.NoError(t, authSvc.SetRole(ctx, adm.ID, "", auth.RoleAdmin))

	mod, _, err := authSvc.CreateUser(ctx, "mod1", "ModPass!123456", false)
	require.NoError(t, err)
	require.NoError(t, authSvc.SetRole(ctx, mod.ID, "", auth.RoleModerator))

	log := slog.New(slog.DiscardHandler)
	cfg := &config.Config{
		DataDir:      filepath.Join(dir, "data"),
		InstancesDir: filepath.Join(dir, "data", "instances"),
		DepotDir:     filepath.Join(dir, "data", "depot"),
		SteamUser:    "dono_dayz",
		Ports:        config.Ports{BaseGame: 2302, StrideGame: 100, BaseQuery: 27016, StrideQuery: 10, RConOffset: 8, MaxSlots: 4},
	}
	q := jobs.New(st, log)
	mm := &mods.Manager{Cfg: cfg, Store: st, Queue: q, Log: log}
	prov := &provision.Provisioner{Cfg: cfg, Store: st, Box: box, Queue: q, Mods: mm, Log: log}
	srv := &api.Server{Store: st, Sup: &fakeSup{st: st}, Prov: prov, Audit: audit.New(st), Auth: authSvc, Log: log, Version: "0.1.0"}
	h := srv.RemoteHandler()

	// Create a minimal Omega server fixture outside data dir.
	omegaSrv := filepath.Join(dir, "OmegaManager", "servers", "1")
	require.NoError(t, os.MkdirAll(filepath.Join(omegaSrv, "mpmissions", "empty.deerisle", "storage_1"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(omegaSrv, "mpmissions", "empty.deerisle", "init.c"), []byte("void main(){}"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(omegaSrv, "serverDZ.cfg"), []byte(`
hostname = "API Omega Server";
password = "API_JOIN_SECRET_XYZ";
passwordAdmin = "API_ADMIN_SECRET_XYZ";
maxPlayers = 40;
instanceId = 1;
steamQueryPort = 27016;
class Missions { class DayZ { template = "empty.deerisle"; }; };
`), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(omegaSrv, "omega.cfg"), []byte(`{
  "cftools": { "service_api_key": "API_CFTOOLS_SECRET_XYZ" },
  "server": { "gameport": 2302, "launch_parameters": ["-dologs"] },
  "mods": []
}`), 0o640))

	login := func(user, pw string) string {
		sess, lerr := authSvc.Login(ctx, user, pw, "127.0.0.1")
		require.NoError(t, lerr)
		return sess.AccessToken
	}
	admTok := login("admin1", "AdminPass!1234")
	modTok := login("mod1", "ModPass!123456")

	post := func(path, token, otp string, payload any) (*http.Response, []byte) {
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "http://ordd"+path, bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if otp != "" {
			req.Header.Set(api.OTPHeader, otp)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result(), rec.Body.Bytes()
	}

	// Moderator is forbidden on preview and import.
	resp, _ := post("/v1/instances/migrate/omega/preview", modTok, "", map[string]any{"source_path": omegaSrv})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = post("/v1/instances/migrate/omega", modTok, "", map[string]any{"source_path": omegaSrv, "slug": "mod_try"})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Admin preview succeeds without leaking secrets.
	resp, body := post("/v1/instances/migrate/omega/preview", admTok, "", map[string]any{"source_path": omegaSrv})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	for _, s := range []string{"API_JOIN_SECRET_XYZ", "API_ADMIN_SECRET_XYZ", "API_CFTOOLS_SECRET_XYZ"} {
		assert.NotContains(t, string(body), s)
	}

	// Admin import without OTP is rejected with 403 requiring MFA.
	resp, body = post("/v1/instances/migrate/omega", admTok, "", map[string]any{"source_path": omegaSrv, "slug": "api_omega_1"})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Contains(t, string(body), "TOTP")

	// Admin import with valid OTP succeeds (202 Accepted).
	now = now.Add(31 * time.Second)
	otpCode, err := totp.GenerateCode(admEnr.Secret, now)
	require.NoError(t, err)
	resp, body = post("/v1/instances/migrate/omega", admTok, otpCode, map[string]any{"source_path": omegaSrv, "slug": "api_omega_1"})
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	for _, s := range []string{"API_JOIN_SECRET_XYZ", "API_ADMIN_SECRET_XYZ", "API_CFTOOLS_SECRET_XYZ"} {
		assert.NotContains(t, string(body), s)
	}

	// Verify audit chain integrity and no secret leak in audit_logs.
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)

	rows, err := st.R.ListRecentAudit(ctx, 10)
	require.NoError(t, err)
	found := false
	for _, row := range rows {
		for _, s := range []string{"API_JOIN_SECRET_XYZ", "API_ADMIN_SECRET_XYZ", "API_CFTOOLS_SECRET_XYZ"} {
			assert.NotContains(t, row.MetadataJson, s)
		}
		if row.Action == "instance.migrate_omega" {
			found = true
			assert.Equal(t, audit.ResultSuccess, row.Result)
		}
	}
	assert.True(t, found, "evento instance.migrate_omega deve existir em audit_logs")
}
