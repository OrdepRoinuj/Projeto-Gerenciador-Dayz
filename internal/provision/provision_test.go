package provision_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type env struct {
	st   *store.Store
	box  *secrets.Box
	prov *provision.Provisioner
	logs *syncBuf
	dir  string
}

func setup(t *testing.T, mode string) *env {
	t.Helper()
	exe, _ := os.Executable()
	t.Setenv("ORD_FAKE_STEAMCMD", "1")
	t.Setenv("ORD_FAKE_STEAM_MODE", mode)
	t.Setenv("ORD_FAKE_STEAM_TEMPLATE_VER", "v1")

	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	logs := &syncBuf{}
	log := slog.New(slog.NewTextHandler(logs, nil))

	cfg := &config.Config{InstancesDir: filepath.Join(dir, "instances"), SteamUser: "dono_dayz",
		Ports: config.Ports{BaseGame: 2302, StrideGame: 100, BaseQuery: 27016, StrideQuery: 10, RConOffset: 8, MaxSlots: 2}}
	q := jobs.New(st, log)
	p := &provision.Provisioner{Cfg: cfg, Store: st, Box: box, Queue: q, Log: log,
		Runner: &steamcmd.Runner{Path: exe, Retries: 1, Backoff: 20 * time.Millisecond}}
	q.Register("deploy", p.Deploy)
	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { q.Run(qctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{st: st, box: box, prov: p, logs: logs, dir: dir}
}

func (e *env) waitJob(t *testing.T, id string) dbq.Job {
	t.Helper()
	var j dbq.Job
	require.Eventually(t, func() bool {
		j, _ = e.st.R.GetJob(context.Background(), id)
		return jobs.Terminal(j.Status)
	}, 20*time.Second, 20*time.Millisecond)
	return j
}

func TestCreateAndDeploy(t *testing.T) {
	e := setup(t, "ok")
	ctx := context.Background()
	c, err := e.prov.Create(ctx, provision.CreateRequest{ID: "chernarus_1", Name: "DIE Chernarus", Map: "chernarusplus", AdminPassword: "Adm!n", RequestedBy: "teste"})
	require.NoError(t, err)

	i, err := e.st.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "updating", i.Status, "deploy em andamento")
	assert.Equal(t, "dayzOffline.chernarusplus", i.MissionTemplate)
	assert.Equal(t, "ord.chernarusplus", i.MissionFolder)
	assert.EqualValues(t, 0, i.PortSlot)
	assert.EqualValues(t, 2302, i.GamePort)
	assert.EqualValues(t, 27016, i.QueryPort)
	assert.EqualValues(t, 2310, i.RconPort)
	assert.EqualValues(t, provision.AppStable, i.ServerAppID)
	rcon, err := e.box.Decrypt(i.RconPasswordEnc)
	require.NoError(t, err)
	assert.Len(t, rcon, 24)
	cfg, _ := e.st.R.GetServerCfg(ctx, "chernarus_1")
	adm, _ := e.box.Decrypt(cfg.AdminPasswordEnc)
	assert.Equal(t, "Adm!n", adm)
	for _, d := range []string{"server", "profiles", "battleye", "configs", "keys_extra", "backups", "wipes"} {
		assert.DirExists(t, filepath.Join(i.RootPath, d))
	}

	j := e.waitJob(t, c.JobID)
	require.Equal(t, jobs.StatusCompleted, j.Status, "%v", j.ErrorMessage)
	i, _ = e.st.R.GetInstance(ctx, "chernarus_1")
	assert.Equal(t, "stopped", i.Status)
	assert.Equal(t, fakesteamcmd.BuildID, *i.ServerBuildID)
	require.NotNil(t, i.MissionTemplateHash)
	assert.FileExists(t, filepath.Join(i.RootPath, "server", "mpmissions", "ord.chernarusplus", "db", "types.xml"))
	require.NotNil(t, j.ProgressPct)
	assert.EqualValues(t, 100, *j.ProgressPct)
}

func TestSlotsDuplicatesAndValidation(t *testing.T) {
	e := setup(t, "ok")
	ctx := context.Background()
	_, err := e.prov.Create(ctx, provision.CreateRequest{ID: "a_1", Name: "A", Map: "chernarusplus"})
	require.NoError(t, err)
	_, err = e.prov.Create(ctx, provision.CreateRequest{ID: "b_1", Name: "B", Template: "dayzOffline.enoch", Branch: "experimental"})
	require.NoError(t, err)
	b, _ := e.st.R.GetInstance(ctx, "b_1")
	assert.EqualValues(t, 1, b.PortSlot)
	assert.EqualValues(t, 2402, b.GamePort)
	assert.Equal(t, "ord.enoch", b.MissionFolder, "mapa deduzido do template")
	assert.EqualValues(t, provision.AppExperimental, b.ServerAppID)

	_, err = e.prov.Create(ctx, provision.CreateRequest{ID: "c_1", Name: "C", Map: "chernarusplus"})
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "MaxSlots=2 esgotado")
	_, err = e.prov.Create(ctx, provision.CreateRequest{ID: "a_1", Name: "A", Map: "chernarusplus"})
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "slug duplicado")

	for _, bad := range []provision.CreateRequest{
		{ID: "Maiuscula", Name: "x", Map: "chernarusplus"},
		{ID: "ok_slug", Name: "", Map: "chernarusplus"},
		{ID: "ok_slug", Name: "x"},
		{ID: "ok_slug", Name: "x", Map: "chernarusplus", Branch: "beta"},
		{ID: "ok_slug", Name: "x", Map: "chernarusplus", MaxPlayers: 500},
		{ID: "ok_slug", Name: "x", Template: `..\..\x`},
	} {
		_, err := e.prov.Create(ctx, bad)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "%+v", bad)
	}
}

