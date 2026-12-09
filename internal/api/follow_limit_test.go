package api_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

type streamTestHarness struct {
	srv       *api.Server
	svc       *auth.Service
	ln        *pipeListener
	hc        *http.Client
	root      string
	dialWS    func(ctx context.Context, path string) (*websocket.Conn, *http.Response, error)
	rptPathOf func(instID string) string
}

func newStreamTestHarness(t *testing.T, readHeaderTimeout, readTimeout time.Duration) *streamTestHarness {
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
		profDir := filepath.Join(instDir, "profiles")
		require.NoError(t, os.MkdirAll(profDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(profDir, "DayZServer_x64.RPT"), []byte("inicio-"+id+"\n"), 0o640))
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
		Store:             st,
		Sup:               &fakeConsoleSup{fakeSup: &fakeSup{st: st}},
		Audit:             audit.New(st),
		Auth:              svc,
		SteamStream:       steamcmd.NewStreamBroker(),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		Version:           "teste",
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
	return &streamTestHarness{
		srv:    srv,
		svc:    svc,
		ln:     ln,
		hc:     hc,
		root:   root,
		dialWS: dialWS,
		rptPathOf: func(instID string) string {
			return filepath.Join(root, instID, "profiles", "DayZServer_x64.RPT")
		},
	}
}

func TestHTTPReadTimeoutAppliesToSlowBodyButNotWebSocketsOrFollow(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	const shortReadTimeout = 250 * time.Millisecond
	h := newStreamTestHarness(t, 200*time.Millisecond, shortReadTimeout)
	tok := createTestUserWithRole(t, h.svc, "timeout_user", "", auth.RoleViewer)

	// 1. Cliente HTTP lento (headers enviados, corpo travado) deve encerrar por ReadTimeout.
	rawConn, err := h.ln.Dial(context.Background(), "tcp", "127.0.0.1:8740")
	require.NoError(t, err)
	_, err = io.WriteString(rawConn, "POST /api/auth/login HTTP/1.1\r\nHost: 127.0.0.1:8740\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"username\":\"")
	require.NoError(t, err)
	require.NoError(t, rawConn.SetReadDeadline(time.Now().Add(2*time.Second)))
	respLine, readErr := bufio.NewReader(rawConn).ReadString('\n')
	_ = rawConn.Close()
	// O servidor fecha a conexao ou responde 400/408 apos ReadTimeout (~250ms), nunca travando.
	if readErr == nil {
		assert.NotContains(t, respLine, "200 OK")
	}

	// 2. Os 3 endpoints WebSocket devem limpar o deadline de leitura e permanecer vivos alem de ReadTimeout.
	wsPaths := []string{
		"/api/events",
		"/api/instances/chernarus_1/console/ws",
		"/api/steamcmd/console/ws",
	}
	conns := make([]*websocket.Conn, 0, len(wsPaths))
	readCtx, cancelReaders := context.WithCancel(context.Background())
	var readerWG sync.WaitGroup
	for _, p := range wsPaths {
		dctx, dcancel := context.WithTimeout(context.Background(), 3*time.Second)
		c, _, derr := h.dialWS(dctx, p)
		require.NoError(t, derr, p)
		require.NoError(t, wsjson.Write(dctx, c, wsMsg{"type": "auth", "token": tok}), p)
		var hello wsMsg
		require.NoError(t, wsjson.Read(dctx, c, &hello), p)
		dcancel()
		require.Equal(t, "hello", hello["type"], p)
		conns = append(conns, c)
		// coder/websocket exige um leitor ativo no cliente para processar frames PONG durante c.Ping().
		readerWG.Add(1)
		go func(conn *websocket.Conn) {
			defer readerWG.Done()
			for {
				if _, _, rerr := conn.Read(readCtx); rerr != nil {
					return
				}
			}
		}(c)
	}
	t.Cleanup(func() {
		cancelReaders()
		for _, c := range conns {
			_ = c.CloseNow()
		}
		readerWG.Wait()
	})

	// 3. Stream GET /v1/instances/chernarus_1/logs?follow=1 tambem deve sobreviver alem de ReadTimeout.
	followCtx, cancelFollow := context.WithCancel(context.Background())
	defer cancelFollow()
	req, err := http.NewRequestWithContext(followCtx, http.MethodGet, "http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt&follow=1", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := h.hc.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	br := bufio.NewReader(resp.Body)
	firstLine, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "inicio-chernarus_1\n", firstLine)

	// Aguarda mais de 1.6x ReadTimeout (~400ms) para comprovar que nenhuma conexao caiu em 250ms.
	time.Sleep(400 * time.Millisecond)

	assert.Equal(t, len(wsPaths), h.srv.WSClients(), "todos os 3 WebSockets devem permanecer conectados apos ReadTimeout")
	for i, c := range conns {
		pctx, pcancel := context.WithTimeout(context.Background(), 2*time.Second)
		perr := c.Ping(pctx)
		pcancel()
		require.NoError(t, perr, "WebSocket %s nao deve cair apos ReadTimeout", wsPaths[i])
	}

	// Acrescenta linha nova no .RPT apos ReadTimeout e confirma que follow=1 continua entregando.
	f, err := os.OpenFile(h.rptPathOf("chernarus_1"), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("linha-apos-timeout\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		ln, rerr := br.ReadString('\n')
		if rerr != nil {
			errCh <- rerr
			return
		}
		lineCh <- ln
	}()
	select {
	case got := <-lineCh:
		assert.Equal(t, "linha-apos-timeout\n", got)
	case rerr := <-errCh:
		t.Fatalf("stream follow=1 caiu antes de entregar nova linha: %v", rerr)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando nova linha no stream follow=1")
	}

	cancelFollow()
	_ = resp.Body.Close()
	cancelReaders()
	for _, c := range conns {
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}
	conns = nil
	readerWG.Wait()
	require.Eventually(t, func() bool {
		return h.srv.WSClients() == 0
	}, 3*time.Second, 20*time.Millisecond)
}

func openFollowStream(t *testing.T, h *streamTestHarness, instID, tok string) (context.CancelFunc, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8740/v1/instances/"+instID+"/logs?type=rpt&follow=1", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := h.hc.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	// Le a linha inicial para garantir que o handler ja adquiriu o slot e iniciou o stream.
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(line, "inicio-"+instID))
	return cancel, resp
}

