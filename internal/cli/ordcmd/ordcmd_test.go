package ordcmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli/ordcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

type harness struct {
	pipe    string
	dataDir string
	st      *store.Store
	box     *secrets.Box
	cs      *content.Service
}

// testLife adapta o supervisor real a content.Lifecycle (o daemon usa contentLife).
type testLife struct{ sup *supervisor.Supervisor }

func (l testLife) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	return l.sup.WithStopped(ctx, id, fn)
}

func (l testLife) RestartBefore(ctx context.Context, id, reason string, before func(context.Context) error) error {
	return l.sup.Restart(ctx, id, supervisor.RestartOptions{Reason: reason, BeforeStart: before})
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	exe, _ := os.Executable()
	t.Setenv("FAKE_STEAMCMD", "1")
	t.Setenv("FAKE_STEAM_MODE", "ok")
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	cfg := &config.Config{DataDir: dir, ContentMaxFileMB: 5, ContentHistoryMax: 50, InstancesDir: filepath.Join(dir, "instances"), DepotDir: filepath.Join(dir, "depot"), SteamUser: "dono_dayz", ShutdownTimeout: 10 * time.Second, ReadyTimeout: time.Minute,
		LivenessInterval: time.Hour, LivenessFailures: 2, CrashLoopMax: 3,
		Ports: config.Ports{BaseGame: 2302, StrideGame: 100, BaseQuery: 27016, StrideQuery: 10, RConOffset: 8, MaxSlots: 5}}
	q := jobs.New(st, nil)
	prov := &provision.Provisioner{Cfg: cfg, Store: st, Box: box, Queue: q, Runner: &steamcmd.Runner{Path: exe, Retries: 0}}
	q.Register("deploy", prov.Deploy)
	wsAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		id := r.PostForm.Get("publishedfileids[0]")
		if strings.Contains(r.URL.Path, "GetCollectionDetails") {
			if id == "777" {
				_, _ = fmt.Fprint(w, `{"response":{"collectiondetails":[{"result":1,"children":[{"publishedfileid":"71","sortorder":1,"filetype":0},{"publishedfileid":"72","sortorder":2,"filetype":0}]}]}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"response":{"collectiondetails":[{"result":9}]}}`)
			return
		}
		var items []string
		for i := 0; ; i++ {
			v := r.PostForm.Get(fmt.Sprintf("publishedfileids[%d]", i))
			if v == "" {
				break
			}
			items = append(items, fmt.Sprintf(`{"publishedfileid":"%s","result":1,"title":"Mod %s","time_updated":1731004800,"consumer_app_id":221100}`, v, v))
		}
		_, _ = fmt.Fprintf(w, `{"response":{"result":1,"publishedfiledetails":[%s]}}`, strings.Join(items, ","))
	}))
	t.Cleanup(wsAPI.Close)
	mm := &mods.Manager{Cfg: cfg, Store: st, Queue: q, Runner: prov.Runner, Workshop: &workshop.Client{HTTP: wsAPI.Client(), BaseURL: wsAPI.URL}}
	q.Register("download_mod", mm.Download)
	bk := &backup.Service{Cfg: cfg, Store: st}
	sup := supervisor.New(supervisor.Options{Config: cfg, Store: st, Box: box, AfterBoot: bk.CountBoot})
	bk.Lock = sup
	prov.Lock = sup

	pipe := fmt.Sprintf(`\\.\pipe\ordcmd-test-%d`, time.Now().UnixNano())
	if runtime.GOOS != "windows" {
		dir, err := os.MkdirTemp("", "ord") // sun_path: no maximo 108 bytes
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		pipe = filepath.Join(dir, "ordd.sock")
	}
	ln, err := api.Listen(pipe)
	require.NoError(t, err)
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	go func() { q.Run(sctx); done <- struct{}{} }()
	cs := &content.Service{Cfg: cfg, Store: st, Life: testLife{sup: sup}}
	srv := &api.Server{Store: st, Sup: sup, Prov: prov, Jobs: q, Mods: mm, Backups: bk, Settings: &settings.Service{Cfg: cfg, Store: st, Box: box, Mods: mm}, Audit: audit.New(st),
		Content: cs, ContentMaxMB: 5, Version: "teste"}
	go func() { _ = srv.Serve(sctx, ln); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done; sup.Close() })
	return &harness{pipe: pipe, dataDir: dir, st: st, box: box, cs: cs}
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
	t.Setenv("FAKE_STEAM_MODE", "guard")
	_, errOut, code := h.ord(t, "", "instance", "create", "guard_1", "--name", "G", "--map", "chernarusplus", "--wait")
	assert.Equal(t, cli.ExitSteamCMD, code, errOut)
	assert.Contains(t, errOut, "ord steam auth", "orienta o operador quando o Steam Guard e exigido")
}

