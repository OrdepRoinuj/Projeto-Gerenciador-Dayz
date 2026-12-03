package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type apiFakeDownloader struct {
	mu    sync.Mutex
	calls []string
}

func (d *apiFakeDownloader) EnqueueDownload(_ context.Context, id, _ string) (string, error) {
	d.mu.Lock()
	d.calls = append(d.calls, id)
	d.mu.Unlock()
	return "job-" + id, nil
}

type steamcmdHarness struct {
	srv     *api.Server
	handler http.Handler
	st      *store.Store
	authSvc *auth.Service
	upd     *updates.Service
	stream  *steamcmd.StreamBroker
	dialWS  func(ctx context.Context, path string, hdr http.Header) (*websocket.Conn, *http.Response, error)
}

func newSteamcmdHarness(t *testing.T, accessTTL time.Duration, wsHandler func(*http.Request) (*http.Response, error)) *steamcmdHarness {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(root, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus", RootPath: filepath.Join(root, "inst_1"),
		MissionTemplate: "t", MissionFolder: "f", PortSlot: 0, GamePort: 2302, QueryPort: 27016,
		RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	authSvc := &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: accessTTL, RefreshTTL: time.Hour}
	_, _, err = authSvc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	aud := audit.New(st)
	stream := steamcmd.NewStreamBroker()
	if wsHandler == nil {
		wsHandler = func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"response":{"result":1,"publishedfiledetails":[]}}`)),
			}, nil
		}
	}
	upd := &updates.Service{
		Cfg: &config.Config{
			ModCheckInterval:    15 * time.Minute,
			ServerCheckInterval: 30 * time.Minute,
		},
		Store:    st,
		Mods:     &apiFakeDownloader{},
		Runner:   &steamcmd.Runner{Path: "fake", Stream: stream},
		Workshop: &workshop.Client{HTTP: &http.Client{Transport: rtFunc(wsHandler)}, BaseURL: "http://workshop.test"},
		Audit:    aud,
	}

	srv := &api.Server{
		Store:       st,
		Sup:         &fakeSup{st: st},
		Updates:     upd,
		Audit:       aud,
		Auth:        authSvc,
		SteamStream: stream,
		Version:     "0.1.0",
	}
	handler := srv.RemoteHandler()

	ln := newPipeListener()
	hs := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = hs.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = hs.Close()
		_ = ln.Close()
		<-done
	})

	hc := &http.Client{Transport: &http.Transport{DialContext: ln.Dial}}
	dialWS := func(ctx context.Context, path string, hdr http.Header) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws://127.0.0.1:8740"+path, &websocket.DialOptions{
			HTTPClient: hc,
			HTTPHeader: hdr,
		})
	}
	return &steamcmdHarness{
		srv:     srv,
		handler: handler,
		st:      st,
		authSvc: authSvc,
		upd:     upd,
		stream:  stream,
		dialWS:  dialWS,
	}
}

func createTestUserWithRole(t *testing.T, svc *auth.Service, username, instID string, role auth.Role) string {
	t.Helper()
	ctx := context.Background()
	u, _, err := svc.CreateUser(ctx, username, ownerPW, false)
	require.NoError(t, err)
	if role != auth.RoleNone {
		require.NoError(t, svc.SetRole(ctx, u.ID, instID, role))
	}
	sess, err := svc.Login(ctx, username, ownerPW, "127.0.0.1")
	require.NoError(t, err)
	return sess.AccessToken
}

func doJSON(t *testing.T, h http.Handler, method, path, token string, payload any) (*http.Response, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8740"+path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	out, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, out
}

func TestUpdatesScheduleAndForceCheckRBACValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	modStarted := make(chan struct{}, 1)
	modRelease := make(chan struct{})
	var blockOnce sync.Once

	h := newSteamcmdHarness(t, 15*time.Minute, func(r *http.Request) (*http.Response, error) {
		blockOnce.Do(func() {
			select {
			case modStarted <- struct{}{}:
			default:
			}
			<-modRelease
		})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"response":{"result":1,"publishedfiledetails":[{"publishedfileid":"111","result":1,"title":"m","time_updated":1732400000,"consumer_app_id":221100}]}}`)),
		}, nil
	})
	_, err := h.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('111', 'm111', 'steam')`)
	require.NoError(t, err)
	_, err = h.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys) VALUES ('chernarus_1', '111', 'mod', 1, 0)`)
	require.NoError(t, err)

	ownerSess, err := h.authSvc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)
	tokOwner := ownerSess.AccessToken
	tokAdmin := createTestUserWithRole(t, h.authSvc, "admin_u", "", auth.RoleAdmin)
	tokMod := createTestUserWithRole(t, h.authSvc, "mod_u", "", auth.RoleModerator)
	tokViewer := createTestUserWithRole(t, h.authSvc, "viewer_u", "chernarus_1", auth.RoleViewer)
	tokNoRole := createTestUserWithRole(t, h.authSvc, "norole_u", "", auth.RoleNone)

	// 1. Sem autenticacao -> 401.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/updates/schedule"},
		{http.MethodPut, "/v1/updates/schedule"},
		{http.MethodPost, "/v1/updates/check"},
	} {
		r, _ := doJSON(t, h.handler, tc.method, tc.path, "", nil)
		assert.Equal(t, http.StatusUnauthorized, r.StatusCode, tc.method+" "+tc.path)
	}

	// 2. Sem papel -> 403 em todas as rotas.
	r, _ := doJSON(t, h.handler, http.MethodGet, "/v1/updates/schedule", tokNoRole, nil)
	assert.Equal(t, http.StatusForbidden, r.StatusCode)

	// 3. Viewer e Moderator podem ler GET /v1/updates/schedule, mas tomam 403 em PUT/POST.
	for _, tok := range []string{tokViewer, tokMod} {
		r, body := doJSON(t, h.handler, http.MethodGet, "/v1/updates/schedule", tok, nil)
		require.Equal(t, http.StatusOK, r.StatusCode)
		var st updates.ScheduleStatus
		require.NoError(t, json.Unmarshal(body, &st))
		assert.EqualValues(t, 900, st.ModCheckIntervalSec)
		assert.EqualValues(t, 1800, st.ServerCheckIntervalSec)

		r, _ = doJSON(t, h.handler, http.MethodPut, "/v1/updates/schedule", tok, map[string]any{
			"mod_check_interval_sec":    300,
			"server_check_interval_sec": 600,
		})
		assert.Equal(t, http.StatusForbidden, r.StatusCode)

		r, _ = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tok, map[string]any{"scope": "mods"})
		assert.Equal(t, http.StatusForbidden, r.StatusCode)
	}

	// 4. Validacao estrita de PUT /v1/updates/schedule (Admin).
	for _, bad := range []any{
		map[string]any{"mod_check_interval_sec": 300, "server_check_interval_sec": 600, "unknown_field": true},
		map[string]any{"mod_check_interval_sec": 300},
		map[string]any{"mod_check_interval_sec": 59, "server_check_interval_sec": 600},
		map[string]any{"mod_check_interval_sec": 300, "server_check_interval_sec": 86401},
		map[string]any{"mod_check_interval_sec": -10, "server_check_interval_sec": 600},
	} {
		r, _ = doJSON(t, h.handler, http.MethodPut, "/v1/updates/schedule", tokAdmin, bad)
		assert.Equal(t, http.StatusBadRequest, r.StatusCode, "payload invalido deve retornar 400: %#v", bad)
	}

	// 5. PUT valido por Admin persiste e retorna 200; GET subsequente reflete o novo valor.
	r, body := doJSON(t, h.handler, http.MethodPut, "/v1/updates/schedule", tokAdmin, map[string]any{
		"mod_check_interval_sec":    300,
		"server_check_interval_sec": 1200,
	})
	require.Equal(t, http.StatusOK, r.StatusCode, string(body))
	var updated updates.ScheduleStatus
	require.NoError(t, json.Unmarshal(body, &updated))
	assert.EqualValues(t, 300, updated.ModCheckIntervalSec)
	assert.EqualValues(t, 1200, updated.ServerCheckIntervalSec)
	assert.Equal(t, "admin_u", updated.UpdatedBy)
	require.NotNil(t, updated.UpdatedAt)

	r, body = doJSON(t, h.handler, http.MethodGet, "/v1/updates/schedule", tokOwner, nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
	var readBack updates.ScheduleStatus
	require.NoError(t, json.Unmarshal(body, &readBack))
	assert.EqualValues(t, 300, readBack.ModCheckIntervalSec)
	assert.EqualValues(t, 1200, readBack.ServerCheckIntervalSec)

	// 6. Validacao de POST /v1/updates/check.
	r, _ = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tokAdmin, map[string]any{"scope": "invalid"})
	assert.Equal(t, http.StatusBadRequest, r.StatusCode)
	r, _ = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tokAdmin, map[string]any{"scope": "mods", "extra": 1})
	assert.Equal(t, http.StatusBadRequest, r.StatusCode)

	// 7. POST /v1/updates/check ("mods") retorna 202 e disparo concorrente retorna 409 Conflict.
	r, body = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tokAdmin, map[string]any{"scope": "mods"})
	require.Equal(t, http.StatusAccepted, r.StatusCode, string(body))
	var fc api.ForceCheckResponse
	require.NoError(t, json.Unmarshal(body, &fc))
	assert.True(t, fc.Accepted)
	assert.Equal(t, updates.ScopeMods, fc.Scope)
	assert.True(t, fc.TriggeredMods)
	assert.False(t, fc.TriggeredServer)
	assert.Equal(t, "admin_u", fc.RequestedBy)

	select {
	case <-modStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando verificacao de mods iniciar")
	}

	r, _ = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tokOwner, map[string]any{"scope": "mods"})
	assert.Equal(t, http.StatusConflict, r.StatusCode, "disparo concorrente no mesmo escopo deve retornar 409")

	close(modRelease)
	h.upd.Wait()

	// Corpo vazio aceito (default "all") apos a execucao anterior encerrar.
	r, body = doJSON(t, h.handler, http.MethodPost, "/v1/updates/check", tokOwner, nil)
	require.Equal(t, http.StatusAccepted, r.StatusCode, string(body))
	var fcAll api.ForceCheckResponse
	require.NoError(t, json.Unmarshal(body, &fcAll))
	assert.Equal(t, updates.ScopeAll, fcAll.Scope)
	h.upd.Wait()

	// 8. Cadeia de auditoria integra e sem registros duplicados nem segredos.
	_, err = audit.Verify(ctx, h.st)
	require.NoError(t, err)

	schedRows, err := h.st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "updates.schedule_update", Lim: 10})
	require.NoError(t, err)
	require.Len(t, schedRows, 1, "deve haver exatamente 1 registro de auditoria para updates.schedule_update")
	assert.Equal(t, audit.ActorUser, schedRows[0].ActorType)
	assert.Equal(t, "admin_u", schedRows[0].ActorID)
	assert.Equal(t, audit.ResultSuccess, schedRows[0].Result)
	assert.Contains(t, schedRows[0].MetadataJson, `"mod_check_interval_sec":300`)

	checkRows, err := h.st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "updates.check_forced", Lim: 10})
	require.NoError(t, err)
	require.Len(t, checkRows, 3, "2 sucessos (mods, all) + 1 conflito (409)")
	for _, row := range checkRows {
		assert.Equal(t, audit.ActorUser, row.ActorType)
		assert.NotContains(t, strings.ToLower(row.MetadataJson), "password")
		assert.NotContains(t, strings.ToLower(row.MetadataJson), "token")
	}
}

