package mods_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

type env struct {
	st  *store.Store
	m   *mods.Manager
	cfg *config.Config
	dir string
}

// fakeAPI responde GetPublishedFileDetails: IDs que comecam com 9 nao existem.
func fakeAPI(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		var out []map[string]any
		for i := 0; ; i++ {
			id := v.Get(fmt.Sprintf("publishedfileids[%d]", i))
			if id == "" {
				break
			}
			if strings.HasPrefix(id, "9") {
				out = append(out, map[string]any{"publishedfileid": id, "result": 9})
				continue
			}
			out = append(out, map[string]any{"publishedfileid": id, "result": 1, "title": "Mod " + id,
				"time_updated": 1731004800, "consumer_app_id": 221100, "visibility": 0, "banned": 0})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"result": 1, "publishedfiledetails": out}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setup(t *testing.T, steamUser string) *env {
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
	for i, id := range []string{"chernarus_1", "enoch_1"} {
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: id, Name: id, RootPath: filepath.Join(dir, id),
			MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: int64(i),
			GamePort: int64(2302 + 100*i), QueryPort: int64(27016 + 10*i), RconPort: int64(2310 + 100*i), RconPasswordEnc: "x",
			CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	}
	cfg := &config.Config{DataDir: dir, DepotDir: filepath.Join(dir, "depot"), SteamUser: steamUser}
	q := jobs.New(st, nil)
	api := fakeAPI(t)
	m := &mods.Manager{Cfg: cfg, Store: st, Queue: q, Runner: &steamcmd.Runner{Path: exe, Retries: 0},
		Workshop: &workshop.Client{HTTP: api.Client(), BaseURL: api.URL}}
	q.Register("download_mod", m.Download)
	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { q.Run(qctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{st: st, m: m, cfg: cfg, dir: dir}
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

func (e *env) instMod(t *testing.T, inst, id string) dbq.InstanceMod {
	t.Helper()
	im, err := e.st.R.GetInstanceMod(context.Background(), dbq.GetInstanceModParams{InstanceID: inst, WorkshopID: id})
	require.NoError(t, err)
	return im
}

func TestAddDownloadsAndPublishes(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "https://steamcommunity.com/sharedfiles/filedetails/?id=1559212036", Type: "mod", RequestedBy: "t"})
	require.NoError(t, err)
	assert.Equal(t, "1559212036", res.WorkshopID)
	assert.Equal(t, "Mod 1559212036", res.Name)
	assert.Nil(t, res.ActiveVersion)
	require.NotEmpty(t, res.JobID)
	im := e.instMod(t, "chernarus_1", "1559212036")
	assert.EqualValues(t, 1, im.CopyKeys, "mod de cliente copia as chaves por padrao")

	// segunda instancia pede o mesmo mod antes do fim do download: reaproveita o job
	res2, err := e.m.Add(ctx, mods.AddRequest{Instance: "enoch_1", Ref: "1559212036", Type: "servermod"})
	require.NoError(t, err)
	if res2.JobID != "" {
		assert.Equal(t, res.JobID, res2.JobID)
	}
	assert.EqualValues(t, 0, e.instMod(t, "enoch_1", "1559212036").CopyKeys, "servermod nao copia chaves por padrao")

	j := e.waitJob(t, res.JobID)
	require.Equal(t, jobs.StatusCompleted, j.Status, "%v", j.ErrorMessage)
	mv, err := e.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: "1559212036", Version: "1731004800"})
	require.NoError(t, err)
	assert.Equal(t, depot.VersionDir(e.cfg.DepotDir, "1559212036", "1731004800"), mv.Path)
	assert.Contains(t, mv.BikeysJson, "k1559212036.bikey")
	assert.Equal(t, "1731004800", *e.instMod(t, "chernarus_1", "1559212036").ActiveVersion, "primeira versao ativada")
	assert.Equal(t, "1731004800", *e.instMod(t, "enoch_1", "1559212036").ActiveVersion)
	mod, _ := e.st.R.GetMod(ctx, "1559212036")
	assert.EqualValues(t, 1731004800000, mod.RemoteUpdatedAt, "segundos -> ms na borda")

	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod"})
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "mod repetido")
	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "9123", Type: "mod"})
	assert.Equal(t, cli.ExitUsage, cli.Code(err), "item inexistente no Workshop")
	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1", Type: "plugin"})
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
}

