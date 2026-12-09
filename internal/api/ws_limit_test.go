package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type wsLimitHarness struct {
	srv    *api.Server
	svc    *auth.Service
	dialWS func(ctx context.Context, path string) (*websocket.Conn, *http.Response, error)
}

func newWSLimitHarness(t *testing.T) *wsLimitHarness {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(root, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	for i, id := range []string{"chernarus_1", "deerisle_1"} {
		instDir := filepath.Join(root, id)
		require.NoError(t, os.MkdirAll(filepath.Join(instDir, "profiles"), 0o750))
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
			ID: id, Name: id, RootPath: instDir, MissionTemplate: "t", MissionFolder: "f",
			PortSlot: int64(i), GamePort: int64(2302 + 100*i), QueryPort: int64(27016 + 10*i),
			RconPort: int64(2310 + 100*i), RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60,
			CreatedAt: 1, UpdatedAt: 1,
		}))
	}

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	svc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
	}
	_, _, err = svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	srvCtx, cancelSrv := context.WithCancel(ctx)
	ln := newPipeListener()
	srv := &api.Server{
		Store:       st,
		Sup:         &fakeConsoleSup{fakeSup: &fakeSup{st: st}},
		Audit:       audit.New(st),
		Auth:        svc,
		SteamStream: steamcmd.NewStreamBroker(),
		Version:     "teste",
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeRemote(srvCtx, ln, "", "")
	}()
	t.Cleanup(func() {
		cancelSrv()
		_ = ln.Close()
		<-done
	})

	hc := &http.Client{Transport: &http.Transport{DialContext: ln.Dial}}
	dialWS := func(ctx context.Context, path string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws://127.0.0.1:8740"+path, &websocket.DialOptions{HTTPClient: hc})
	}
	return &wsLimitHarness{srv: srv, svc: svc, dialWS: dialWS}
}

func openAuthedWS(t *testing.T, h *wsLimitHarness, path, tok string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := h.dialWS(ctx, path)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": tok}))
	var hello wsMsg
	require.NoError(t, wsjson.Read(ctx, c, &hello))
	require.Equal(t, "hello", hello["type"])
	return c
}

func TestWSLimitsPerPrincipalAcrossAllEndpointsAndRelease(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	h := newWSLimitHarness(t)
	tok1 := createTestUserWithRole(t, h.svc, "ws_user1", "", auth.RoleViewer)
	tok2 := createTestUserWithRole(t, h.svc, "ws_user2", "", auth.RoleViewer)

	// Abre 8 conexoes simultaneas para ws_user1 somando events, console e steamcmd/console/ws.
	paths := []string{
		"/api/events",
		"/api/events",
		"/api/events",
		"/api/instances/chernarus_1/console/ws",
		"/api/instances/chernarus_1/console/ws",
		"/api/instances/chernarus_1/console/ws",
		"/api/steamcmd/console/ws",
		"/api/steamcmd/console/ws",
	}
	require.Len(t, paths, api.DefaultMaxWSPerPrincipal)

	conns := make([]*websocket.Conn, 0, len(paths))
	for _, p := range paths {
		conns = append(conns, openAuthedWS(t, h, p, tok1))
	}
	t.Cleanup(func() {
		for _, c := range conns {
			_ = c.CloseNow()
		}
	})

	// A 9a conexao do mesmo principal e recusada com encerramento limpo (1013 / 429) em todos os 3 endpoints.
	for _, p := range []string{"/api/events", "/api/instances/chernarus_1/console/ws", "/api/steamcmd/console/ws"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, _, err := h.dialWS(ctx, p)
		require.NoError(t, err, p)
		require.NoError(t, wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": tok1}), p)
		var m wsMsg
		err = wsjson.Read(ctx, c, &m)
		cancel()
		require.Error(t, err, "9a conexao em %s deve ser bloqueada", p)
		assert.Equal(t, websocket.StatusTryAgainLater, websocket.CloseStatus(err), p)
		_ = c.CloseNow()
	}

	// Outro principal continua conectando normalmente.
	cOther := openAuthedWS(t, h, "/api/events", tok2)
	_ = cOther.Close(websocket.StatusNormalClosure, "bye")

	// Fechar 1 conexao de ws_user1 libera o slot no defer e permite nova conexao.
	_ = conns[0].Close(websocket.StatusNormalClosure, "release")
	conns = conns[1:]

	var reopened *websocket.Conn
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c, _, err := h.dialWS(ctx, "/api/events")
		if err != nil {
			return false
		}
		if err := wsjson.Write(ctx, c, wsMsg{"type": "auth", "token": tok1}); err != nil {
			_ = c.CloseNow()
			return false
		}
		var hello wsMsg
		if err := wsjson.Read(ctx, c, &hello); err != nil || hello["type"] != "hello" {
			_ = c.CloseNow()
			return false
		}
		reopened = c
		return true
	}, 3*time.Second, 25*time.Millisecond, "fechar conexao deve liberar contador do principal")
	_ = reopened.Close(websocket.StatusNormalClosure, "done")

	for _, c := range conns {
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}
	conns = nil
	require.Eventually(t, func() bool {
		return h.srv.WSClients() == 0
	}, 3*time.Second, 20*time.Millisecond)
}

