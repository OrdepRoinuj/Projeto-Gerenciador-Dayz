package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// pipeListener permite testar WebSocket + HTTP/1.1 em memoria com net.Pipe sem abrir porta TCP.
type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 32), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8740} }

func (l *pipeListener) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	c1, c2 := net.Pipe()
	select {
	case l.ch <- c2:
		return c1, nil
	case <-l.closed:
		_ = c1.Close()
		_ = c2.Close()
		return nil, errors.New("listener closed")
	case <-ctx.Done():
		_ = c1.Close()
		_ = c2.Close()
		return nil, ctx.Err()
	}
}

type fakeConsoleSup struct {
	*fakeSup
	mu      sync.Mutex
	brokers map[string]*rcon.Broker
	lastCmd string
}

func (f *fakeConsoleSup) ConsoleBroker(id string) *rcon.Broker {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.brokers == nil {
		f.brokers = map[string]*rcon.Broker{}
	}
	if f.brokers[id] == nil {
		f.brokers[id] = rcon.NewBroker()
	}
	return f.brokers[id]
}

func (f *fakeConsoleSup) RCon(_ context.Context, _, command string) (string, error) {
	f.mu.Lock()
	f.lastCmd = command
	f.mu.Unlock()
	return "ok: " + command, nil
}

type wsMsg map[string]any

func newConsoleHarness(t *testing.T, accessTTL time.Duration) (
	handler http.Handler,
	st *store.Store,
	svc *auth.Service,
	sup *fakeConsoleSup,
	dialWS func(ctx context.Context, path string, hdr http.Header) (*websocket.Conn, *http.Response, error),
	profilesDir string,
) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	profilesDir = filepath.Join(root, "inst_1", "profiles")
	require.NoError(t, os.MkdirAll(profilesDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "DayZServer_x64.RPT"), []byte("boot line 1\nERROR something\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "mod_secret.json"), []byte(`{"token":"secret"}`), 0o600))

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
	svc = &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: accessTTL, RefreshTTL: time.Hour}
	_, _, err = svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	sup = &fakeConsoleSup{fakeSup: &fakeSup{st: st}}
	srv := &api.Server{Store: st, Sup: sup, Audit: audit.New(st), Auth: svc, Version: "0.1.0"}
	handler = srv.RemoteHandler()

	ln := newPipeListener()
	hs := &http.Server{Handler: handler}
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
	dialWS = func(ctx context.Context, path string, hdr http.Header) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws://127.0.0.1:8740"+path, &websocket.DialOptions{
			HTTPClient: hc,
			HTTPHeader: hdr,
		})
	}
	return
}

func TestLogFilesAllowlistAndHistoricalRead(t *testing.T) {
	handler, _, svc, _, _, _ := newConsoleHarness(t, 15*time.Minute)
	ctx := context.Background()
	sess, err := svc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)

	resp, body := doRec(t, handler, http.MethodGet, "/v1/instances/chernarus_1/logs/files", sess.AccessToken, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var files []struct{ Name string }
	require.NoError(t, json.Unmarshal(body, &files))
	require.Len(t, files, 1)
	assert.Equal(t, "DayZServer_x64.RPT", files[0].Name)

	// Leitura historica permitida.
	resp, body = doRec(t, handler, http.MethodGet, "/v1/instances/chernarus_1/logs?file=DayZServer_x64.RPT", sess.AccessToken, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, string(body), "boot line 1")

	// JSON de mod e traversal bloqueados.
	for _, bad := range []string{"mod_secret.json", "../ord.db", `..\ord.db`} {
		r, _ := doRec(t, handler, http.MethodGet, "/v1/instances/chernarus_1/logs?file="+bad, sess.AccessToken, nil)
		assert.Equal(t, http.StatusBadRequest, r.StatusCode, bad)
	}
}

