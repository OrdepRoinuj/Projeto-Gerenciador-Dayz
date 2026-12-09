package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
)

// go-winio mantem uma goroutine global de I/O completion pela vida do processo.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, goleak.IgnoreAnyFunction("github.com/Microsoft/go-winio.ioCompletionProcessor"))
}

type fakeSup struct {
	mu         sync.Mutex
	startErr   error
	stopErr    error
	lastStop   supervisor.StopOptions
	st         *store.Store
	blockStart chan struct{} // opcional: segura Start para testar 409 operation_in_progress (C2)
	startHit   chan struct{}
}

func (f *fakeSup) Start(ctx context.Context, id string) error {
	f.mu.Lock()
	blk := f.blockStart
	hit := f.startHit
	f.mu.Unlock()
	if hit != nil {
		select {
		case hit <- struct{}{}:
		default:
		}
	}
	if blk != nil {
		select {
		case <-blk:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	_, err := f.st.Write.ExecContext(ctx, "UPDATE instances SET status='running', desired_state='running' WHERE id=?", id)
	return err
}

func (f *fakeSup) Stop(_ context.Context, _ string, opt supervisor.StopOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastStop = opt
	return f.stopErr
}

func (f *fakeSup) Restart(context.Context, string, supervisor.RestartOptions) error { return nil }

func (f *fakeSup) RCon(_ context.Context, _, cmd string) (string, error) {
	if cmd == "players" {
		return "Players on server:\n0   192.168.1.10:2304  47   0123456789abcdef0123456789abcdef(OK) Fulano\n(1 players in total)", nil
	}
	return "eco: " + cmd, nil
}

func (f *fakeSup) Relink(context.Context, string) (depot.RelinkResult, error) {
	return depot.RelinkResult{
		Changes: []depot.Change{{Link: `C:\x\server\@1`, Action: "created", Target: `C:\depot\mods\1\10`}},
		Pending: []depot.PendingMod{{WorkshopID: "2", Reason: "not_downloaded"}},
		Summary: depot.RelinkSummary{Created: 1, Pending: 1},
	}, nil
}

func pipeName(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\ordd-test-%d`, time.Now().UnixNano())
	}
	return shortSock(t)
}

// shortSock cria o socket numa pasta temporaria curta: sun_path aceita no maximo 108 bytes, e o
// t.TempDir() inclui o nome do teste.
func shortSock(t *testing.T) string {
	dir, err := os.MkdirTemp("", "ord")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "ordd.sock")
}

func setup(t *testing.T) (*api.Client, *fakeSup, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus #1", RootPath: `C:\ToxicLoopZ\instances\chernarus_1`,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "SEGREDO_CIFRADO",
		CpuCount: 4, LimitFps: 200, CreatedAt: 1, UpdatedAt: 1,
	}))
	pw := "SENHA_CIFRADA"
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "chernarus_1", Hostname: "DIE Chernarus", PasswordEnc: &pw, AdminPasswordEnc: "ADMIN_CIFRADA", MaxPlayers: 60,
	}))

	sup := &fakeSup{st: st}
	name := pipeName(t)
	ln, err := api.Listen(name)
	require.NoError(t, err)
	srvCtx, cancel := context.WithCancel(ctx)
	srv := &api.Server{Store: st, Sup: sup, Audit: audit.New(st), Version: "teste"}
	done := make(chan struct{})
	go func() { _ = srv.Serve(srvCtx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	c, err := api.NewClient("pipe:" + name)
	require.NoError(t, err)
	return c, sup, st
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestHealthListAndInspectWithoutSecrets(t *testing.T) {
	c, _, _ := setup(t)
	h, err := c.Health(ctxT(t))
	require.NoError(t, err)
	assert.Equal(t, "teste", h.Version)

	list, err := c.ListInstances(ctxT(t))
	require.NoError(t, err)
	require.Len(t, list, 1)

	i, err := c.GetInstance(ctxT(t), "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "stopped", i.Runtime.Status)
	assert.Equal(t, "stable", i.Runtime.ServerBranch)
	assert.Equal(t, int64(2310), i.Network.RConPort)
	assert.Equal(t, "127.0.0.1", i.Network.RConBindIP)
	assert.True(t, i.ServerCfg.HasPassword)
	assert.Equal(t, filepath.Join("server", "mpmissions", "ord.chernarusplus", "storage_1"), i.Paths.Storage)
	assert.Equal(t, []string{"-doLogs", "-adminLog", "-netLog", "-freezeCheck"}, i.Resources.ExtraFlags)

	raw, _ := json.Marshal(list)
	for _, secret := range []string{"CIFRAD", "SEGREDO", "_enc"} {
		assert.NotContains(t, string(raw), secret, "a API nunca expoe segredos (spec §8.2)")
	}
}

func TestStartStopAndAudit(t *testing.T) {
	c, sup, st := setup(t)
	i, err := c.Start(ctxT(t), "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "running", i.Runtime.Status)

	_, err = c.Stop(ctxT(t), "chernarus_1", true)
	require.NoError(t, err)
	assert.True(t, sup.lastStop.Force)

	relinkRes, err := c.Relink(ctxT(t), "chernarus_1")
	require.NoError(t, err)
	require.Len(t, relinkRes.Changes, 1)
	require.Len(t, relinkRes.Pending, 1)
	assert.Equal(t, 1, relinkRes.Summary.Created)
	assert.Equal(t, 1, relinkRes.Summary.Pending)

	rows, err := st.R.ListAuditChain(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, "instance.start", rows[0].Action)
	assert.Equal(t, "instance.force_kill", rows[1].Action)
	assert.Equal(t, "instance.relink", rows[2].Action)
	assert.Equal(t, audit.ActorLocalCLI, rows[0].ActorType)
	assert.NotEqual(t, "desconhecido", rows[0].ActorID, "registra o usuario do SO")

	v, err := c.VerifyAudit(ctxT(t))
	require.NoError(t, err)
	assert.True(t, v.OK)
	assert.Equal(t, 3, v.Rows)
}

func TestErrorsKeepExitCodes(t *testing.T) {
	c, sup, st := setup(t)

	sup.startErr = cli.Codef(cli.ExitConflict, "instancia chernarus_1 ja esta em execucao")
	_, err := c.Start(ctxT(t), "chernarus_1")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.Contains(t, err.Error(), "ja esta em execucao")

	sup.stopErr = cli.Codef(cli.ExitPrecondition, "RCon indisponivel")
	_, err = c.Stop(ctxT(t), "chernarus_1", false)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))

	_, err = c.GetInstance(ctxT(t), "nao_existe")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	rows, _ := st.R.ListAuditChain(context.Background())
	require.Len(t, rows, 2, "falhas tambem sao auditadas")
	assert.Equal(t, audit.ResultFailure, rows[0].Result)
	assert.True(t, strings.Contains(rows[0].MetadataJson, "ja esta em execucao"))
}

func TestDaemonUnreachableAndRemoteURL(t *testing.T) {
	c, err := api.NewClient("pipe:" + pipeName(t))
	require.NoError(t, err)
	_, err = c.Health(ctxT(t))
	assert.Equal(t, cli.ExitDaemonUnreachable, cli.Code(err))

	t.Setenv(api.CLIKeyEnv, "")
	_, err = api.NewClient("https://ord.exemplo.com")
	assert.Equal(t, cli.ExitAuth, cli.Code(err), "remoto sem API key")
	t.Setenv(api.CLIKeyEnv, "ord_sk_x_y")
	_, err = api.NewClient("http://ord.exemplo.com")
	assert.Equal(t, cli.ExitUsage, cli.Code(err), "http fora do loopback mandaria a key em texto puro")
	_, err = api.NewClient("https://ord.exemplo.com/caminho")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	_, err = api.NewClient("https://ord.exemplo.com")
	require.NoError(t, err)
}

func TestHealthVersionAndNoSecrets(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
	}{
		{name: "vazio_usa_fallback", version: "", want: api.DefaultVersion},
		{name: "dev_minusculo_usa_fallback", version: "dev", want: api.DefaultVersion},
		{name: "dev_capitalizado_usa_fallback", version: "Dev", want: api.DefaultVersion},
		{name: "versao_injetada_preservada", version: "v1.0.0-alpha", want: "v1.0.0-alpha"},
		{name: "semver_custom_preservado", version: "v2.3.4", want: "v2.3.4"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := &api.Server{Version: tc.version}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
			srv.Handler().ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)

			var payload map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			assert.Equal(t, map[string]any{"version": tc.want}, payload, "GET /v1/health deve expor apenas version (ADR-05)")

			raw := rec.Body.String()
			for _, forbidden := range []string{"password", "secret", "token", "dpapi", "C:\\", "ord.db"} {
				assert.NotContains(t, strings.ToLower(raw), strings.ToLower(forbidden))
			}
		})
	}
}

// C2: validacao na borda (400), 409 Conflict (operation_in_progress) com TryLock e 202 Accepted + job_id na fila 'instance'.
func TestC2ValidationTryLockConflictAndAsync202(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus #1", RootPath: `C:\ToxicLoopZ\instances\chernarus_1`,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "SEGREDO_CIFRADO",
		CpuCount: 4, LimitFps: 200, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "chernarus_1", Hostname: "DIE Chernarus", AdminPasswordEnc: "ADMIN_CIFRADA", MaxPlayers: 60,
	}))

	sup := &fakeSup{st: st}
	srv := &api.Server{Store: st, Sup: sup, Audit: audit.New(st), Version: "teste"}
	t.Cleanup(srv.WaitAsyncOps)
	h := srv.Handler()

	post := func(path string, body any) *httptest.ResponseRecorder {
		var raw string
		if body != nil {
			b, _ := json.Marshal(body)
			raw = string(b)
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Validacao de borda (400 Bad Request) em StopRequest e RestartRequest.
	longReason := strings.Repeat("a", 121)
	badStops := []api.StopRequest{
		{WarnMins: []int{10, 5, 3, 2, 1, 0}}, // > 5 itens
		{WarnMins: []int{-1}},
		{WarnMins: []int{121}},
		{ForceAfterSec: -1},
		{ForceAfterSec: 601},
		{Reason: longReason},
		{Reason: "manutencao\n#shutdown"},
		{Reason: "manutencao\r#lock"},
		{Reason: "bad\x7fchar"},
	}
	for _, bs := range badStops {
		rec := post("/v1/instances/chernarus_1/stop", bs)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "StopRequest invalido deve retornar 400: %+v", bs)
	}

	six := []int{10, 5, 3, 2, 1, 0}
	tooBig := []int{121}
	badRestarts := []api.RestartRequest{
		{WarnMins: &six},
		{WarnMins: &tooBig},
		{Reason: longReason},
		{Reason: "oi\n#kick 0"},
	}
	for _, br := range badRestarts {
		rec := post("/v1/instances/chernarus_1/restart", br)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "RestartRequest invalido deve retornar 400: %+v", br)
	}

	// 2. Operacao assincrona 202 Accepted + job_id e bloqueio 409 Conflict (operation_in_progress) para concorrentes.
	sup.blockStart = make(chan struct{})
	sup.startHit = make(chan struct{}, 1)

	rec1 := post("/v1/instances/chernarus_1/start", nil)
	require.Equal(t, http.StatusAccepted, rec1.Code, rec1.Body.String())
	var ref api.JobRef
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &ref))
	assert.Equal(t, "chernarus_1", ref.InstanceID)
	assert.NotEmpty(t, ref.JobID)

	<-sup.startHit

	// Enquanto start esta em andamento, novo start/stop/restart na mesma instancia recebe 409 operation_in_progress.
	for _, p := range []string{"/v1/instances/chernarus_1/start", "/v1/instances/chernarus_1/stop", "/v1/instances/chernarus_1/restart"} {
		recBusy := post(p, nil)
		assert.Equal(t, http.StatusConflict, recBusy.Code, "concorrente em %s deve retornar 409", p)
		assert.Contains(t, recBusy.Body.String(), "operation_in_progress")
	}

	close(sup.blockStart)
	srv.WaitAsyncOps()

	// Verifica que o job foi gravado na fila 'instance' e concluido.
	j, err := st.R.GetJob(ctx, ref.JobID)
	require.NoError(t, err)
	assert.Equal(t, "instance", j.Queue)
	assert.Equal(t, "start", j.JobType)
	assert.Equal(t, "completed", j.Status)

	// Stop e Restart tambem respondem 202 + job_id na fila 'instance'.
	recStop := post("/v1/instances/chernarus_1/stop", api.StopRequest{WarnMins: []int{5, 1}, Reason: "atualizacao", ForceAfterSec: 120})
	require.Equal(t, http.StatusAccepted, recStop.Code, recStop.Body.String())
	var stopRef api.JobRef
	require.NoError(t, json.Unmarshal(recStop.Body.Bytes(), &stopRef))
	srv.WaitAsyncOps()
	js, err := st.R.GetJob(ctx, stopRef.JobID)
	require.NoError(t, err)
	assert.Equal(t, "instance", js.Queue)
	assert.Equal(t, "stop", js.JobType)
	assert.Equal(t, "completed", js.Status)

	recRestart := post("/v1/instances/chernarus_1/restart", api.RestartRequest{Reason: "manutencao"})
	require.Equal(t, http.StatusAccepted, recRestart.Code, recRestart.Body.String())
	var restartRef api.JobRef
	require.NoError(t, json.Unmarshal(recRestart.Body.Bytes(), &restartRef))
	srv.WaitAsyncOps()
	jr, err := st.R.GetJob(ctx, restartRef.JobID)
	require.NoError(t, err)
	assert.Equal(t, "instance", jr.Queue)
	assert.Equal(t, "restart", jr.JobType)
	assert.Equal(t, "completed", jr.Status)
}
