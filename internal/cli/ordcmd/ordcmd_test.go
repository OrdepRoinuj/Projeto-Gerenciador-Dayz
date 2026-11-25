package ordcmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli/ordcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

type harness struct {
	pipe string
	st   *store.Store
	box  *secrets.Box
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	exe, _ := os.Executable()
	t.Setenv("ORD_FAKE_STEAMCMD", "1")
	t.Setenv("ORD_FAKE_STEAM_MODE", "ok")
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	cfg := &config.Config{InstancesDir: filepath.Join(dir, "instances"), ShutdownTimeout: 10 * time.Second, ReadyTimeout: time.Minute,
		LivenessInterval: time.Hour, LivenessFailures: 2, CrashLoopMax: 3,
		Ports: config.Ports{BaseGame: 2302, StrideGame: 100, BaseQuery: 27016, StrideQuery: 10, RConOffset: 8, MaxSlots: 5}}
	q := jobs.New(st, nil)
	prov := &provision.Provisioner{Cfg: cfg, Store: st, Box: box, Queue: q, Runner: &steamcmd.Runner{Path: exe, Retries: 0}}
	q.Register("deploy", prov.Deploy)
	sup := supervisor.New(supervisor.Options{Config: cfg, Store: st, Box: box})

	pipe := fmt.Sprintf(`\\.\pipe\ordcmd-test-%d`, time.Now().UnixNano())
	ln, err := api.Listen(pipe)
	require.NoError(t, err)
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	go func() { q.Run(sctx); done <- struct{}{} }()
	srv := &api.Server{Store: st, Sup: sup, Prov: prov, Jobs: q, Audit: audit.New(st), Version: "teste"}
	go func() { _ = srv.Serve(sctx, ln); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done; sup.Close() })
	return &harness{pipe: pipe, st: st, box: box}
}

// ord roda o comando com saida redirecionada (JSON, como num script).
func (h *harness) ord(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	io := ordcmd.IO{In: strings.NewReader(stdin), Out: &out, Err: &errb}
	cmd := ordcmd.New("teste", io)
	cmd.SetArgs(append([]string{"--api-url", "pipe:" + h.pipe}, args...))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := cmd.ExecuteContext(ctx)
	if err != nil {
		errb.WriteString(err.Error())
	}
	return out.String(), errb.String(), cli.Code(err)
}

func TestCreateWaitInspectAndQueue(t *testing.T) {
	h := newHarness(t)
	out, errOut, code := h.ord(t, "Senha#Admin\n", "instance", "create", "chernarus_1", "--name", "DIE Chernarus",
		"--map", "chernarusplus", "--admin-password-stdin", "--wait")
	require.Zero(t, code, errOut)
	assert.Contains(t, errOut, "deploy na fila")
	assert.Contains(t, errOut, "completed")
	var j api.Job
	require.NoError(t, json.Unmarshal([]byte(out), &j))
	assert.Equal(t, "deploy", j.Type)
	assert.Equal(t, "completed", j.Status)

	out, _, code = h.ord(t, "", "instance", "inspect", "chernarus_1")
	require.Zero(t, code)
	var inst api.Instance
	require.NoError(t, json.Unmarshal([]byte(out), &inst))
	assert.Equal(t, "stopped", inst.Runtime.Status)
	assert.Equal(t, fakesteamcmd.BuildID, *inst.Runtime.ServerBuildID)
	assert.NotContains(t, out, "Senha#Admin", "a senha de admin nunca volta pela API")

	cfg, _ := h.st.R.GetServerCfg(context.Background(), "chernarus_1")
	adm, _ := h.box.Decrypt(cfg.AdminPasswordEnc)
	assert.Equal(t, "Senha#Admin", adm, "senha lida do stdin")

	out, _, code = h.ord(t, "", "steam", "queue", "list")
	require.Zero(t, code)
	var list []api.Job
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list, 1)

	_, errOut, code = h.ord(t, "", "instance", "create", "chernarus_1", "--name", "x", "--map", "chernarusplus")
	assert.Equal(t, cli.ExitConflict, code, errOut)
	_, _, code = h.ord(t, "", "instance", "create", "x", "--map", "chernarusplus")
	assert.Equal(t, cli.ExitUsage, code, "--name obrigatorio")

	out, errOut, code = h.ord(t, "", "instance", "deploy", "chernarus_1", "--wait")
	require.Zero(t, code, errOut)
	require.NoError(t, json.Unmarshal([]byte(out), &j))
	assert.EqualValues(t, 1, j.Priority)

	rows, _ := h.st.R.ListAuditChain(context.Background())
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action+":"+r.Result)
		assert.NotContains(t, r.MetadataJson, "Senha#Admin")
	}
	assert.Equal(t, []string{"instance.create:success", "instance.create:failure", "instance.deploy:success"}, actions)
}

func TestFailedDeployExitsSeven(t *testing.T) {
	h := newHarness(t)
	t.Setenv("ORD_FAKE_STEAM_MODE", "guard")
	_, errOut, code := h.ord(t, "", "instance", "create", "guard_1", "--name", "G", "--map", "chernarusplus", "--wait")
	assert.Equal(t, cli.ExitSteamCMD, code, errOut)
	assert.Contains(t, errOut, "ord steam auth", "orienta o operador quando o Steam Guard e exigido")
}

func TestCancelQueuedJob(t *testing.T) {
	h := newHarness(t)
	_, _, code := h.ord(t, "", "steam", "queue", "cancel", "NAOEXISTE")
	assert.Equal(t, cli.ExitUsage, code)
}