func TestLogsRESTRedactsForViewerAndPreservesForModeratorAndAdmin(t *testing.T) {
	handler, _, svc, _, _, profilesDir := newConsoleHarness(t, 15*time.Minute)
	ctx := context.Background()

	const (
		ipv4 = "192.168.10.42:2304"
		ipv6 = "[2001:db8::cafe]:2304"
		guid = "0123456789abcdef0123456789abcdef"
		ts1  = "14:22:05"
		ts2  = "2026-12-09 14:22:09.123"
	)
	admContent := ts1 + ` | Player "Fulano" (id=` + guid + `) connected from ` + ipv4 + "\r\n" +
		ts2 + ` | Player "Beltrano" connected from ` + ipv6 + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "DayZServer_x64.ADM"), []byte(admContent), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "DayZServer_x64.RPT"), []byte(admContent), 0o600))

	mkTok := func(name string, role auth.Role) string {
		u, _, err := svc.CreateUser(ctx, name, "SenhaSegura!1234", false)
		require.NoError(t, err)
		require.NoError(t, svc.SetRole(ctx, u.ID, "chernarus_1", role))
		sess, err := svc.Login(ctx, name, "SenhaSegura!1234", "127.0.0.1")
		require.NoError(t, err)
		return sess.AccessToken
	}
	viewerTok := mkTok("log_viewer", auth.RoleViewer)
	modTok := mkTok("log_mod", auth.RoleModerator)
	adminTok := mkTok("log_admin", auth.RoleAdmin)

	for _, query := range []string{
		"/v1/instances/chernarus_1/logs?type=adm",
		"/v1/instances/chernarus_1/logs?type=rpt",
		"/v1/instances/chernarus_1/logs?file=DayZServer_x64.ADM",
	} {
		// Viewer recebe IPv4, IPv6 e GUID redigidos, mantendo timestamps intactos.
		resp, body := doRec(t, handler, http.MethodGet, query, viewerTok, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, query)
		got := string(body)
		assert.NotContains(t, got, "192.168.10.42", query)
		assert.NotContains(t, got, "2001:db8::cafe", query)
		assert.NotContains(t, got, guid, query)
		assert.Contains(t, got, "[redacted]", query)
		assert.Contains(t, got, ts1, "timestamp HH:MM:SS preservado")
		assert.Contains(t, got, ts2, "timestamp completo preservado")

		// Moderator e Admin veem as linhas originais sem redacao.
		for _, tok := range []string{modTok, adminTok} {
			resp, body = doRec(t, handler, http.MethodGet, query, tok, nil)
			require.Equal(t, http.StatusOK, resp.StatusCode, query)
			got = string(body)
			assert.Contains(t, got, ipv4, query)
			assert.Contains(t, got, ipv6, query)
			assert.Contains(t, got, guid, query)
			assert.NotContains(t, got, "[redacted]", query)
		}
	}
}