func TestSteamcmdConsoleWSAuthOriginReadOnlyAndGoleak(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	h := newSteamcmdHarness(t, 15*time.Minute, nil)
	ctx := context.Background()
	tokViewer := createTestUserWithRole(t, h.authSvc, "viewer_ws", "chernarus_1", auth.RoleViewer)
	tokNoRole := createTestUserWithRole(t, h.authSvc, "norole_ws", "", auth.RoleNone)

	// 1. Origin nao permitida -> 403 no handshake.
	_, resp, err := h.dialWS(ctx, "/api/steamcmd/console/ws", http.Header{"Origin": []string{"https://evil.example"}})
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 2. Primeira mensagem diferente de "auth" -> 1008.
	cBadType, _, err := h.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cBadType, wsMsg{"type": "ping"}))
	var dummy wsMsg
	err = wsjson.Read(ctx, cBadType, &dummy)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
	_ = cBadType.CloseNow()

	// 3. Token invalido -> 1008.
	cBadTok, _, err := h.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cBadTok, wsMsg{"type": "auth", "token": "invalido"}))
	err = wsjson.Read(ctx, cBadTok, &dummy)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
	_ = cBadTok.CloseNow()

	// 4. Usuario sem papel -> 1008 + access.denied auditado.
	cNoRole, _, err := h.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cNoRole, wsMsg{"type": "auth", "token": tokNoRole}))
	err = wsjson.Read(ctx, cNoRole, &dummy)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
	_ = cNoRole.CloseNow()

	deniedRows, err := h.st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "access.denied", Lim: 10})
	require.NoError(t, err)
	require.NotEmpty(t, deniedRows)
	assert.Contains(t, deniedRows[0].MetadataJson, "GET /api/steamcmd/console/ws")

	// 5. Publica snapshot inicial (incluindo linha com segredo que deve sair redigida).
	h.stream.Publish(steamcmd.StreamEvent{
		Kind:      steamcmd.KindCmd,
		JobID:     "01SNAP",
		Operation: "download_mod",
		Text:      "steamcmd +login dono_dayz MinhaSenha123 99999 +workshop_download_item 221100 1559212036 validate +quit",
	})

	// 6. Viewer conecta, contabiliza em WSClients(), recebe hello + snapshot sanitizado + live + rejeita escrita.
	c, _, err := h.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": tokViewer}))

	var hello wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &hello))
	assert.Equal(t, "hello", hello["type"])
	assert.Equal(t, true, hello["read_only"])
	assert.Equal(t, 1, h.srv.WSClients())

	var snapMsg wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &snapMsg))
	assert.Equal(t, "event", snapMsg["type"])
	assert.Equal(t, steamcmd.KindCmd, snapMsg["kind"])
	assert.Equal(t, "01SNAP", snapMsg["job_id"])
	assert.NotContains(t, snapMsg["text"], "MinhaSenha123")
	assert.NotContains(t, snapMsg["text"], "99999")
	assert.Contains(t, snapMsg["text"], "[redacted]")

	// Evento ao vivo com progresso.
	pct := 55.5
	h.stream.Publish(steamcmd.StreamEvent{
		Kind:      steamcmd.KindStdout,
		JobID:     "01SNAP",
		Operation: "download_mod",
		Text:      "Update state (0x61) downloading, progress: 55.50",
		Progress:  &pct,
	})
	var liveMsg wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &liveMsg))
	assert.Equal(t, "event", liveMsg["type"])
	assert.Equal(t, steamcmd.KindStdout, liveMsg["kind"])
	assert.InDelta(t, 55.5, liveMsg["progress"], 0.01)

	// Tentativa de escrita/controle pelo cliente e rejeitada sem executar nada.
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "rcon", "command": "#shutdown"}))
	var errMsg wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &errMsg))
	assert.Equal(t, "error", errMsg["type"])
	assert.Contains(t, errMsg["error"], "somente leitura")

	_ = c.Close(websocket.StatusNormalClosure, "bye")
	require.Eventually(t, func() bool {
		return h.srv.WSClients() == 0
	}, 2*time.Second, 10*time.Millisecond)
}