func TestNewVersionPinAndUnpin(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1564026768", Type: "mod"})
	require.NoError(t, err)
	e.waitJob(t, res.JobID)

	t.Setenv("FAKE_WS_TIME", "1732400000") // o autor publicou uma versao nova
	jid, err := e.m.EnqueueDownload(ctx, "1564026768", "t")
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, jid).Status)
	vs, err := e.m.Versions(ctx, "1564026768")
	require.NoError(t, err)
	require.Len(t, vs, 2)
	assert.Equal(t, "1731004800", *e.instMod(t, "chernarus_1", "1564026768").ActiveVersion,
		"a versao ativa so muda no proximo boot, com a instancia parada")

	v, err := e.m.Pin(ctx, "chernarus_1", "1564026768", "")
	require.NoError(t, err)
	assert.Equal(t, "1731004800", v)
	_, err = e.m.Pin(ctx, "chernarus_1", "1564026768", "0000")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	require.NoError(t, e.m.Unpin(ctx, "chernarus_1", "1564026768"))
	assert.Nil(t, e.instMod(t, "chernarus_1", "1564026768").PinnedVersion)
}

func TestReorderTwoPhase(t *testing.T) { // T-14
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	for _, id := range []string{"1", "2", "3"} {
		_, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: id, Type: "mod"})
		require.NoError(t, err)
	}
	require.NoError(t, e.m.Reorder(ctx, "chernarus_1", "mod", []string{"2", "1", "3"}))
	got, _ := e.st.R.ModsOfType(ctx, dbq.ModsOfTypeParams{InstanceID: "chernarus_1", ModType: "mod"})
	assert.Equal(t, []string{"2", "1", "3"}, got)

	assert.Equal(t, cli.ExitUsage, cli.Code(e.m.Reorder(ctx, "chernarus_1", "mod", []string{"1", "2"})))
	assert.Equal(t, cli.ExitUsage, cli.Code(e.m.Reorder(ctx, "chernarus_1", "mod", []string{"1", "1", "3"})))

	require.NoError(t, e.m.Remove(ctx, "chernarus_1", "1"))
	assert.Equal(t, cli.ExitUsage, cli.Code(e.m.Remove(ctx, "chernarus_1", "1")))
}

func TestLocalModImportAndAttach(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()
	src := filepath.Join(e.cfg.DataDir, "imports", "tweaks")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "t.pbo"), []byte("v1"), 0o640))

	id, v1, err := e.m.ImportLocal(ctx, "server_tweaks", src, "Server Tweaks")
	require.NoError(t, err)
	assert.Equal(t, "local_server_tweaks", id)
	_, again, err := e.m.ImportLocal(ctx, "server_tweaks", src, "")
	require.NoError(t, err)
	assert.Equal(t, v1, again, "mesmo conteudo, mesma versao")

	res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: id, Type: "servermod"})
	require.NoError(t, err)
	assert.Empty(t, res.JobID, "mod local nao passa pelo SteamCMD")
	require.NotNil(t, res.ActiveVersion)
	assert.Equal(t, v1, *res.ActiveVersion)

	require.NoError(t, os.WriteFile(filepath.Join(src, "addons", "t.pbo"), []byte("v2"), 0o640))
	_, v2, err := e.m.ImportLocal(ctx, "server_tweaks", src, "")
	require.NoError(t, err)
	assert.NotEqual(t, v1, v2, "conteudo novo cria outra versao")

	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "local_nao_existe", Type: "servermod"})
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	_, _, err = e.m.ImportLocal(ctx, "Bad Slug", src, "")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
}

func TestDownloadNeedsSteamUserAndSession(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()
	res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod"})
	require.NoError(t, err)
	j := e.waitJob(t, res.JobID)
	assert.Equal(t, jobs.StatusFailed, j.Status)
	assert.Contains(t, *j.ErrorMessage, "ORD_STEAM_USER")

	e.cfg.SteamUser = "dono_dayz"
	t.Setenv("FAKE_STEAM_SESSION", "none") // sessao expirada: o SteamCMD pede a senha
	jid, err := e.m.EnqueueDownload(ctx, "1559212036", "t")
	require.NoError(t, err)
	j = e.waitJob(t, jid)
	assert.Equal(t, jobs.StatusFailed, j.Status)
	assert.Contains(t, *j.ErrorMessage, "auth_required")
}