func TestConsoleWSModeratorViewerConcurrencyAndGoleak(t *testing.T) {
	// Captura goroutines pre-existentes (ex.: go-winio.ioCompletionProcessor de testes anteriores de Named Pipe)
	// antes de criar o harness; t.Cleanup roda em ordem LIFO (fecha st/http.Server antes de checar goleak).
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent, goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"), goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"))
	})

	_, st, svc, sup, dialWS, _ := newConsoleHarness(t, 15*time.Minute)
	ctx := context.Background()

	mod, _, err := svc.CreateUser(ctx, "mod1", "senha-moderador-123", false)
	require.NoError(t, err)
	require.NoError(t, svc.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleModerator))
	modSess, err := svc.Login(ctx, "mod1", "senha-moderador-123", "127.0.0.1")
	require.NoError(t, err)

	view, _, err := svc.CreateUser(ctx, "view1", "senha-viewer-1234", false)
	require.NoError(t, err)
	require.NoError(t, svc.SetRole(ctx, view.ID, "chernarus_1", auth.RoleViewer))
	viewSess, err := svc.Login(ctx, "view1", "senha-viewer-1234", "127.0.0.1")
	require.NoError(t, err)

	// Evento 0x02 com IP e GUID ja no ring buffer.
	sup.ConsoleBroker("chernarus_1").Publish(rcon.ConsoleEvent{
		Source: "rcon",
		Text:   "Player #0 Fulano (192.168.1.50:2304) connected - BE GUID: 0123456789abcdef0123456789abcdef",
	})

	// Checagem de Origin: origem estranha recusada no upgrade.
	_, resp, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", http.Header{"Origin": {"https://evil.example"}})
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}

	// T-41: Moderator envia say -1 teste -> rcon_result correlacionado por id + audit_logs.
	cMod, _, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cMod, wsMsg{"type": "auth", "token": modSess.AccessToken, "source": "interactive"}))
	require.NoError(t, wsjson.Write(ctx, cMod, wsMsg{"type": "rcon", "id": "cmd-1", "command": "say -1 teste"}))
	require.NoError(t, wsjson.Write(ctx, cMod, wsMsg{"type": "rcon", "id": "cmd-bad", "command": "RConPassword nova"}))

	var gotOK, gotBad, gotRPT bool
	deadline := time.After(3 * time.Second)
	for !gotOK || !gotBad || !gotRPT {
		select {
		case <-deadline:
			t.Fatalf("timeout esperando mensagens (gotOK=%v gotBad=%v gotRPT=%v)", gotOK, gotBad, gotRPT)
		default:
		}
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		err := wsjson.Read(rctx, cMod, &m)
		rcancel()
		require.NoError(t, err)
		switch m["type"] {
		case "line":
			if m["source"] == "rpt" {
				gotRPT = true
			}
		case "rcon_result":
			if m["id"] == "cmd-1" {
				assert.Equal(t, true, m["ok"])
				assert.Equal(t, "ok: say -1 teste", m["output"])
				gotOK = true
			}
			if m["id"] == "cmd-bad" {
				assert.Equal(t, false, m["ok"])
				gotBad = true
			}
		}
	}
	_ = cMod.Close(websocket.StatusNormalClosure, "bye")

	// T-42: Viewer recebe IP/GUID como [redacted] e tem comando recusado (403 + access.denied).
	cView, _, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, cView, wsMsg{"type": "auth", "token": viewSess.AccessToken, "source": "interactive"}))
	require.NoError(t, wsjson.Write(ctx, cView, wsMsg{"type": "rcon", "id": "v-1", "command": "players"}))

	var sawRedacted, sawDenied bool
	deadline = time.After(3 * time.Second)
	for !sawRedacted || !sawDenied {
		select {
		case <-deadline:
			t.Fatalf("timeout viewer (sawRedacted=%v sawDenied=%v)", sawRedacted, sawDenied)
		default:
		}
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		err := wsjson.Read(rctx, cView, &m)
		rcancel()
		require.NoError(t, err)
		if m["type"] == "line" && m["source"] == "rcon" {
			txt, _ := m["text"].(string)
			assert.NotContains(t, txt, "192.168.1.50")
			assert.NotContains(t, txt, "0123456789abcdef0123456789abcdef")
			assert.Contains(t, txt, "[redacted]")
			sawRedacted = true
		}
		if m["type"] == "rcon_result" && m["id"] == "v-1" {
			assert.Equal(t, false, m["ok"])
			assert.Contains(t, m["error"], "403")
			sawDenied = true
		}
	}
	_ = cView.Close(websocket.StatusNormalClosure, "bye")

	// T-43: 10 conexoes simultaneas abrem e fecham sem vazar goroutines.
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", nil)
			if err != nil {
				return
			}
			_ = wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": modSess.AccessToken, "source": "interactive"})
			var hello wsMsg
			rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
			_ = wsjson.Read(rctx, c, &hello)
			rcancel()
			_ = c.Close(websocket.StatusNormalClosure, "done")
		}()
	}
	wg.Wait()

	// Verifica auditoria: rcon.send com source=instance_console + access.denied.
	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	var sawRconAudit, sawDeniedAudit bool
	for _, r := range rows {
		if r.Action == "rcon.send" && assert.Contains(t, r.MetadataJson, `"source":"instance_console"`) {
			sawRconAudit = true
		}
		if r.Action == "access.denied" {
			sawDeniedAudit = true
		}
	}
	assert.True(t, sawRconAudit)
	assert.True(t, sawDeniedAudit)
}