func TestCancelQueuedJob(t *testing.T) {
	h := newHarness(t)
	_, _, code := h.ord(t, "", "steam", "queue", "cancel", "NAOEXISTE")
	assert.Equal(t, cli.ExitUsage, code)
}

func TestModCommands(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.ord(t, "", "instance", "create", "mods_1", "--name", "M", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)

	out, errOut, code := h.ord(t, "", "mod", "add", "mods_1", "1559212036", "--type", "mod")
	require.Zero(t, code, errOut)
	var added api.AddedMod
	require.NoError(t, json.Unmarshal([]byte(out), &added))
	require.NotEmpty(t, added.JobID)
	_, errOut, code = h.ord(t, "", "steam", "queue", "watch", added.JobID)
	require.Zero(t, code, errOut)
	_, _, code = h.ord(t, "", "mod", "add", "mods_1", "1564026768", "--type", "mod", "--no-keys")
	require.Zero(t, code)
	_, _, code = h.ord(t, "", "mod", "add", "mods_1", "1", "--type", "x")
	assert.Equal(t, cli.ExitUsage, code)

	out, _, code = h.ord(t, "", "mod", "list", "mods_1")
	require.Zero(t, code)
	var list []api.Mod
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list, 2)
	assert.Equal(t, "Mod 1559212036", list[0].Name)
	assert.Equal(t, "up_to_date", list[0].SyncStatus)
	assert.False(t, list[1].CopyKeys)

	out, _, code = h.ord(t, "", "mod", "reorder", "mods_1", "--type", "mod", "--ids", "1564026768,1559212036")
	require.Zero(t, code)
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	assert.Equal(t, "1564026768", list[0].WorkshopID)

	out, _, code = h.ord(t, "", "mod", "versions", "1559212036")
	require.Zero(t, code)
	var vs []api.ModVersion
	require.NoError(t, json.Unmarshal([]byte(out), &vs))
	require.Len(t, vs, 1)
	require.Len(t, vs[0].BiKeys, 1)

	_, _, code = h.ord(t, "", "mod", "pin", "mods_1", "1559212036")
	require.Zero(t, code)
	_, _, code = h.ord(t, "", "mod", "remove", "mods_1", "1564026768")
	require.Zero(t, code)

	src := filepath.Join(h.dataDir, "imports", "tweaks")
	require.NoError(t, os.MkdirAll(src, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "mod.cpp"), []byte("x"), 0o640))
	_, errOut, code = h.ord(t, "", "mod", "import-local", "tweaks", "--path", src)
	require.Zero(t, code, errOut)
	out, errOut, code = h.ord(t, "", "mod", "attach-local", "mods_1", "tweaks", "--type", "servermod")
	require.Zero(t, code, errOut)
	require.NoError(t, json.Unmarshal([]byte(out), &added))
	assert.Equal(t, "local_tweaks", added.WorkshopID)
}

func TestSteamAuthWithGuard(t *testing.T) {
	h := newHarness(t)
	t.Setenv("FAKE_STEAM_MODE", "needguard")
	_, errOut, code := h.ord(t, "certa\n12345\n", "steam", "auth", "--user", "dono_dayz", "--password-stdin")
	require.Zero(t, code, errOut)
	assert.Contains(t, errOut, "sessao Steam")

	_, _, code = h.ord(t, "errada\n", "steam", "auth", "--user", "dono_dayz", "--password-stdin")
	assert.Equal(t, cli.ExitAuth, code)
	_, _, code = h.ord(t, "", "steam", "auth", "--user", "dono_dayz")
	assert.Equal(t, cli.ExitUsage, code, "sem terminal exige --password-stdin")

	// sem --user vale ORD_STEAM_USER; outra conta e recusada sem tentar na Steam (spec 15.6)
	t.Setenv("FAKE_STEAM_MODE", "")
	_, errOut, code = h.ord(t, "certa\n", "steam", "auth", "--password-stdin")
	require.Zero(t, code, errOut)
	assert.Contains(t, errOut, "sessao Steam de dono_dayz")
	_, errOut, code = h.ord(t, "certa\n", "steam", "auth", "--user", "sua_conta", "--password-stdin")
	assert.Equal(t, cli.ExitUsage, code, errOut)
	assert.Contains(t, errOut, "nada foi enviado a Steam")

	rows, _ := h.st.R.ListAuditChain(context.Background())
	for _, r := range rows {
		assert.NotContains(t, r.MetadataJson, "certa", "a senha nunca vai para a auditoria")
		assert.NotContains(t, r.MetadataJson, "12345")
	}
	require.NotEmpty(t, rows)
	assert.Equal(t, `{"user":"dono_dayz"}`, rows[0].MetadataJson)
}