func TestAuth(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	r, err := e.m.Auth(ctx, "dono_dayz", "certa", "")
	require.NoError(t, err)
	assert.True(t, r.OK)

	t.Setenv("FAKE_STEAM_MODE", "needguard")
	r, err = e.m.Auth(ctx, "dono_dayz", "certa", "")
	require.NoError(t, err)
	assert.True(t, r.NeedGuard, "pede o codigo do Steam Guard")
	r, err = e.m.Auth(ctx, "dono_dayz", "certa", "12345")
	require.NoError(t, err)
	assert.True(t, r.OK)

	_, err = e.m.Auth(ctx, "dono_dayz", "errada", "")
	assert.Equal(t, cli.ExitAuth, cli.Code(err))
}

// Validacao real (spec 15.6): um usuario de exemplo ("sua_conta") chegou a Steam e gastou tentativas.
func TestAuthOnlyConfiguredAccount(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	// modo que faria o SteamCMD falso travar: se ele fosse chamado, o teste demoraria um minuto
	t.Setenv("FAKE_STEAM_MODE", "needguard")
	start := time.Now()
	_, err := e.m.Auth(ctx, "sua_conta", "certa", "")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	assert.Contains(t, err.Error(), "dono_dayz")
	assert.Less(t, time.Since(start), 5*time.Second, "recusado antes de chamar o SteamCMD")

	t.Setenv("FAKE_STEAM_MODE", "")
	r, err := e.m.Auth(ctx, "", "certa", "")
	require.NoError(t, err)
	assert.Equal(t, "dono_dayz", r.User, "sem usuario vale ORD_STEAM_USER")
	r, err = e.m.Auth(ctx, "DONO_DAYZ", "certa", "")
	require.NoError(t, err, "nome de conta Steam nao diferencia maiusculas")
	assert.True(t, r.OK)
}

func TestEnqueueUpdateAndPendingDeduplication(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()
	e.m.Queue.SetPaused(true) // mantem jobs em queued para validar deduplicacao

	nowMs := time.Now().UnixMilli()
	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, local_source_path, remote_updated_at, remote_status, last_checked_at)
		VALUES ('1001', 'CF', 'steam', NULL, 2000000, 'ok', ?),
		       ('1002', 'COT', 'steam', NULL, 1000000, 'ok', ?),
		       ('1003', 'RemovedMod', 'steam', NULL, 2000000, 'removed', ?),
		       ('local_custom', 'Custom', 'local', 'C:\mods\custom', 0, 'ok', NULL)`, nowMs, nowMs, nowMs)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at)
		VALUES ('1001', '1500', 'C:\depot\mods\1001\1500', 10, 'h1', 1),
		       ('1002', '1000', 'C:\depot\mods\1002\1000', 10, 'h2', 1)`)
	require.NoError(t, err)

	// DepotStatus expoe remote_updated_at, remote_status, last_checked_at e update_available.
	st, err := e.m.DepotStatus(ctx)
	require.NoError(t, err)
	byID := map[string]mods.VersionInfo{}
	for _, v := range st {
		byID[v.WorkshopID] = v
	}
	assert.True(t, byID["1001"].UpdateAvailable)
	assert.Equal(t, int64(2000000), byID["1001"].RemoteUpdatedAt)
	assert.Equal(t, "ok", byID["1001"].RemoteStatus)
	assert.NotNil(t, byID["1001"].LastCheckedAt)
	assert.False(t, byID["1002"].UpdateAvailable)

	// Local e removido sao recusados em EnqueueUpdate.
	_, err = e.m.EnqueueUpdate(ctx, "local_custom", "admin")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	_, err = e.m.EnqueueUpdate(ctx, "1003", "admin")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))

	// EnqueueUpdate deduplica por workshop_id.
	first, err := e.m.EnqueueUpdate(ctx, "1001", "admin")
	require.NoError(t, err)
	assert.False(t, first.Deduplicated)
	assert.NotEmpty(t, first.JobID)

	second, err := e.m.EnqueueUpdate(ctx, "1001", "admin")
	require.NoError(t, err)
	assert.True(t, second.Deduplicated)
	assert.Equal(t, first.JobID, second.JobID)

	// EnqueuePendingUpdates deduplica 1001 (ja na fila), ignora 1002 (atualizado) e pula 1003 (removed).
	batch, err := e.m.EnqueuePendingUpdates(ctx, "admin")
	require.NoError(t, err)
	assert.Empty(t, batch.Enqueued)
	require.Len(t, batch.Deduplicated, 1)
	assert.Equal(t, "1001", batch.Deduplicated[0].WorkshopID)
	assert.Equal(t, first.JobID, batch.Deduplicated[0].JobID)
	assert.Equal(t, "workshop_removed", batch.Skipped["1003"])
}

