package api_test

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestEventsWebSocket(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	for i, id := range []string{"chernarus_1", "deerisle_1"} {
		slot := int64(i)
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: id, Name: id, RootPath: `C:\x\` + id, MissionTemplate: "t",
			MissionFolder: "f", PortSlot: slot, GamePort: 2302 + 100*slot, QueryPort: 27016 + 10*slot, RconPort: 2310 + 100*slot,
			RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	}
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	svc := &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour}
	_, _, err = svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)
	mod, _, err := svc.CreateUser(ctx, "mod", ownerPW, false)
	require.NoError(t, err)
	require.NoError(t, svc.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleModerator))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srvCtx, cancel := context.WithCancel(ctx)
	srv := &api.Server{Store: st, Sup: &fakeSup{st: st}, Audit: audit.New(st), Auth: svc, Version: "teste"}
	done := make(chan struct{})
	go func() { _ = srv.ServeRemote(srvCtx, ln, "", ""); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	wsURL := "ws://" + ln.Addr().String() + "/api/events"

	dial := func(user string) *websocket.Conn {
		sess, err := svc.Login(ctx, user, ownerPW, "")
		require.NoError(t, err)
		c, _, err := websocket.Dial(ctx, wsURL, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.CloseNow() })
		require.NoError(t, wsjson.Write(ctx, c, map[string]string{"type": "auth", "token": sess.AccessToken}))
		var hello api.Event
		require.NoError(t, wsjson.Read(ctx, c, &hello))
		require.Equal(t, "hello", hello.Type)
		return c
	}
	owner := dial("dono")
	moderator := dial("mod")

	// token invalido: o servidor fecha
	bad, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	require.NoError(t, wsjson.Write(ctx, bad, map[string]string{"type": "auth", "token": "lixo"}))
	var ev api.Event
	err = wsjson.Read(ctx, bad, &ev)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))

	// origem de outro site e recusada no handshake
	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://malicioso.example"}}})
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}

	time.Sleep(1500 * time.Millisecond) // primeira leitura do hub so monta o estado
	_, err = st.Write.Exec(`UPDATE instances SET status='starting' WHERE id='deerisle_1'`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO jobs (id, queue, instance_id, job_type, status, progress_pct, requested_by, created_at)
		VALUES ('J1','steamcmd','chernarus_1','update_server','running',40,'dono',1)`)
	require.NoError(t, err)

	read := func(c *websocket.Conn) []api.Event {
		var got []api.Event
		rctx, rc := context.WithTimeout(ctx, 3*time.Second)
		defer rc()
		for len(got) < 2 {
			var e api.Event
			if err := wsjson.Read(rctx, c, &e); err != nil {
				break
			}
			got = append(got, e)
		}
		return got
	}
	got := read(owner)
	require.Len(t, got, 2, "owner ve o job e a mudanca de status")
	types := map[string]bool{}
	for _, e := range got {
		types[e.Type] = true
		if e.Type == "job" {
			assert.Equal(t, int64(40), *e.Job.ProgressPct)
		}
		if e.Type == "instance" {
			assert.Equal(t, "deerisle_1", e.Instance)
			assert.Equal(t, "starting", e.Status)
		}
	}
	assert.True(t, types["job"] && types["instance"])

	mgot := read(moderator)
	require.Len(t, mgot, 1, "moderador da chernarus_1 nao ve a deerisle_1")
	assert.Equal(t, "job", mgot[0].Type)

	// job terminou: chega o estado final
	_, err = st.Write.Exec(`UPDATE jobs SET status='completed', progress_pct=100, finished_at=2 WHERE id='J1'`)
	require.NoError(t, err)
	var fin api.Event
	rctx, rc := context.WithTimeout(ctx, 3*time.Second)
	defer rc()
	require.NoError(t, wsjson.Read(rctx, owner, &fin))
	assert.Equal(t, "completed", fin.Job.Status)
}