func TestDepotAndRestartFlags(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.ord(t, "", "instance", "create", "dep_1", "--name", "D", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)
	out, errOut, code := h.ord(t, "", "mod", "add", "dep_1", "1559212036", "--type", "mod")
	require.Zero(t, code, errOut)
	var added api.AddedMod
	require.NoError(t, json.Unmarshal([]byte(out), &added))
	_, _, code = h.ord(t, "", "steam", "queue", "watch", added.JobID)
	require.Zero(t, code)

	out, _, code = h.ord(t, "", "depot", "status")
	require.Zero(t, code)
	var vs []api.DepotVersion
	require.NoError(t, json.Unmarshal([]byte(out), &vs))
	require.Len(t, vs, 1)
	assert.Equal(t, []string{"dep_1"}, vs[0].UsedBy)

	_, _, code = h.ord(t, "", "depot", "gc")
	assert.Equal(t, cli.ExitUsage, code, "gc sem --yes nem --dry-run")
	out, _, code = h.ord(t, "", "depot", "gc", "--dry-run")
	require.Zero(t, code)
	require.NoError(t, json.Unmarshal([]byte(out), &vs))
	assert.Empty(t, vs, "versao em uso nao e coletada")

	_, _, code = h.ord(t, "", "instance", "restart", "dep_1", "--warn-mins", "dez")
	assert.Equal(t, cli.ExitUsage, code)
	_, _, code = h.ord(t, "", "instance", "stop", "dep_1", "--warn-mins", "5,-1")
	assert.Equal(t, cli.ExitUsage, code)
}

func TestDeleteCommand(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	for _, id := range []string{"del_1", "del_2"} {
		_, errOut, code := h.ord(t, "", "instance", "create", id, "--name", id, "--map", "chernarusplus", "--wait")
		require.Zero(t, code, errOut)
	}
	keep, _ := h.st.R.GetInstance(ctx, "del_1")
	gone, _ := h.st.R.GetInstance(ctx, "del_2")

	_, _, code := h.ord(t, "", "instance", "delete", "del_1")
	assert.Equal(t, cli.ExitUsage, code, "delete sem --yes fora de TTY")
	_, _, code = h.ord(t, "outro\n", "instance", "delete", "del_1")
	assert.Equal(t, cli.ExitUsage, code)

	out, errOut, code := h.ord(t, "", "instance", "delete", "del_1", "--yes")
	require.Zero(t, code, errOut)
	var d provision.Deleted
	require.NoError(t, json.Unmarshal([]byte(out), &d))
	assert.False(t, d.Purged)
	assert.DirExists(t, keep.RootPath, "sem --purge-files os arquivos ficam")

	_, errOut, code = h.ord(t, "", "instance", "delete", "del_2", "--purge-files", "--yes")
	require.Zero(t, code, errOut)
	assert.NoDirExists(t, gone.RootPath)

	_, _, code = h.ord(t, "", "instance", "delete", "del_2", "--yes")
	assert.NotZero(t, code, "instancia ja excluida")

	ids, err := h.st.R.ListDeletedInstanceIDs(ctx)
	require.NoError(t, err)
	var got []string
	for _, id := range ids {
		got = append(got, *id)
	}
	assert.ElementsMatch(t, []string{"del_1", "del_2"}, got, "auditoria guarda os ids para o firewall sync")
}

