package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// TestHelperSleepProcess atua como processo filho destacado para simular um DayZServer_x64.exe
// em execucao durante o reinicio do daemon. Em execucoes normais de 'go test', retorna na hora.
func TestHelperSleepProcess(t *testing.T) {
	if os.Getenv("ORDD_TEST_SLEEP_HELPER") != "1" {
		return
	}
	time.Sleep(2 * time.Minute)
}

func TestNewBootJWTSecretUniqueness(t *testing.T) {
	_, err := newBootJWTSecret("curto")
	require.Error(t, err)

	base := strings.Repeat("k", 32)
	s1, err := newBootJWTSecret(base)
	require.NoError(t, err)
	s2, err := newBootJWTSecret(base)
	require.NoError(t, err)
	assert.Len(t, s1, 32)
	assert.Len(t, s2, 32)
	assert.NotEqual(t, s1, s2, "cada boot do daemon deriva uma chave JWT distinta")
	assert.NotEqual(t, []byte(base), s1)
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

func testPipeName(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\ordd-cr004-%d`, time.Now().UnixNano())
	}
	return filepath.Join(t.TempDir(), "ordd.sock")
}

func TestDaemonBootInvalidatesSessionsWithoutStoppingInstances(t *testing.T) {
	const (
		ownerUser = "dono"
		ownerPass = "senha-dono-cr004-123"
		jwtSecret = "segredo-jwt-fixo-com-mais-de-32-bytes-0123456789"
	)

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "data", "ord.db")
	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)

	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	seedAuth := &auth.Service{
		Store: st, Box: box, Secret: []byte(jwtSecret),
		AccessTTL: 15 * time.Minute, RefreshTTL: 168 * time.Hour,
	}
	owner, enr, err := seedAuth.InitOwner(ctx, ownerUser, ownerPass)
	require.NoError(t, err)
	apiKey, err := seedAuth.CreateAPIKey(ctx, owner.ID, "ci", auth.RoleViewer, "", 24*time.Hour)
	require.NoError(t, err)

	// Sobe um processo destacado simulando um DayZServer_x64.exe ja em execucao antes do boot do daemon.
	selfExe, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Setenv("ORDD_TEST_SLEEP_HELPER", "1"))
	spawnRes, err := proc.Spawn(proc.SpawnSpec{
		Exe:         selfExe,
		CommandLine: fmt.Sprintf(`"%s" -test.run=^TestHelperSleepProcess$`, selfExe),
		Args:        []string{"-test.run=^TestHelperSleepProcess$"},
		Dir:         t.TempDir(),
	})
	_ = os.Unsetenv("ORDD_TEST_SLEEP_HELPER")
	require.NoError(t, err)
	liveProc := spawnRes.Process
	t.Cleanup(func() {
		_ = liveProc.Kill()
		liveProc.Close()
	})
	require.True(t, liveProc.Alive())

	rconEnc, err := box.Encrypt("rcon-secret-cr004")
	require.NoError(t, err)
	adminEnc, err := box.Encrypt("admin-secret-cr004")
	require.NoError(t, err)
	instRoot := filepath.Join(dir, "instances", "chernarus_1")
	require.NoError(t, os.MkdirAll(filepath.Join(instRoot, "profiles"), 0o750))
	ident := liveProc.Identity()
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus", RootPath: instRoot,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310,
		RconPasswordEnc: rconEnc, CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "chernarus_1", Hostname: "Chernarus", AdminPasswordEnc: adminEnc, MaxPlayers: 60,
	}))
	_, err = st.Write.ExecContext(ctx,
		`UPDATE instances SET status = 'running', desired_state = 'running', pid = ?, pid_started_at = ?, pid_executable_path = ? WHERE id = 'chernarus_1'`,
		ident.PID, ident.StartedAt, ident.Exe)
	require.NoError(t, err)
	require.NoError(t, st.Close())

	startDaemon := func() (baseURL string, stop func()) {
		addr := freeTCPAddr(t)
		envMap := map[string]string{
			"ORD_ENV":                   "development",
			"ORD_DATA_DIR":              dir,
			"ORD_DB_PATH":               dbPath,
			"ORD_MASTER_KEY":            hex.EncodeToString(key),
			"ORD_JWT_SECRET":            jwtSecret,
			"ORD_API_BIND":              addr,
			"ORD_LIVENESS_INTERVAL_SEC": "3600",
		}
		cfg, err := config.Load(nil, func(k string) string { return envMap[k] })
		require.NoError(t, err)

		d, closeLog, err := openDaemon(ctx, cfg, nil, testPipeName(t))
		require.NoError(t, err)

		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- d.body(runCtx) }()

		var stopOnce sync.Once
		stop = func() {
			stopOnce.Do(func() {
				cancel()
				require.NoError(t, <-done)
				require.NoError(t, d.st.Close())
				closeLog()
			})
		}
		t.Cleanup(stop)

		baseURL = "http://" + addr
		require.Eventually(t, func() bool {
			req, err := http.NewRequest(http.MethodGet, baseURL+"/v1/health", nil)
			if err != nil {
				return false
			}
			req.Header.Set("Authorization", "Bearer "+apiKey.Plain)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return false
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		}, 10*time.Second, 50*time.Millisecond, "daemon HTTP deve responder /v1/health")

		return baseURL, stop
	}

	doReq := func(method, url, bearer, cookie string, body any) (*http.Response, []byte) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, url, rd)
		require.NoError(t, err)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp, data
	}

	// ---- Boot #1: faz login e confirma sessao + instancia rodando ----
	url1, stop1 := startDaemon()
	resp, body := doReq(http.MethodPost, url1+"/api/auth/login", "", "", api.LoginRequest{
		Username: ownerUser, Password: ownerPass,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var sess1 auth.Session
	require.NoError(t, json.Unmarshal(body, &sess1))
	require.NotEmpty(t, sess1.AccessToken)

	var cookie1 *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == api.RefreshCookie {
			cookie1 = c
			break
		}
	}
	require.NotNil(t, cookie1)
	assert.Zero(t, cookie1.MaxAge)
	assert.True(t, cookie1.Expires.IsZero())

	resp, body = doReq(http.MethodGet, url1+"/v1/instances", sess1.AccessToken, "", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var insts []api.Instance
	require.NoError(t, json.Unmarshal(body, &insts))
	require.Len(t, insts, 1)
	assert.Equal(t, "running", insts[0].Runtime.Status)
	require.NotNil(t, insts[0].Runtime.PID)
	assert.EqualValues(t, ident.PID, *insts[0].Runtime.PID)

	stop1()
	assert.True(t, liveProc.Alive(), "parar o daemon nao pode derrubar a instancia")

	// ---- Boot #2 (reinicio do daemon): sessao antiga falha com 401; instancia segue viva ----
	url2, stop2 := startDaemon()
	defer stop2()

	assert.True(t, liveProc.Alive(), "reinicio do daemon e invalidacao de sessoes nao afetam o processo da instancia")

	// Access token (JWT) da execucao anterior falha com 401 mesmo antes do AccessTTL vencer.
	resp, _ = doReq(http.MethodGet, url2+"/api/auth/me", sess1.AccessToken, "", nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "JWT anterior deve falhar com 401 apos boot")
	resp, _ = doReq(http.MethodGet, url2+"/v1/instances", sess1.AccessToken, "", nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "JWT anterior nao acessa /v1 apos boot")

	// Refresh token da execucao anterior tambem falha com 401 e limpa o cookie.
	resp, _ = doReq(http.MethodPost, url2+"/api/auth/refresh", "", api.RefreshCookie+"="+cookie1.Value, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "refresh token anterior deve falhar com 401 apos boot")
	var cleared *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == api.RefreshCookie {
			cleared = c
			break
		}
	}
	require.NotNil(t, cleared)
	assert.Empty(t, cleared.Value)
	assert.Less(t, cleared.MaxAge, 0)

	// API key persistida continua funcionando e confirma que a instancia segue running com o mesmo PID.
	resp, body = doReq(http.MethodGet, url2+"/v1/instances", apiKey.Plain, "", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &insts))
	require.Len(t, insts, 1)
	assert.Equal(t, "running", insts[0].Runtime.Status)
	require.NotNil(t, insts[0].Runtime.PID)
	assert.EqualValues(t, ident.PID, *insts[0].Runtime.PID)

	// Novo login apos o boot funciona normalmente.
	resp, body = doReq(http.MethodPost, url2+"/api/auth/login", "", "", api.LoginRequest{
		Username: ownerUser, Password: ownerPass,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var sess2 auth.Session
	require.NoError(t, json.Unmarshal(body, &sess2))
	resp, _ = doReq(http.MethodGet, url2+"/api/auth/me", sess2.AccessToken, "", nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// Encerra o daemon #2 antes de inspecionar auditoria e arquivo de log.
	stop2()
	assert.True(t, liveProc.Alive(), "instancia segue viva apos segundo ciclo do daemon")

	// ---- Auditoria integra e zero vazamento de segredos em audit_logs e ordd.log ----
	checkStore, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	defer func() { _ = checkStore.Close() }()

	auditKey, err := audit.DeriveKey(key)
	require.NoError(t, err)
	nVerified, err := audit.Verify(ctx, checkStore, auditKey)
	require.NoError(t, err, "cadeia de auditoria deve permanecer integra")
	assert.Greater(t, nVerified, 0)

	rt1HashSum := sha256.Sum256([]byte(cookie1.Value))
	rt1Hash := hex.EncodeToString(rt1HashSum[:])
	secretsToForbid := []string{
		cookie1.Value, rt1Hash, sess1.AccessToken, sess2.AccessToken,
		jwtSecret, ownerPass, enr.Secret, apiKey.Plain,
	}

	rows, err := checkStore.R.ListAuditChain(ctx)
	require.NoError(t, err)
	foundBootRevoke := false
	for _, r := range rows {
		if r.Action == "auth.sessions_revoked_on_boot" {
			foundBootRevoke = true
			assert.Equal(t, audit.ActorSystem, r.ActorType)
			assert.Equal(t, "ordd", r.ActorID)
			assert.Equal(t, audit.ResultSuccess, r.Result)
			assert.Contains(t, r.MetadataJson, `"revoked_count":1`)
			assert.Contains(t, r.MetadataJson, `"reason":"daemon_boot"`)
		}
		for _, sec := range secretsToForbid {
			assert.NotContains(t, r.MetadataJson, sec, "auditoria nao pode conter segredos")
		}
	}
	assert.True(t, foundBootRevoke, "evento de revogacao no boot deve constar na auditoria")

	logBytes, err := os.ReadFile(filepath.Join(dir, "logs", "ordd.log"))
	require.NoError(t, err)
	logText := string(logBytes)
	for _, sec := range secretsToForbid {
		assert.NotContains(t, logText, sec, "ordd.log nao pode conter tokens, hashes ou segredos")
	}
}

func TestOpenDaemonLoadsOperationalPoliciesOnBoot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "data", "ord.db")
	key, err := secrets.GenerateKey()
	require.NoError(t, err)

	st, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyClientUpdateMaxDelaySec, Value: "120", UpdatedBy: "owner", UpdatedAt: 1000,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyDepotKeepVersions, Value: "5", UpdatedBy: "owner", UpdatedAt: 1000,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyLogRetentionDays, Value: "7", UpdatedBy: "owner", UpdatedAt: 1000,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyWipeRetentionDays, Value: "15", UpdatedBy: "owner", UpdatedAt: 1000,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicySteamCMDRetries, Value: "6", UpdatedBy: "owner", UpdatedAt: 1000,
	}))
	require.NoError(t, st.Close())

	envMap := map[string]string{
		"ORD_ENV":        "development",
		"ORD_DATA_DIR":   dir,
		"ORD_DB_PATH":    dbPath,
		"ORD_MASTER_KEY": hex.EncodeToString(key),
	}
	cfg, err := config.Load(nil, func(k string) string { return envMap[k] })
	require.NoError(t, err)

	d, closeLog, err := openDaemon(ctx, cfg, nil, testPipeName(t))
	require.NoError(t, err)
	defer func() {
		_ = d.st.Close()
		closeLog()
	}()

	require.NotNil(t, d.policies)
	assert.Equal(t, 2*time.Minute, d.policies.ClientUpdateMaxDelay())
	assert.Equal(t, 5, d.policies.DepotKeepVersions())
	assert.Equal(t, 7, d.policies.LogRetentionDays())
	assert.Equal(t, 15, d.policies.WipeRetentionDays())
	assert.Equal(t, 6, d.policies.SteamCMDRetries())

	assert.Same(t, d.policies, d.upd.Policies)
	assert.Same(t, d.policies, d.bk.Policies)
	assert.Same(t, d.policies, d.mods.Policies)
	require.NotNil(t, d.mods.Runner.RetriesFunc)
	assert.Equal(t, 6, d.mods.Runner.RetriesFunc())
}
