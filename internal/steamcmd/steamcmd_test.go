package steamcmd_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

const appworkshop = `"AppWorkshop"
{
	"appid"		"221100"
	"SizeOnDisk"		"123"
	"WorkshopItemsInstalled"
	{
		"1559212036"
		{
			"size"		"1034227"
			"timeupdated"		"1731004800"
			"manifest"		"5312431829591880744"
		}
		"1564026768"
		{
			"size"		"86048170"
			"timeupdated"		"1732400000"
			"manifest"		"4223459311021123951"
		}
	}
	// comentario ignorado
	"WorkshopItemDetails" { }
}`

func TestParseAppWorkshop(t *testing.T) {
	items, err := steamcmd.ParseAppWorkshop(strings.NewReader(appworkshop))
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "1732400000", items["1564026768"].TimeUpdated)
	assert.Equal(t, "1034227", items["1559212036"].Size)
}

func TestParseAppManifestAndEscapes(t *testing.T) {
	m, err := steamcmd.ParseAppManifest(strings.NewReader("\"AppState\"\n{\n \"appid\" \"223350\"\n \"BuildID\" \"16492811\"\n \"installdir\" \"Day\\\"Z\"\n}\n"))
	require.NoError(t, err)
	assert.Equal(t, "223350", m.AppID)
	assert.Equal(t, "16492811", m.BuildID, "chaves sem diferenciar maiusculas")
	assert.Equal(t, `Day"Z`, m.InstallDir)

	_, err = steamcmd.ParseVDF(strings.NewReader(`"a" { "b" "c"`))
	require.Error(t, err)
	_, err = steamcmd.ParseAppManifest(strings.NewReader(`"Outro" { }`))
	require.Error(t, err)
}

func TestBuildIDFromAppInfo(t *testing.T) {
	out := "Connecting anonymously...OK\nAppID : 223350, change number : 1\n\"223350\"\n{\n\t\"depots\"\n\t{\n\t\t\"branches\"\n\t\t{\n\t\t\t\"public\" { \"buildid\" \"16492811\" }\n\t\t\t\"experimental\" { \"buildid\" \"9\" }\n\t\t}\n\t}\n}\nUnloading Steam API...OK\n"
	b, err := steamcmd.BuildIDFromAppInfo(out, "223350", "public")
	require.NoError(t, err)
	assert.Equal(t, "16492811", b)
	_, err = steamcmd.BuildIDFromAppInfo(out, "223350", "nao-existe")
	require.Error(t, err)
	_, err = steamcmd.BuildIDFromAppInfo("sem bloco", "223350", "public")
	require.Error(t, err)
}

func fakeRunner(t *testing.T, mode string) *steamcmd.Runner {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("FAKE_STEAMCMD", "1")
	t.Setenv("FAKE_STEAM_MODE", mode)
	t.Setenv("FAKE_STEAM_STATE", filepath.Join(t.TempDir(), "state"))
	return &steamcmd.Runner{Path: exe, Retries: 2, Backoff: 50 * time.Millisecond}
}

func TestRunAppUpdateReportsProgress(t *testing.T) {
	r := fakeRunner(t, "ok")
	dir := filepath.Join(t.TempDir(), "server")
	var progress []float64
	res, err := r.Run(context.Background(), steamcmd.AppUpdateArgs(dir, "223350", "dono_dayz", true), func(l steamcmd.Line) {
		if l.Progress >= 0 {
			progress = append(progress, l.Progress)
		}
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Attempts)
	assert.Equal(t, []float64{0, 33.3, 66.6, 100}, progress, "linhas com \\r sao separadas")
	f, err := os.Open(filepath.Join(dir, "steamapps", "appmanifest_223350.acf"))
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	m, err := steamcmd.ParseAppManifest(f)
	require.NoError(t, err)
	assert.Equal(t, fakesteamcmd.BuildID, m.BuildID)
}

func TestTransientFailureIsRetried(t *testing.T) {
	r := fakeRunner(t, "transient_once")
	res, err := r.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Attempts)
}

func TestPermanentFailures(t *testing.T) {
	for mode, code := range map[string]string{"nosub": steamcmd.FailNoSubscribe, "guard": steamcmd.FailSteamGuard} {
		r := fakeRunner(t, mode)
		start := time.Now()
		res, err := r.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
		var se *steamcmd.Error
		require.True(t, errors.As(err, &se), mode)
		assert.Equal(t, code, se.Code, mode)
		assert.False(t, se.Transient)
		assert.Equal(t, 1, res.Attempts, "falha permanente nao e repetida")
		assert.Less(t, time.Since(start), 20*time.Second, "o pedido de Steam Guard nao trava a fila")
	}
}

func TestAppInfo(t *testing.T) {
	r := fakeRunner(t, "ok")
	res, err := r.Run(context.Background(), steamcmd.AppInfoArgs("223350", ""), nil)
	require.NoError(t, err)
	b, err := steamcmd.BuildIDFromAppInfo(res.Output, "223350", "public")
	require.NoError(t, err)
	assert.Equal(t, fakesteamcmd.BuildID, b)
}