func TestBackupWipeAndCleanupCommands(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.ord(t, "", "instance", "create", "bk_1", "--name", "B", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)
	inst, _ := h.st.R.GetInstance(context.Background(), "bk_1")
	storage := filepath.Join(inst.RootPath, "server", "mpmissions", "ord.chernarusplus", "storage_1")
	require.NoError(t, os.MkdirAll(filepath.Join(storage, "data"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(storage, "players.db"), []byte("p"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(storage, "data", "w.bin"), []byte("mundo"), 0o640))

	out, errOut, code := h.ord(t, "", "backup", "create", "bk_1", "--label", "antes")
	require.Zero(t, code, errOut)
	var b api.BackupResult
	require.NoError(t, json.Unmarshal([]byte(out), &b))
	assert.Equal(t, "consistent", b.Consistency)

	_, _, code = h.ord(t, "", "instance", "wipe", "bk_1", "--mode", "world")
	assert.Equal(t, cli.ExitUsage, code, "wipe sem --yes fora de TTY")
	_, errOut, code = h.ord(t, "", "instance", "wipe", "bk_1", "--mode", "world", "--yes")
	require.Zero(t, code, errOut)
	assert.NoFileExists(t, filepath.Join(storage, "data", "w.bin"))
	assert.FileExists(t, filepath.Join(storage, "players.db"))

	_, errOut, code = h.ord(t, "", "instance", "wipe-undo", "bk_1", "--yes")
	require.Zero(t, code, errOut)
	assert.FileExists(t, filepath.Join(storage, "data", "w.bin"))

	require.NoError(t, os.WriteFile(filepath.Join(storage, "data", "w.bin"), []byte("estragado"), 0o640))
	_, errOut, code = h.ord(t, "", "backup", "restore", "bk_1", b.ID, "--yes")
	require.Zero(t, code, errOut)
	got, _ := os.ReadFile(filepath.Join(storage, "data", "w.bin"))
	assert.Equal(t, "mundo", string(got))

	out, _, code = h.ord(t, "", "backup", "list", "bk_1")
	require.Zero(t, code)
	var items []api.BackupItem
	require.NoError(t, json.Unmarshal([]byte(out), &items))
	require.Len(t, items, 2, "manual + pre_restore")

	_, _, code = h.ord(t, "", "instance", "cleanup", "bk_1", "--dry-run")
	require.Zero(t, code)

	rows, _ := h.st.R.ListAuditChain(context.Background())
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action)
	}
	for _, a := range []string{"backup.create", "instance.wipe", "instance.wipe_undo", "backup.restore"} {
		assert.Contains(t, actions, a)
	}
}

func TestModAddCollection(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.ord(t, "", "instance", "create", "col_1", "--name", "C", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)
	_, errOut, code = h.ord(t, "", "mod", "add", "col_1", "777", "--type", "mod")
	assert.Equal(t, cli.ExitUsage, code, "colecao exige confirmacao")
	assert.Contains(t, errOut, "colecao com 2 itens")
	_, errOut, code = h.ord(t, "", "mod", "add", "col_1", "https://steamcommunity.com/sharedfiles/filedetails/?id=777", "--type", "mod", "--yes")
	require.Zero(t, code, errOut)
	out, _, _ := h.ord(t, "", "mod", "list", "col_1")
	var list []api.Mod
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list, 2)
	assert.Equal(t, "71", list[0].WorkshopID, "ordem da colecao")
}

func TestConfigHistoryLogsAndRCon(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.ord(t, "", "instance", "create", "cfg_1", "--name", "Cfg", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)

	_, errOut, code = h.ord(t, "", "instance", "config", "set", "cfg_1", "max_players=12", "password=Segredo1", "--reason", "evento")
	require.Zero(t, code, errOut)
	assert.Contains(t, errOut, "revisao 2 gravada", "a criacao gerou a revisao 1")
	_, _, code = h.ord(t, "", "instance", "config", "set", "cfg_1", "max_players=999")
	assert.Equal(t, cli.ExitUsage, code)

	out, _, code := h.ord(t, "", "instance", "config", "get", "cfg_1", "max_players")
	require.Zero(t, code)
	assert.JSONEq(t, `{"max_players":12}`, out)

	_, _, code = h.ord(t, "", "mod", "add", "cfg_1", "1559212036", "--type", "mod")
	require.Zero(t, code)
	out, _, code = h.ord(t, "", "instance", "config", "history", "cfg_1")
	require.Zero(t, code)
	var revs []api.Revision
	require.NoError(t, json.Unmarshal([]byte(out), &revs))
	require.Len(t, revs, 3, "criacao, config set e mod add")
	assert.Contains(t, *revs[0].Reason, "mod add 1559212036")

	out, _, code = h.ord(t, "", "instance", "config", "diff", "cfg_1", "1", "2")
	require.Zero(t, code)
	assert.Contains(t, out, "+ maxPlayers = 12;")
	assert.Contains(t, out, "senha de entrada alterada")
	assert.NotContains(t, out, "Segredo1")

	_, errOut, code = h.ord(t, "", "instance", "config", "restore", "cfg_1", "1")
	require.Zero(t, code, errOut)
	assert.Contains(t, errOut, "senhas atuais foram mantidas")
	cfgRow, _ := h.st.R.GetServerCfg(context.Background(), "cfg_1")
	assert.EqualValues(t, 60, cfgRow.MaxPlayers)
	mods, _ := h.st.R.ListInstanceMods(context.Background(), "cfg_1")
	assert.Empty(t, mods, "a revisao 1 nao tinha mods")

	rows, _ := h.st.R.ListAuditChain(context.Background())
	for _, r := range rows {
		assert.NotContains(t, r.MetadataJson, "Segredo1", "config.set audita so as chaves")
	}

	inst, _ := h.st.R.GetInstance(context.Background(), "cfg_1")
	rpt := filepath.Join(inst.RootPath, "profiles", "DayZServer_x64_1.RPT")
	require.NoError(t, os.WriteFile(rpt, []byte("linha 1\nlinha 2\nlinha 3\n"), 0o640))
	out, _, code = h.ord(t, "", "instance", "logs", "cfg_1", "--lines", "2")
	require.Zero(t, code)
	assert.Equal(t, "linha 2\nlinha 3\n", out)
	_, _, code = h.ord(t, "", "instance", "logs", "cfg_1", "--type", "crash")
	assert.Equal(t, cli.ExitUsage, code, "sem crash log")

	_, errOut, code = h.ord(t, "", "rcon", "send", "cfg_1", "players")
	assert.Equal(t, cli.ExitPrecondition, code, "instancia parada: %s", errOut)
}