func TestLogFollowLimitsPerPrincipalAndInstanceAndRelease(t *testing.T) {
	ignoreCurrent := goleak.IgnoreCurrent()
	t.Cleanup(func() {
		goleak.VerifyNone(t, ignoreCurrent,
			goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		)
	})

	h := newStreamTestHarness(t, 0, 0)
	tok1 := createTestUserWithRole(t, h.svc, "follow_u1", "", auth.RoleViewer)
	tok2 := createTestUserWithRole(t, h.svc, "follow_u2", "", auth.RoleViewer)
	tok3 := createTestUserWithRole(t, h.svc, "follow_u3", "", auth.RoleViewer)

	type activeStream struct {
		cancel context.CancelFunc
		resp   *http.Response
	}
	var u1Streams, u2Streams []activeStream
	closeStream := func(st activeStream) {
		st.cancel()
		_ = st.resp.Body.Close()
	}
	t.Cleanup(func() {
		for _, st := range u1Streams {
			closeStream(st)
		}
		for _, st := range u2Streams {
			closeStream(st)
		}
	})

	// 1. Abre 4 streams (teto por principal) para follow_u1.
	for range api.DefaultMaxLogFollowPerPrincipal {
		c, r := openFollowStream(t, h, "chernarus_1", tok1)
		u1Streams = append(u1Streams, activeStream{cancel: c, resp: r})
	}

	// 5o stream do mesmo principal deve retornar 429 Too Many Requests.
	req429, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt&follow=1", nil)
	require.NoError(t, err)
	req429.Header.Set("Authorization", "Bearer "+tok1)
	resp429, err := h.hc.Do(req429)
	require.NoError(t, err)
	_ = resp429.Body.Close()
	assert.Equal(t, http.StatusTooManyRequests, resp429.StatusCode, "5o follow=1 do mesmo principal deve receber 429")

	// Leitura pontual sem follow=1 continua funcionando normalmente (200 OK).
	reqSnap, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt", nil)
	require.NoError(t, err)
	reqSnap.Header.Set("Authorization", "Bearer "+tok1)
	respSnap, err := h.hc.Do(reqSnap)
	require.NoError(t, err)
	_ = respSnap.Body.Close()
	assert.Equal(t, http.StatusOK, respSnap.StatusCode, "GET /logs sem follow=1 nao entra no limite")

	// 2. Abre mais 4 streams em chernarus_1 para follow_u2, atingindo o teto por instancia (8).
	for range api.DefaultMaxLogFollowPerInstance - api.DefaultMaxLogFollowPerPrincipal {
		c, r := openFollowStream(t, h, "chernarus_1", tok2)
		u2Streams = append(u2Streams, activeStream{cancel: c, resp: r})
	}

	// 9o stream em chernarus_1 (mesmo de outro principal follow_u3) recebe 429 Too Many Requests.
	reqInst429, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt&follow=1", nil)
	require.NoError(t, err)
	reqInst429.Header.Set("Authorization", "Bearer "+tok3)
	respInst429, err := h.hc.Do(reqInst429)
	require.NoError(t, err)
	_ = respInst429.Body.Close()
	assert.Equal(t, http.StatusTooManyRequests, respInst429.StatusCode, "9o follow=1 na instancia deve receber 429")

	// Outra instancia (deerisle_1) continua aceitando follow=1 normalmente.
	cOther, rOther := openFollowStream(t, h, "deerisle_1", tok3)
	closeStream(activeStream{cancel: cOther, resp: rOther})

	// 3. Fecha 1 stream de follow_u1 -> defer libera slot -> follow_u1 consegue abrir outro stream.
	closeStream(u1Streams[0])
	u1Streams = u1Streams[1:]

	var reopened activeStream
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithCancel(context.Background())
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt&follow=1", nil)
		if rerr != nil {
			cancel()
			return false
		}
		req.Header.Set("Authorization", "Bearer "+tok1)
		resp, derr := h.hc.Do(req)
		if derr != nil {
			cancel()
			return false
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			cancel()
			return false
		}
		reopened = activeStream{cancel: cancel, resp: resp}
		return true
	}, 3*time.Second, 25*time.Millisecond, "encerrar stream deve liberar contador no defer")
	closeStream(reopened)

	for _, st := range u1Streams {
		closeStream(st)
	}
	u1Streams = nil
	for _, st := range u2Streams {
		closeStream(st)
	}
	u2Streams = nil

	// 4. Estresse concorrente sob -race: 12 goroutines de 3 usuarios competindo pelo teto de 8 da instancia.
	tokens := []string{tok1, tok2, tok3}
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		rejected  atomic.Int32
	)
	hold := make(chan struct{})
	ready := make(chan struct{}, 12)

	// Aguarda liberacao dos streams anteriores antes da bateria concorrente.
	require.Eventually(t, func() bool {
		c, r := openFollowStream(t, h, "chernarus_1", tok1)
		closeStream(activeStream{cancel: c, resp: r})
		return true
	}, 3*time.Second, 25*time.Millisecond)
	time.Sleep(50 * time.Millisecond)

	for i := range 12 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tok := tokens[idx%len(tokens)]
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:8740/v1/instances/chernarus_1/logs?type=rpt&follow=1&n=%d", idx), nil)
			if rerr != nil {
				ready <- struct{}{}
				return
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, derr := h.hc.Do(req)
			if derr != nil {
				ready <- struct{}{}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode == http.StatusTooManyRequests {
				rejected.Add(1)
				ready <- struct{}{}
				return
			}
			if resp.StatusCode == http.StatusOK {
				succeeded.Add(1)
				ready <- struct{}{}
				<-hold
				cancel()
				return
			}
			ready <- struct{}{}
		}(i)
	}
	for range 12 {
		<-ready
	}
	assert.Equal(t, api.DefaultMaxLogFollowPerInstance, int(succeeded.Load()), "todas as 8 vagas da instancia devem ser preenchidas")
	assert.Equal(t, 4, int(rejected.Load()), "os 4 streams excedentes devem receber 429")
	close(hold)
	wg.Wait()
}