func TestContextCancel(t *testing.T) {
	r := fakeRunner(t, "guard")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := r.Run(ctx, steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.Error(t, err)
}

// Validacao real (spec 15.6): o DayZ Server nao baixa com login anonimo.
func TestAppUpdateNeedsAccount(t *testing.T) {
	r := fakeRunner(t, "ok")
	_, err := r.Run(context.Background(), []string{"+force_install_dir", t.TempDir(), "+login", "anonymous", "+app_update", "223350", "+quit"}, nil)
	var se *steamcmd.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, steamcmd.FailNoSubscribe, se.Code, "anonimo no 223350 e No subscription, como na Steam real")

	args := steamcmd.AppUpdateArgs(`C:\x\server`, "223350", "dono_dayz", true)
	assert.Equal(t, []string{"+force_install_dir", `C:\x\server`, "+login", "dono_dayz", "+app_update", "223350", "validate", "+quit"}, args)
	assert.Equal(t, "anonymous", steamcmd.AppInfoArgs("223350", "")[1], "app_info sem conta configurada continua anonimo")
	assert.Equal(t, "dono_dayz", steamcmd.AppInfoArgs("223350", "dono_dayz")[1])
}

func TestDynamicRetriesFuncAndRace(t *testing.T) {
	r := fakeRunner(t, "transient_once")
	r.Retries = 0
	var dynamicRetries atomic.Int64
	dynamicRetries.Store(0)
	r.RetriesFunc = func() int { return int(dynamicRetries.Load()) }

	// Com 0 retentativas, a falha transitoria inicial encerra na 1a tentativa.
	res, err := r.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.Error(t, err)
	assert.Equal(t, 1, res.Attempts)

	// Atualiza dinamicamente para 2 retentativas sem recriar o Runner (resetando estado do fake).
	t.Setenv("FAKE_STEAM_STATE", filepath.Join(t.TempDir(), "state2"))
	dynamicRetries.Store(2)
	res, err = r.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Attempts)

	// Leitura dinamica concorrente sob -race: alterando retries enquanto Run executa.
	t.Setenv("FAKE_STEAM_MODE", "ok")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 200 {
			dynamicRetries.Store(int64(i % 11))
		}
	}()
	go func() {
		defer wg.Done()
		for range 4 {
			_, rerr := r.Run(context.Background(), steamcmd.AppInfoArgs("223350", ""), nil)
			assert.NoError(t, rerr)
		}
	}()
	wg.Wait()
}

func TestWorkshopDownloadBatchArgsAndPartialFailure(t *testing.T) {
	args := steamcmd.WorkshopDownloadBatchArgs(`C:\depot\cache`, "dono_dayz", []string{"100", "200", "300"})
	assert.Equal(t, []string{
		"+force_install_dir", `C:\depot\cache`,
		"+login", "dono_dayz",
		"+workshop_download_item", "221100", "100", "validate",
		"+workshop_download_item", "221100", "200", "validate",
		"+workshop_download_item", "221100", "300", "validate",
		"+quit",
	}, args)

	r := fakeRunner(t, "ok")
	broker := steamcmd.NewStreamBroker()
	r.SetStream(broker)
	t.Setenv("FAKE_WS_FAIL_IDS", "200")

	cache := filepath.Join(t.TempDir(), "cache")
	jobByMod := map[string]string{"100": "J1", "200": "J2", "300": "J3"}
	prog := map[string][]float64{}
	runCtx := steamcmd.WithRunMeta(context.Background(), steamcmd.RunMeta{JobID: "J1", Operation: "download_mod_batch"})

	res, err := r.RunWorkshopBatch(runCtx, steamcmd.WorkshopDownloadBatchArgs(cache, "dono_dayz", []string{"100", "200", "300"}), jobByMod, func(id string, pct float64) {
		prog[id] = append(prog[id], pct)
	})
	require.NoError(t, err)
	assert.Nil(t, res.Fatal)
	assert.True(t, res.Succeeded["100"])
	assert.False(t, res.Succeeded["200"])
	assert.True(t, res.Succeeded["300"])
	require.Contains(t, res.ItemErrors, "200")
	assert.Equal(t, steamcmd.FailDownload, res.ItemErrors["200"].Code)
	assert.NotEmpty(t, prog["100"])
	assert.NotEmpty(t, prog["300"])

	// Verifica roteamento de JobID e sanitizacao no StreamBroker.
	evs := broker.Snapshot()
	require.NotEmpty(t, evs)
	assert.Equal(t, steamcmd.KindCmd, evs[0].Kind)
	assert.Contains(t, evs[0].Text, "+workshop_download_item 221100 100 validate")
	seenJobs := map[string]bool{}
	for _, ev := range evs {
		if ev.Kind == steamcmd.KindStdout && ev.JobID != "" {
			seenJobs[ev.JobID] = true
		}
	}
	assert.True(t, seenJobs["J1"])
	assert.True(t, seenJobs["J2"])
	assert.True(t, seenJobs["J3"])
}