func TestWSLimitsPerInstanceReturns429AndReleasesUnderConcurrency(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	h := newWSLimitHarness(t)
	tokA := createTestUserWithRole(t, h.svc, "inst_u1", "", auth.RoleViewer)
	tokB := createTestUserWithRole(t, h.svc, "inst_u2", "", auth.RoleViewer)
	tokC := createTestUserWithRole(t, h.svc, "inst_u3", "", auth.RoleViewer)
	tokD := createTestUserWithRole(t, h.svc, "inst_u4", "", auth.RoleViewer)

	// Preenche chernarus_1 ate o teto de 16 conexoes (6 + 6 + 4 de 3 usuarios distintos).
	var conns []*websocket.Conn
	t.Cleanup(func() {
		for _, c := range conns {
			_ = c.CloseNow()
		}
	})
	for i := range 6 {
		_ = i
		conns = append(conns, openAuthedWS(t, h, "/api/instances/chernarus_1/console/ws", tokA))
	}
	for i := range 6 {
		_ = i
		conns = append(conns, openAuthedWS(t, h, "/api/instances/chernarus_1/console/ws", tokB))
	}
	for i := range 4 {
		_ = i
		conns = append(conns, openAuthedWS(t, h, "/api/instances/chernarus_1/console/ws", tokC))
	}
	require.Len(t, conns, api.DefaultMaxWSPerInstance)

	// 17a conexao em chernarus_1 (mesmo de outro usuario) recebe HTTP 429 Too Many Requests antes do upgrade.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, resp, err := h.dialWS(ctx, "/api/instances/chernarus_1/console/ws")
	cancel()
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

	// Outra instancia (deerisle_1) continua aceitando conexoes normalmente.
	cOtherInst := openAuthedWS(t, h, "/api/instances/deerisle_1/console/ws", tokD)
	_ = cOtherInst.Close(websocket.StatusNormalClosure, "bye")

	// Fecha todas as 16 conexoes e confirma liberacao completa.
	for _, c := range conns {
		_ = c.Close(websocket.StatusNormalClosure, "release")
	}
	conns = nil
	require.Eventually(t, func() bool {
		return h.srv.WSClients() == 0
	}, 3*time.Second, 20*time.Millisecond)

	// Estresse concorrente (-race): 24 goroutines de 4 usuarios competindo por chernarus_1 (teto 16).
	tokens := []string{tokA, tokB, tokC, tokD}
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		rejected  atomic.Int32
	)
	hold := make(chan struct{})
	ready := make(chan struct{}, 24)
	for i := range 24 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tok := tokens[idx%len(tokens)]
			dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
			c, resp, err := h.dialWS(dctx, "/api/instances/chernarus_1/console/ws")
			dcancel()
			if err != nil {
				if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
					rejected.Add(1)
				}
				ready <- struct{}{}
				return
			}
			actx, acancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = wsjson.Write(actx, c, wsMsg{"type": "auth", "token": tok})
			var m wsMsg
			rerr := wsjson.Read(actx, c, &m)
			acancel()
			if rerr != nil || m["type"] != "hello" {
				if websocket.CloseStatus(rerr) == websocket.StatusTryAgainLater {
					rejected.Add(1)
				}
				_ = c.CloseNow()
				ready <- struct{}{}
				return
			}
			succeeded.Add(1)
			ready <- struct{}{}
			<-hold
			_ = c.Close(websocket.StatusNormalClosure, fmt.Sprintf("done-%d", idx))
		}(i)
	}
	for range 24 {
		<-ready
	}
	assert.LessOrEqual(t, int(succeeded.Load()), api.DefaultMaxWSPerInstance, "nunca pode exceder teto por instancia")
	assert.Equal(t, api.DefaultMaxWSPerInstance, int(succeeded.Load()), "todas as 16 vagas devem ser preenchidas")
	assert.Equal(t, 8, int(rejected.Load()), "as 8 conexoes excedentes devem ser rejeitadas com 429/1013")

	close(hold)
	wg.Wait()
	require.Eventually(t, func() bool {
		return h.srv.WSClients() == 0
	}, 3*time.Second, 20*time.Millisecond)
}