func TestRepairPromotionAndSafePublish(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()

	// 1) Adiciona e baixa o mod normalmente.
	res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod"})
	require.NoError(t, err)
	j := e.waitJob(t, res.JobID)
	require.Equal(t, jobs.StatusCompleted, j.Status)

	vs, err := e.m.Versions(ctx, "1559212036")
	require.NoError(t, err)
	require.Len(t, vs, 1)
	verDir := vs[0].Path
	// Planta um arquivo marcador/corrompido no deposito para verificar se o reparo substitui a pasta.
	corruptMarker := filepath.Join(verDir, "corrupt.marker")
	require.NoError(t, os.WriteFile(corruptMarker, []byte("corrompido"), 0o640))

	// 2) Testa promocao de job queued para repair + deduplicacao.
	e.m.Queue.SetPaused(true)
	upd, err := e.m.EnqueueUpdate(ctx, "1559212036", "admin")
	require.NoError(t, err)
	repPromoted, err := e.m.EnqueueRepair(ctx, "1559212036", "admin")
	require.NoError(t, err)
	assert.True(t, repPromoted.Deduplicated)
	assert.True(t, repPromoted.Promoted)
	assert.Equal(t, upd.JobID, repPromoted.JobID)

	// Repetir EnqueueRepair com job ja em modo repair apenas deduplica.
	repAgain, err := e.m.EnqueueRepair(ctx, "1559212036", "admin")
	require.NoError(t, err)
	assert.True(t, repAgain.Deduplicated)
	assert.False(t, repAgain.Promoted)
	assert.Equal(t, upd.JobID, repAgain.JobID)

	// 3) Com chernarus_1 parada, o reparo substitui no lugar e chama Relink na instancia parada.
	var relinked []string
	e.m.Relink = func(_ context.Context, id string) (depot.RelinkResult, error) {
		relinked = append(relinked, id)
		return depot.RelinkResult{}, nil
	}
	e.m.Queue.SetPaused(false)
	j = e.waitJob(t, repPromoted.JobID)
	require.Equal(t, jobs.StatusCompleted, j.Status)
	assert.Equal(t, []string{"chernarus_1"}, relinked)
	assert.NoFileExists(t, corruptMarker, "pasta corrompida foi substituida pelo reparo")

	// 4) Com chernarus_1 rodando (ADR-03), o reparo NAO substitui a pasta em uso nem chama Relink nela;
	// publica como nova versao imutavel <ts>-repair-<hash8>.
	relinked = nil
	_, err = e.st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)
	activeMarker := filepath.Join(verDir, "active.marker")
	require.NoError(t, os.WriteFile(activeMarker, []byte("em-uso-pelo-servidor"), 0o640))

	repActive, err := e.m.EnqueueRepair(ctx, "1559212036", "admin")
	require.NoError(t, err)
	assert.False(t, repActive.Deduplicated)
	j = e.waitJob(t, repActive.JobID)
	require.Equal(t, jobs.StatusCompleted, j.Status)
	assert.Empty(t, relinked, "instancia rodando nao deve ser relinkada")
	b, err := os.ReadFile(activeMarker)
	require.NoError(t, err)
	assert.Equal(t, "em-uso-pelo-servidor", string(b), "pasta em uso por instancia ativa permanece intacta")

	vs, err = e.m.Versions(ctx, "1559212036")
	require.NoError(t, err)
	require.Len(t, vs, 2, "nova versao imutavel de reparo foi criada")
	assert.Contains(t, vs[0].Version, "-repair-")
}