func TestRedeployKeepsCustomMissionAndAlertsTemplateChange(t *testing.T) {
	e := setup(t, "ok")
	ctx := context.Background()
	c, err := e.prov.Create(ctx, provision.CreateRequest{ID: "cust_1", Name: "C", Map: "chernarusplus"})
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, c.JobID).Status)
	i, _ := e.st.R.GetInstance(ctx, "cust_1")
	custom := filepath.Join(i.RootPath, "server", "mpmissions", "ord.chernarusplus", "db", "types.xml")
	require.NoError(t, os.WriteFile(custom, []byte("<types><!-- customizado pelo admin --></types>"), 0o640))

	t.Setenv("ORD_FAKE_STEAM_TEMPLATE_VER", "v2") // update do vanilla
	jid, err := e.prov.Redeploy(ctx, "cust_1", "teste")
	require.NoError(t, err)
	j := e.waitJob(t, jid)
	require.Equal(t, jobs.StatusCompleted, j.Status)
	assert.EqualValues(t, 1, j.Priority, "redeploy de instancia parada e urgente")

	b, _ := os.ReadFile(custom)
	assert.Contains(t, string(b), "customizado", "app_update validate nunca sobrescreve a missao da instancia (T-4)")
	assert.Contains(t, e.logs.String(), "mission_template_changed")

	// Redeploy com a instancia rodando e recusado.
	_, _ = e.st.Write.Exec("UPDATE instances SET status='running' WHERE id='cust_1'")
	_, err = e.prov.Redeploy(ctx, "cust_1", "teste")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
}

func TestDeployFailureLeavesInstanceStopped(t *testing.T) {
	e := setup(t, "nosub")
	ctx := context.Background()
	c, err := e.prov.Create(ctx, provision.CreateRequest{ID: "fail_1", Name: "F", Map: "chernarusplus"})
	require.NoError(t, err)
	j := e.waitJob(t, c.JobID)
	assert.Equal(t, jobs.StatusFailed, j.Status)
	assert.Contains(t, *j.ErrorMessage, "no_subscription")
	i, _ := e.st.R.GetInstance(ctx, "fail_1")
	assert.Equal(t, "stopped", i.Status)
	assert.Nil(t, i.ServerBuildID)
}

func TestTreeHash(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "db", "types.xml"), []byte("a"), 0o640))
	h1, err := provision.TreeHash(dir)
	require.NoError(t, err)
	h2, _ := provision.TreeHash(dir)
	assert.Equal(t, h1, h2)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "db", "types.xml"), []byte("b"), 0o640))
	h3, _ := provision.TreeHash(dir)
	assert.NotEqual(t, h1, h3)
}

type locker struct{ st *store.Store }

func (l locker) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	inst, err := l.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	if inst.Status != "stopped" {
		return cli.Codef(cli.ExitPrecondition, "precisa estar parada")
	}
	return fn(inst)
}

func TestDeleteWithSafePurge(t *testing.T) {
	e := setup(t, "ok")
	e.prov.Lock = locker{e.st}
	ctx := context.Background()
	c, err := e.prov.Create(ctx, provision.CreateRequest{ID: "del_1", Name: "D", Map: "chernarusplus"})
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, c.JobID).Status)
	i, _ := e.st.R.GetInstance(ctx, "del_1")

	// mod no deposito ligado por junction: o purge nao pode apagar o conteudo do deposito
	modDir := filepath.Join(e.dir, "depot", "mods", "111", "1")
	require.NoError(t, os.MkdirAll(modDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "x.pbo"), []byte("pbo"), 0o640))
	require.NoError(t, depot.CreateJunction(filepath.Join(i.RootPath, "server", "@111"), modDir))

	_, _ = e.st.Write.Exec("UPDATE instances SET status='running' WHERE id='del_1'")
	_, err = e.prov.Delete(ctx, "del_1", true)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "instancia rodando")
	_, _ = e.st.Write.Exec("UPDATE instances SET status='stopped' WHERE id='del_1'")

	d, err := e.prov.Delete(ctx, "del_1", true)
	require.NoError(t, err)
	assert.True(t, d.Purged)
	assert.NoDirExists(t, i.RootPath)
	assert.FileExists(t, filepath.Join(modDir, "x.pbo"), "o deposito continua intacto")
	_, err = e.st.R.GetInstance(ctx, "del_1")
	require.Error(t, err)
	hist, _ := e.st.R.ListRevisions(ctx, "del_1")
	assert.Empty(t, hist, "cascata no historico")

	// o slot foi liberado
	c2, err := e.prov.Create(ctx, provision.CreateRequest{ID: "del_2", Name: "D2", Map: "chernarusplus"})
	require.NoError(t, err)
	e.waitJob(t, c2.JobID)
	i2, _ := e.st.R.GetInstance(ctx, "del_2")
	assert.EqualValues(t, 0, i2.PortSlot)

	// sem purge, os arquivos ficam
	d, err = e.prov.Delete(ctx, "del_2", false)
	require.NoError(t, err)
	assert.DirExists(t, d.Root)
}

// Validacao real (spec 15.6): sem conta Steam o deploy so ouviria "No subscription" da Steam.
func TestCreateNeedsSteamUser(t *testing.T) {
	e := setup(t, "ok")
	ctx := context.Background()
	e.prov.Cfg.SteamUser = ""
	_, err := e.prov.Create(ctx, provision.CreateRequest{ID: "chernarus_1", Name: "DIE", Map: "chernarusplus", RequestedBy: "teste"})
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Contains(t, err.Error(), "steam_user")
	_, err = e.st.R.GetInstance(ctx, "chernarus_1")
	require.Error(t, err, "nada foi criado")
	_, err = e.prov.Redeploy(ctx, "chernarus_1", "teste")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
}