func TestSteamcmdConsoleWSBackpressureDroppedAndTTLExpiry(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	// 1. Backpressure: rajada acima do buffer do assinante/outCh gera evento "dropped" sem bloquear.
	h := newSteamcmdHarness(t, 15*time.Minute, nil)
	ctx := context.Background()
	tokViewer := createTestUserWithRole(t, h.authSvc, "slow_viewer", "chernarus_1", auth.RoleViewer)

	c, _, err := h.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": tokViewer}))

	var hello wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &hello))
	require.Equal(t, "hello", hello["type"])

	// Publica rajada rapida enquanto o cliente nao le (128 buffer sub + 256 outCh -> >500 forca drops).
	for range 700 {
		h.stream.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Operation: "download_mod", Text: strings.Repeat("Z", 128)})
	}
	// Publica mais 1 evento apos o cliente comecar a drenar para garantir flush do contador dropped.
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sawDropped := false
	for i := 0; i < 600 && !sawDropped; i++ {
		if i == 200 {
			h.stream.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStatus, Operation: "download_mod", Text: "apos rajada"})
		}
		var m wsMsg
		if err := wsjson.Read(rctx, c, &m); err != nil {
			break
		}
		if m["type"] == "dropped" {
			sawDropped = true
			assert.Greater(t, m["count"], float64(0))
		}
	}
	assert.True(t, sawDropped, "cliente lento deve receber sinalizacao dropped sob backpressure")
	_ = c.Close(websocket.StatusNormalClosure, "done")

	// 2. Expiracao por AccessTTL encerra a conexao com StatusNormalClosure.
	hShort := newSteamcmdHarness(t, 1500*time.Millisecond, nil)
	tokShort := createTestUserWithRole(t, hShort.authSvc, "ttl_viewer", "chernarus_1", auth.RoleViewer)

	cShort, _, err := hShort.dialWS(ctx, "/api/steamcmd/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cShort, wsMsg{"type": "auth", "token": tokShort}))

	var helloShort wsMsg
	require.NoError(t, wsjson.Read(ctx, cShort, &helloShort))
	require.Equal(t, "hello", helloShort["type"])

	ectx, ecancel := context.WithTimeout(ctx, 4*time.Second)
	defer ecancel()
	var after wsMsg
	err = wsjson.Read(ectx, cShort, &after)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusNormalClosure, websocket.CloseStatus(err))
	_ = cShort.CloseNow()
}