func TestRunWorkshopBatchFatalSteamGuard(t *testing.T) {
	r := fakeRunner(t, "guard")
	cache := filepath.Join(t.TempDir(), "cache")
	start := time.Now()
	res, err := r.RunWorkshopBatch(context.Background(), steamcmd.WorkshopDownloadBatchArgs(cache, "dono_dayz", []string{"100", "200"}), map[string]string{"100": "J1", "200": "J2"}, nil)
	require.Error(t, err)
	require.NotNil(t, res.Fatal)
	assert.Equal(t, steamcmd.FailSteamGuard, res.Fatal.Code)
	assert.False(t, res.Fatal.Transient)
	assert.Less(t, time.Since(start), 20*time.Second, "prompt de Steam Guard nao trava o lote")
}

func TestC10InactivityWatchdogKillsHungSteamCMD(t *testing.T) {
	r := fakeRunner(t, "hang")
	r.IdleTimeout = 250 * time.Millisecond
	r.Retries = 0
	start := time.Now()
	_, err := r.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.Error(t, err)
	var se *steamcmd.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, steamcmd.FailTimeout, se.Code)
	assert.Contains(t, se.Line, "watchdog de inatividade")
	assert.Less(t, time.Since(start), 5*time.Second, "watchdog deve destravar o SteamCMD congelado rapidamente")
}

func TestRunFiltersORDEnvVarsAndPreservesSystemVars(t *testing.T) {
	r := fakeRunner(t, "ok")
	envFile := filepath.Join(t.TempDir(), "steamcmd_env.txt")
	t.Setenv("FAKE_STEAM_ENV_FILE", envFile)
	t.Setenv("ORD_JWT_SECRET", "steamcmd-jwt-nao-herdar")
	t.Setenv("ORD_MASTER_KEY", "steamcmd-master-nao-herdar")
	t.Setenv("ord_cli_api_key", "ord_sk_nao_herdar")

	_, err := r.Run(context.Background(), steamcmd.AppInfoArgs("223350", ""), nil)
	require.NoError(t, err)

	raw, err := os.ReadFile(envFile)
	require.NoError(t, err)
	envText := string(raw)
	assert.NotContains(t, envText, "ORD_JWT_SECRET")
	assert.NotContains(t, envText, "steamcmd-jwt-nao-herdar")
	assert.NotContains(t, envText, "ORD_MASTER_KEY")
	assert.NotContains(t, strings.ToLower(envText), "ord_cli_api_key=")
	assert.Contains(t, strings.ToUpper(envText), "PATH=")
}

func TestRunLoginSendsPasswordAndGuardViaStdinNotArgv(t *testing.T) {
	r := fakeRunner(t, "ok")
	broker := steamcmd.NewStreamBroker()
	r.SetStream(broker)

	argsFile := filepath.Join(t.TempDir(), "steamcmd_args.txt")
	t.Setenv("FAKE_STEAM_ARGS_FILE", argsFile)
	t.Setenv("FAKE_STEAM_CACHED_MSG", "1")

	const secretPW = "MinhaSenhaUltraSecreta!2026"
	var seenLines []string
	res, err := r.RunLogin(context.Background(), "dono_dayz", secretPW, "", func(l steamcmd.Line) {
		seenLines = append(seenLines, l.Text)
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Attempts)
	assert.Empty(t, broker.Snapshot(), "RunLogin deve permanecer totalmente silencioso no StreamBroker")

	rawArgs, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, "+login\ndono_dayz\n+quit", strings.TrimSpace(string(rawArgs)), "senha nunca pode ir na linha de comando")
	assert.NotContains(t, string(rawArgs), secretPW)
	assert.NotContains(t, strings.Join(seenLines, "\n"), secretPW)

	// Senha incorreta via stdin retorna FailLogin sem vazar senha no erro nem no StreamBroker.
	_, err = r.RunLogin(context.Background(), "dono_dayz", "errada", "", nil)
	var se *steamcmd.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, steamcmd.FailLogin, se.Code)
	assert.NotContains(t, err.Error(), "errada")
	assert.Empty(t, broker.Snapshot())

	// Steam Guard via stdin: sem codigo retorna FailSteamGuard; com "12345" autentica sem colocar codigo em argv.
	t.Setenv("FAKE_STEAM_MODE", "needguard")
	_, err = r.RunLogin(context.Background(), "dono_dayz", secretPW, "", nil)
	require.ErrorAs(t, err, &se)
	assert.Equal(t, steamcmd.FailSteamGuard, se.Code)

	_, err = r.RunLogin(context.Background(), "dono_dayz", secretPW, "12345", nil)
	require.NoError(t, err)
	rawArgs, err = os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.NotContains(t, string(rawArgs), secretPW)
	assert.NotContains(t, string(rawArgs), "12345")
	assert.Empty(t, broker.Snapshot())

	// Rejeita quebra de linha na senha para evitar injecao de comandos no stdin.
	_, err = r.RunLogin(context.Background(), "dono_dayz", "abc\n+quit", "", nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "abc")
}