func TestImportLocalHardenedValidation(t *testing.T) {
	e := setup(t, "")
	ctx := context.Background()

	// Configura DataDir, InstancesDir, DepotDir e a raiz permitida <DataDir>\imports\.
	dataDir := filepath.Join(e.dir, "managed_data")
	instancesDir := filepath.Join(dataDir, "instances")
	depotDir := filepath.Join(dataDir, "depot")
	importsDir := filepath.Join(dataDir, "imports")
	require.NoError(t, os.MkdirAll(filepath.Join(instancesDir, "chernarus_1"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(depotDir, "mods"), 0o750))
	require.NoError(t, os.MkdirAll(importsDir, 0o750))
	e.cfg.DataDir = dataDir
	e.cfg.InstancesDir = instancesDir
	e.cfg.DepotDir = depotDir

	// Pasta fora da raiz <DataDir>\imports\ (deve ser bloqueada).
	extSrc := filepath.Join(e.dir, "external_mod")
	require.NoError(t, os.MkdirAll(filepath.Join(extSrc, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(extSrc, "addons", "a.pbo"), []byte("fora-da-raiz"), 0o640))

	// Pasta valida dentro de <DataDir>\imports\<pasta>.
	allowedSrc := filepath.Join(importsDir, "meu_mod_local")
	require.NoError(t, os.MkdirAll(filepath.Join(allowedSrc, "addons"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(allowedSrc, "addons", "a.pbo"), []byte("conteudo-v1"), 0o640))

	// Pasta com prefixo parecido (<DataDir>\imports_extra\mod) tambem deve ser bloqueada.
	siblingSrc := filepath.Join(dataDir, "imports_extra", "mod")
	require.NoError(t, os.MkdirAll(filepath.Join(siblingSrc, "addons"), 0o750))

	// Caminhos invalidos / traversal / dispositivos / UNC / ADS / fora de imports\ devem ser rejeitados com ExitUsage (400).
	badPaths := []string{
		"",
		"   ",
		"relativo/mod",
		filepath.Join("imports", "meu_mod_local"),
		allowedSrc + string(filepath.Separator) + ".." + string(filepath.Separator) + "meu_mod_local",
		importsDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "depot",
		importsDir, // raiz imports\ em si nao e um mod
		extSrc,
		siblingSrc,
		`\\.\PhysicalDrive0`,
		`\\?\C:\Windows`,
		`\\servidor\share\mod`,
		filepath.Join(importsDir, "NUL"),
		filepath.Join(importsDir, "CON", "sub"),
		allowedSrc + ":ads",
		allowedSrc + "\x00bad",
	}
	for _, p := range badPaths {
		_, _, err := e.m.ImportLocal(ctx, "valid_slug", p, "")
		require.Error(t, err, "caminho %q deveria ser rejeitado", p)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "caminho %q deveria retornar ExitUsage", p)
	}

	// Origens dentro de DataDir (fora de imports\), InstancesDir ou DepotDir sao bloqueadas.
	inData := filepath.Join(dataDir, "submod")
	inInst := filepath.Join(instancesDir, "chernarus_1", "mod")
	inDepot := filepath.Join(depotDir, "cache", "mod")
	for _, d := range []string{inData, inInst, inDepot, dataDir, instancesDir, depotDir} {
		require.NoError(t, os.MkdirAll(d, 0o750))
		_, _, err := e.m.ImportLocal(ctx, "blocked_dir", d, "")
		require.Error(t, err, "origem gerenciada %q deveria ser bloqueada", d)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Arquivo comum (nao diretorio) dentro de imports\ e rejeitado.
	fileOnly := filepath.Join(importsDir, "arquivo.txt")
	require.NoError(t, os.WriteFile(fileOnly, []byte("x"), 0o640))
	_, _, err := e.m.ImportLocal(ctx, "file_only", fileOnly, "")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Junction dentro de imports\ apontando para fora ou aninhada na arvore e rejeitada com ExitUsage.
	juncRoot := filepath.Join(importsDir, "junc_root")
	if jerr := depot.CreateJunction(juncRoot, extSrc); jerr == nil {
		_, _, err = e.m.ImportLocal(ctx, "junc_root", juncRoot, "")
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))

		nestedParent := filepath.Join(importsDir, "mod_nested_junc")
		require.NoError(t, os.MkdirAll(filepath.Join(nestedParent, "addons"), 0o750))
		require.NoError(t, depot.CreateJunction(filepath.Join(nestedParent, "escape"), extSrc))
		_, _, err = e.m.ImportLocal(ctx, "junc_nested", nestedParent, "")
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Origem valida dentro de <DataDir>\imports\<pasta> e copiada para o deposito imutavel (nunca linkada diretamente).
	id, ver, err := e.m.ImportLocal(ctx, "meu_mod_local", allowedSrc, "Meu Mod Local")
	require.NoError(t, err)
	assert.Equal(t, "local_meu_mod_local", id)
	assert.Regexp(t, `^sha256-[0-9a-f]{16}$`, ver)

	publishedDir := depot.VersionDir(depotDir, id, ver)
	assert.False(t, depot.IsJunction(publishedDir), "deposito deve conter copia real, nunca junction para a origem")

	// Alterar a pasta de origem nao altera a versao publicada no deposito.
	require.NoError(t, os.WriteFile(filepath.Join(allowedSrc, "addons", "a.pbo"), []byte("alterado"), 0o640))
	got, err := os.ReadFile(filepath.Join(publishedDir, "addons", "a.pbo"))
	require.NoError(t, err)
	assert.Equal(t, "conteudo-v1", string(got))
}

func TestDownloadBatchSingleInvocationPartialPublishAndFallback(t *testing.T) {
	e := setup(t, "dono_dayz")
	e.m.Queue.SetPaused(true)
	e.m.Queue.RegisterBatch("download_mod", jobs.DefaultMaxBatch, e.m.DownloadBatch)

	invFile := filepath.Join(e.dir, "invocations.log")
	t.Setenv("FAKE_WS_INVOCATIONS", invFile)
	t.Setenv("FAKE_STEAM_STATE", filepath.Join(e.dir, "state"))
	// O mod 1564026768 falha uma vez no lote e deve recuperar via fallback individual.
	t.Setenv("FAKE_WS_FAIL_ONCE_IDS", "1564026768")

	ctx := context.Background()
	ids := []string{"1559212036", "1564026768", "1565871491"}
	jobIDs := make([]string, 0, len(ids))
	for _, wid := range ids {
		res, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: wid, Type: "mod", RequestedBy: "admin"})
		require.NoError(t, err)
		require.NotEmpty(t, res.JobID)
		jobIDs = append(jobIDs, res.JobID)
	}

	e.m.Queue.SetPaused(false)
	for _, jid := range jobIDs {
		j := e.waitJob(t, jid)
		assert.Equal(t, jobs.StatusCompleted, j.Status, "job %s err=%v", jid, j.ErrorMessage)
		require.NotNil(t, j.ProgressPct)
		assert.EqualValues(t, 100, *j.ProgressPct)
	}

	// Todos os 3 mods publicados no deposito.
	for _, wid := range ids {
		ver, err := e.st.R.LatestReadyVersion(ctx, wid)
		require.NoError(t, err)
		assert.Equal(t, "1731004800", ver)
	}

	// Confirma apenas 2 invocacoes do SteamCMD: 1 lote com os 3 + 1 fallback individual do item falho.
	raw, err := os.ReadFile(invFile)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Equal(t, []string{"1559212036,1564026768,1565871491", "1564026768"}, lines)
}