func TestContentCommands(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	_, errOut, code := h.ord(t, "", "instance", "create", "ct_1", "--name", "C", "--map", "chernarusplus", "--wait")
	require.Zero(t, code, errOut)
	inst, _ := h.st.R.GetInstance(ctx, "ct_1")
	mission := content.MissionDir(inst)
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	orig := "<types>\n    <type name=\"AKM\">\n        <nominal>10</nominal>\n    </type>\n</types>\n"
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(orig), 0o640))

	// a web grava no rascunho; aqui o teste usa o servico direto
	edited := strings.Replace(orig, "<nominal>10</nominal>", "<nominal>25</nominal>", 1)
	_, err := h.cs.Save(ctx, "ct_1", "db/types.xml", []byte(edited), 0, "dono")
	require.NoError(t, err)

	out, errOut, code := h.ord(t, "", "content", "status", "ct_1", "--json")
	require.Zero(t, code, errOut)
	assert.Contains(t, out, `"db/types.xml"`)
	_, _, code = h.ord(t, "", "content", "validate", "ct_1")
	assert.Zero(t, code)
	out, _, code = h.ord(t, "", "content", "diff", "ct_1")
	require.Zero(t, code)
	var tws []content.ThreeWay
	require.NoError(t, json.Unmarshal([]byte(out), &tws))
	require.Len(t, tws, 1)
	assert.Contains(t, tws[0].DiskToDraft, "-        <nominal>10</nominal>\n+        <nominal>25</nominal>")

	out, errOut, code = h.ord(t, "", "content", "publish", "ct_1", "--json")
	require.Zero(t, code, errOut)
	var res content.PublishResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	require.NotEmpty(t, res.BatchID)
	disk, _ := os.ReadFile(filepath.Join(mission, "db", "types.xml"))
	assert.Equal(t, edited, string(disk))

	out, _, code = h.ord(t, "", "content", "history", "ct_1", "--json")
	require.Zero(t, code)
	var hist []content.Revision
	require.NoError(t, json.Unmarshal([]byte(out), &hist))
	require.Len(t, hist, 1)

	_, errOut, code = h.ord(t, "", "content", "revert", "ct_1", "--batch", res.BatchID)
	require.Zero(t, code, errOut)
	_, errOut, code = h.ord(t, "", "content", "publish", "ct_1")
	require.Zero(t, code, errOut)
	disk, _ = os.ReadFile(filepath.Join(mission, "db", "types.xml"))
	assert.Equal(t, orig, string(disk), "revertido")

	// erro de sintaxe: publish recusa com exit 9 e mostra a linha
	st, _ := h.cs.Status(ctx, "ct_1")
	_, err = h.cs.Save(ctx, "ct_1", "db/types.xml", []byte("<types>\n<type>\n</types>\n"), st.DraftRev, "dono")
	require.NoError(t, err)
	out, _, code = h.ord(t, "", "content", "publish", "ct_1")
	assert.Equal(t, cli.ExitPrecondition, code)
	var bad content.PublishResult
	require.NoError(t, json.Unmarshal([]byte(out), &bad), "problemas no JSON")
	require.Len(t, bad.Problems, 1)
	assert.Equal(t, 3, bad.Problems[0].Line)
	_, _, code = h.ord(t, "", "content", "discard", "ct_1")
	assert.Equal(t, cli.ExitUsage, code, "discard sem --yes fora de TTY")
	_, errOut, code = h.ord(t, "", "content", "discard", "ct_1", "--yes")
	require.Zero(t, code, errOut)

	// T-29 pela CLI: validate acusa min > nominal, fix --all corrige so o rascunho
	_, err = h.cs.Save(ctx, "ct_1", "db/types.xml", []byte(strings.Replace(orig, "</type>", "    <min>30</min>\n    </type>", 1)), 0, "dono")
	require.NoError(t, err)
	_, _, code = h.ord(t, "", "content", "validate", "ct_1")
	assert.Equal(t, cli.ExitPrecondition, code)
	out, errOut, code = h.ord(t, "", "content", "fix", "ct_1", "--all")
	require.Zero(t, code, errOut)
	assert.Contains(t, out, "db/types.xml")
	_, _, code = h.ord(t, "", "content", "validate", "ct_1")
	assert.Zero(t, code, "corrigido no rascunho")
	disk, _ = os.ReadFile(filepath.Join(mission, "db", "types.xml"))
	assert.Equal(t, orig, string(disk), "o disco nao mudou")

	rows, _ := h.st.R.ListAuditChain(ctx)
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action)
	}
	assert.Contains(t, actions, "content.publish")
	assert.Contains(t, actions, "content.revert")
	assert.Contains(t, actions, "content.discard")
	assert.Contains(t, actions, "content.fix")
}