func TestConsoleWSExpiresWithJWT(t *testing.T) {
	_, _, svc, _, dialWS, _ := newConsoleHarness(t, 120*time.Millisecond)
	ctx := context.Background()
	sess, err := svc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)

	c, _, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", nil)
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": sess.AccessToken, "source": "interactive"}))

	// Aguarda fechamento automatico na expiracao do JWT.
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		var m wsMsg
		if err := wsjson.Read(rctx, c, &m); err != nil {
			break
		}
	}
	assert.NoError(t, rctx.Err(), "conexao deve fechar automaticamente ao vencer o AccessTTL")
}

func TestConsoleWSAuthOrderAndSourceFilter(t *testing.T) {
	_, _, svc, sup, dialWS, _ := newConsoleHarness(t, 15*time.Minute)
	ctx := context.Background()
	sess, err := svc.Login(ctx, "dono", ownerPW, "127.0.0.1")
	require.NoError(t, err)

	// 1. Slug inexistente sem autenticacao valida: nao deve revelar 400/404 antes do upgrade WS.
	cBad, resp, err := dialWS(ctx, "/api/instances/slug_inexistente/console/ws", nil)
	require.NoError(t, err, "upgrade WS deve ocorrer antes de consultar instancia para evitar enumeracao de slugs")
	if resp != nil {
		assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	}
	require.NoError(t, wsjson.Write(ctx, cBad, wsMsg{"type": "auth", "token": "token-invalido", "source": "interactive"}))
	var dummy wsMsg
	rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
	err = wsjson.Read(rctx, cBad, &dummy)
	rcancel()
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
	_ = cBad.CloseNow()

	// 2. Filtro de fonte: eventos RCon 0x02 so sao encaminhados quando a fonte ativa for "interactive".
	c, _, err := dialWS(ctx, "/api/instances/chernarus_1/console/ws", nil)
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": sess.AccessToken, "source": "rpt"}))

	// Aguarda hello e linhas de backfill RPT.
	gotHello := false
	for !gotHello {
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		err := wsjson.Read(rctx, c, &m)
		rcancel()
		require.NoError(t, err)
		assert.NotEqual(t, "rcon", m["source"], "nao deve enviar eventos RCon quando fonte inicial e rpt")
		if m["type"] == "hello" {
			gotHello = true
		}
	}

	// Publica evento RCon enquanto fonte ativa e "rpt": nao deve ser recebido.
	sup.ConsoleBroker("chernarus_1").Publish(rcon.ConsoleEvent{Source: "rcon", Text: "rcon-while-rpt"})
	{
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 200*time.Millisecond)
		err := wsjson.Read(rctx, c, &m)
		rcancel()
		if err == nil {
			assert.NotEqual(t, "rcon-while-rpt", m["text"])
		}
	}

	// Troca dinamicamente para "interactive" e publica novo evento RCon: deve receber.
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "source", "source": "interactive"}))
	// Pequena espera para o servidor processar a troca antes de publicar evento ao vivo.
	time.Sleep(50 * time.Millisecond)
	sup.ConsoleBroker("chernarus_1").Publish(rcon.ConsoleEvent{Source: "rcon", Text: "rcon-while-interactive"})

	sawLive := false
	deadline := time.After(3 * time.Second)
	for !sawLive {
		select {
		case <-deadline:
			t.Fatal("timeout esperando evento RCon apos trocar fonte para interactive")
		default:
		}
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		err := wsjson.Read(rctx, c, &m)
		rcancel()
		require.NoError(t, err)
		if m["type"] == "line" && m["source"] == "rcon" && m["text"] == "rcon-while-interactive" {
			sawLive = true
		}
	}

	// Troca de volta para "rpt": novo evento RCon nao deve ser encaminhado.
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "source", "source": "rpt"}))
	time.Sleep(50 * time.Millisecond)
	sup.ConsoleBroker("chernarus_1").Publish(rcon.ConsoleEvent{Source: "rcon", Text: "rcon-after-back-to-rpt"})
	for {
		var m wsMsg
		rctx, rcancel := context.WithTimeout(ctx, 200*time.Millisecond)
		err := wsjson.Read(rctx, c, &m)
		rcancel()
		if err != nil {
			break
		}
		assert.NotEqual(t, "rcon-after-back-to-rpt", m["text"])
	}
}