func TestDownloadBatchFatalSteamGuardSkipsFallback(t *testing.T) {
	e := setup(t, "dono_dayz")
	e.m.Queue.SetPaused(true)
	e.m.Queue.RegisterBatch("download_mod", jobs.DefaultMaxBatch, e.m.DownloadBatch)

	invFile := filepath.Join(e.dir, "invocations_guard.log")
	t.Setenv("FAKE_WS_INVOCATIONS", invFile)
	t.Setenv("FAKE_STEAM_MODE", "guard")

	ctx := context.Background()
	r1, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod", RequestedBy: "admin"})
	require.NoError(t, err)
	r2, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1564026768", Type: "mod", RequestedBy: "admin"})
	require.NoError(t, err)

	e.m.Queue.SetPaused(false)
	for _, jid := range []string{r1.JobID, r2.JobID} {
		j := e.waitJob(t, jid)
		assert.Equal(t, jobs.StatusFailed, j.Status)
		require.NotNil(t, j.ErrorMessage)
		assert.Equal(t, steamcmd.FailSteamGuard, *j.ErrorMessage)
	}

	// Falha fatal de sessao nao pode disparar fallback individual (evita lockout na Steam).
	raw, err := os.ReadFile(invFile)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Equal(t, []string{"1559212036,1564026768"}, lines)
}