func TestInstanceConfigMissionsCLI(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	_, errOut, code := h.ord(t, "Senha#Admin\n", "instance", "create", "mis_1", "--name", "Missao CLI",
		"--map", "chernarusplus", "--admin-password-stdin", "--wait")
	require.Zero(t, code, errOut)

	inst, err := h.st.R.GetInstance(ctx, "mis_1")
	require.NoError(t, err)
	mpDir := filepath.Join(inst.RootPath, "server", "mpmissions")
	altDir := filepath.Join(mpDir, "custom.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(altDir, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(altDir, "init.c"), []byte("void main(){}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(altDir, "db", "types.xml"), []byte("<types/>\n"), 0o600))

	// Lista missoes com --json.
	out, errOut, code := h.ord(t, "", "instance", "config", "missions", "mis_1", "--json")
	require.Zero(t, code, errOut)
	var view settings.MissionsView
	require.NoError(t, json.Unmarshal([]byte(out), &view))
	assert.Equal(t, inst.MissionFolder, view.Current)
	assert.False(t, view.HasContentDraft)
	var names []string
	for _, m := range view.Missions {
		names = append(names, m.Name)
	}
	assert.Contains(t, names, "custom.chernarusplus")

	// Recusa flags de outros parametros ou argumentos extras na mesma invocacao.
	_, _, code = h.ord(t, "", "instance", "config", "set-mission", "mis_1", "custom.chernarusplus", "--reason", "extra")
	assert.Equal(t, cli.ExitUsage, code)
	_, _, code = h.ord(t, "", "instance", "config", "set-mission", "mis_1", "custom.chernarusplus", "hostname=Outro")
	assert.Equal(t, cli.ExitUsage, code)
	_, _, code = h.ord(t, "", "instance", "config", "set-mission", "mis_1", "mission_folder=custom.chernarusplus")
	assert.Equal(t, cli.ExitUsage, code)

	// Fluxo generico config set tambem recusa chave de missao.
	_, _, code = h.ord(t, "", "instance", "config", "set", "mis_1", "mission_folder=custom.chernarusplus")
	assert.Equal(t, cli.ExitUsage, code)

	// Altera exclusivamente a missao com --json.
	out, errOut, code = h.ord(t, "", "instance", "config", "set-mission", "mis_1", "custom.chernarusplus", "--json")
	require.Zero(t, code, errOut)
	var res settings.MissionResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.True(t, res.Changed)
	assert.Equal(t, "custom.chernarusplus", res.Mission)
	assert.Equal(t, inst.MissionFolder, res.PreviousMission)
}