func TestApplyInstanceModsAtomicOrderEnabledPinAndDownload(t *testing.T) {
	e := setup(t, "dono_dayz")
	e.m.Queue.SetPaused(true)
	ctx := context.Background()

	// Simula instancia em execucao (ADR-03: aplicacao marca config_pending_restart sem tocar no processo).
	_, err := e.st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	// Pre-cadastra 1559212036 com versao pronta no deposito e 1564026768 tambem pronta.
	_, err = e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, remote_updated_at, remote_status)
		VALUES ('1559212036', 'CF', 'steam', 1731004800000, 'ok'),
		       ('1564026768', 'COT', 'steam', 1731004800000, 'ok')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at)
		VALUES ('1559212036', '1731004800', 'C:\depot\mods\1559212036\1731004800', 100, 'h1', 1),
		       ('1564026768', '1731004800', 'C:\depot\mods\1564026768\1731004800', 100, 'h2', 1)`)
	require.NoError(t, err)

	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod", RequestedBy: "admin"})
	require.NoError(t, err)
	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1564026768", Type: "mod", RequestedBy: "admin"})
	require.NoError(t, err)

	disabled := false
	enabled := true
	pinVer := "1731004800"
	// Rejeita duplicata (ExitUsage) e pin inexistente (ExitPrecondition) sem alterar o banco.
	_, err = e.m.ApplyInstanceMods(ctx, mods.ApplyInstanceModsRequest{
		Instance:    "chernarus_1",
		RequestedBy: "admin",
		Mods: []mods.InstanceModInput{
			{Ref: "1559212036", Type: "mod"},
			{Ref: "1559212036", Type: "servermod"},
		},
	})
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	badPin := "9999999"
	_, err = e.m.ApplyInstanceMods(ctx, mods.ApplyInstanceModsRequest{
		Instance:    "chernarus_1",
		RequestedBy: "admin",
		Mods:        []mods.InstanceModInput{{Ref: "1559212036", Type: "mod", PinnedVersion: &badPin}},
	})
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))

	// Aplicacao valida: adiciona novo mod 1565871491 (sem versao -> enfileira download),
	// desabilita e fixa 1559212036, e remove 1564026768.
	res, err := e.m.ApplyInstanceMods(ctx, mods.ApplyInstanceModsRequest{
		Instance:    "chernarus_1",
		RequestedBy: "admin",
		Mods: []mods.InstanceModInput{
			{Ref: "1565871491", Type: "mod", Enabled: &enabled},
			{Ref: "1559212036", Type: "mod", Enabled: &disabled, PinnedVersion: &pinVer},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Added)
	assert.Equal(t, 1, res.Removed)
	assert.Equal(t, 1, res.Updated)
	assert.True(t, res.ConfigPendingRestart)
	require.Len(t, res.Downloads, 1)
	assert.Equal(t, "1565871491", res.Downloads[0].WorkshopID)
	assert.NotEmpty(t, res.Downloads[0].JobID)

	rows, err := e.st.R.ListInstanceMods(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "1565871491", rows[0].WorkshopID)
	assert.EqualValues(t, 1, rows[0].LoadOrder)
	assert.EqualValues(t, 1, rows[0].Enabled)
	assert.Equal(t, "1559212036", rows[1].WorkshopID)
	assert.EqualValues(t, 2, rows[1].LoadOrder)
	assert.EqualValues(t, 0, rows[1].Enabled)
	require.NotNil(t, rows[1].PinnedVersion)
	assert.Equal(t, "1731004800", *rows[1].PinnedVersion)
}

// testInstanceLocker simula supervisor.WithStopped com trava nao reentrante por instancia.
type testInstanceLocker struct {
	st *store.Store

	mu          sync.Mutex
	locks       map[string]chan struct{}
	held        map[string]bool
	calls       map[string]int
	beforeCheck func(id string)
}

func newTestInstanceLocker(st *store.Store) *testInstanceLocker {
	return &testInstanceLocker{
		st:    st,
		locks: map[string]chan struct{}{},
		held:  map[string]bool{},
		calls: map[string]int{},
	}
}

func (l *testInstanceLocker) lockFor(id string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := l.locks[id]
	if ch == nil {
		ch = make(chan struct{}, 1)
		l.locks[id] = ch
	}
	return ch
}

func (l *testInstanceLocker) acquire(ctx context.Context, id string) (func(), error) {
	ch := l.lockFor(id)
	select {
	case ch <- struct{}{}:
		l.mu.Lock()
		l.held[id] = true
		l.mu.Unlock()
		return func() {
			l.mu.Lock()
			l.held[id] = false
			l.mu.Unlock()
			<-ch
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *testInstanceLocker) isHeld(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[id]
}

func (l *testInstanceLocker) callCount(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[id]
}

func (l *testInstanceLocker) WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error {
	if l.beforeCheck != nil {
		l.beforeCheck(id)
	}
	unlock, err := l.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()

	l.mu.Lock()
	l.calls[id]++
	l.mu.Unlock()

	inst, err := l.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	switch inst.Status {
	case "stopped", "crashed", "crash_loop":
		return fn(inst)
	default:
		return cli.Codef(cli.ExitPrecondition, "instancia %s precisa estar parada (status %s)", id, inst.Status)
	}
}

func TestRepairGuardedByWithStopped(t *testing.T) {
	e := setup(t, "dono_dayz")
	ctx := context.Background()

	// Vincula o mesmo mod em duas instancias (chernarus_1 e enoch_1) e baixa a versao inicial.
	r1, err := e.m.Add(ctx, mods.AddRequest{Instance: "chernarus_1", Ref: "1559212036", Type: "mod"})
	require.NoError(t, err)
	_, err = e.m.Add(ctx, mods.AddRequest{Instance: "enoch_1", Ref: "1559212036", Type: "mod"})
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, r1.JobID).Status)
	require.Equal(t, "1731004800", *e.instMod(t, "chernarus_1", "1559212036").ActiveVersion)
	require.Equal(t, "1731004800", *e.instMod(t, "enoch_1", "1559212036").ActiveVersion)

	// 1) chernarus_1 rodando, enoch_1 parada:
	//    - gera versao imutavel <ts>-repair-<hash8>
	//    - chernarus_1 e recusada por WithStopped (nao altera active_version nem chama Relink)
	//    - enoch_1 executa SetActiveVersion + Relink sob a trava WithStopped.
	_, err = e.st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	locker := newTestInstanceLocker(e.st)
	e.m.Sup = locker

	var relinkMu sync.Mutex
	var relinked []string
	var relinkHeldLock atomic.Bool
	e.m.Relink = func(_ context.Context, id string) (depot.RelinkResult, error) {
		relinkHeldLock.Store(locker.isHeld(id))
		relinkMu.Lock()
		relinked = append(relinked, id)
		relinkMu.Unlock()
		return depot.RelinkResult{}, nil
	}

	rep, err := e.m.EnqueueRepair(ctx, "1559212036", "admin")
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, rep.JobID).Status)

	assert.Equal(t, 1, locker.callCount("chernarus_1"))
	assert.Equal(t, 1, locker.callCount("enoch_1"))
	assert.Equal(t, "1731004800", *e.instMod(t, "chernarus_1", "1559212036").ActiveVersion, "instancia rodando nao pode ter active_version alterado")
	assert.Contains(t, *e.instMod(t, "enoch_1", "1559212036").ActiveVersion, "-repair-", "instancia parada deve apontar para versao reparada")
	relinkMu.Lock()
	assert.Equal(t, []string{"enoch_1"}, relinked, "apenas instancia parada deve receber Relink")
	relinkMu.Unlock()
	assert.True(t, relinkHeldLock.Load(), "Relink deve executar enquanto a trava WithStopped esta adquirida")

	// 2) Simula corrida com boot() concorrente em enoch_1:
	//    enoch_1 estava parada no snapshot inicial, mas um boot() concorrente adquire a trava e muda
	//    status para 'running' antes de WithStopped executar o reparo -> reparo recusa com seguranca.
	_, err = e.st.Write.Exec(`UPDATE instance_mods SET active_version = '1731004800' WHERE instance_id = 'enoch_1' AND workshop_id = '1559212036'`)
	require.NoError(t, err)
	relinkMu.Lock()
	relinked = nil
	relinkMu.Unlock()

	var bootOnce sync.Once
	bootDone := make(chan struct{})
	locker.beforeCheck = func(id string) {
		if id != "enoch_1" {
			return
		}
		bootOnce.Do(func() {
			unlock, lerr := locker.acquire(ctx, "enoch_1")
			if lerr == nil {
				_, _ = e.st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'enoch_1'`)
				unlock()
			}
			close(bootDone)
		})
	}

	rep2, err := e.m.EnqueueRepair(ctx, "1559212036", "admin")
	require.NoError(t, err)
	require.Equal(t, jobs.StatusCompleted, e.waitJob(t, rep2.JobID).Status)
	<-bootDone

	assert.Equal(t, "1731004800", *e.instMod(t, "enoch_1", "1559212036").ActiveVersion, "boot concorrente impede alteracao de active_version")
	relinkMu.Lock()
	assert.Empty(t, relinked, "boot concorrente impede Relink na instancia que passou a running")
	relinkMu.Unlock()
}
