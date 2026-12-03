package updates_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

type recordingDownloader struct {
	mu      sync.Mutex
	calls   []downloadCall
	err     error
	started chan struct{}
	release chan struct{}
}

type downloadCall struct {
	id          string
	requestedBy string
}

func (d *recordingDownloader) EnqueueDownload(_ context.Context, id, requestedBy string) (string, error) {
	if d.started != nil {
		select {
		case d.started <- struct{}{}:
		default:
		}
	}
	if d.release != nil {
		<-d.release
	}
	d.mu.Lock()
	d.calls = append(d.calls, downloadCall{id: id, requestedBy: requestedBy})
	err := d.err
	d.mu.Unlock()
	if err != nil {
		return "", err
	}
	return "job-" + id, nil
}

func (d *recordingDownloader) snapshot() []downloadCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]downloadCall, len(d.calls))
	copy(out, d.calls)
	return out
}

func TestScheduleFallbackAndPersistence(t *testing.T) {
	ctx := context.Background()
	e := setup(t, 0)
	e.svc.Cfg.ModCheckInterval = 12 * time.Minute
	e.svc.Cfg.ServerCheckInterval = 45 * time.Minute
	aud := audit.New(e.st)
	e.svc.Audit = aud

	// Sem override no banco, usa os valores da Config.
	st := e.svc.ScheduleStatus(ctx)
	assert.EqualValues(t, 720, st.ModCheckIntervalSec)
	assert.EqualValues(t, 2700, st.ServerCheckIntervalSec)
	assert.Empty(t, st.UpdatedBy)
	assert.Nil(t, st.UpdatedAt)

	// Validacao de limites (60 s .. 86400 s em segundos inteiros).
	for _, tc := range []struct {
		mod time.Duration
		srv time.Duration
	}{
		{59 * time.Second, 5 * time.Minute},
		{5 * time.Minute, 59 * time.Second},
		{24*time.Hour + time.Second, 5 * time.Minute},
		{5 * time.Minute, 24*time.Hour + time.Second},
		{60*time.Second + 500*time.Millisecond, 5 * time.Minute},
		{0, 5 * time.Minute},
		{-time.Minute, 5 * time.Minute},
	} {
		_, err := e.svc.UpdateSchedule(ctx, tc.mod, tc.srv, "admin_pedro")
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Atualizacao valida persiste em daemon_settings e audita.
	updated, err := e.svc.UpdateSchedule(ctx, 5*time.Minute, 20*time.Minute, "admin_pedro")
	require.NoError(t, err)
	assert.EqualValues(t, 300, updated.ModCheckIntervalSec)
	assert.EqualValues(t, 1200, updated.ServerCheckIntervalSec)
	assert.Equal(t, "admin_pedro", updated.UpdatedBy)
	require.NotNil(t, updated.UpdatedAt)
	assert.Zero(t, e.sup.count(), "ADR-03: alterar frequencia nunca reinicia instancias")

	// Simula novo boot do daemon com outra instancia de Service lendo o mesmo banco.
	svc2 := &updates.Service{
		Cfg: &config.Config{
			ModCheckInterval:    15 * time.Minute,
			ServerCheckInterval: 30 * time.Minute,
		},
		Store: e.st,
	}
	st2 := svc2.ScheduleStatus(ctx)
	assert.EqualValues(t, 300, st2.ModCheckIntervalSec)
	assert.EqualValues(t, 1200, st2.ServerCheckIntervalSec)
	assert.Equal(t, "admin_pedro", st2.UpdatedBy)
	require.NotNil(t, st2.UpdatedAt)

	// Limites exatos (60 s e 86400 s) sao aceitos.
	bound, err := e.svc.UpdateSchedule(ctx, updates.MinCheckInterval, updates.MaxCheckInterval, "owner")
	require.NoError(t, err)
	assert.EqualValues(t, 60, bound.ModCheckIntervalSec)
	assert.EqualValues(t, 86400, bound.ServerCheckIntervalSec)

	// Cadeia de auditoria integra e eventos gravados.
	n, err := audit.Verify(ctx, e.st)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	rows, err := e.st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "updates.schedule_update", Lim: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "admin_pedro", rows[1].ActorID)
	assert.Contains(t, rows[1].MetadataJson, `"mod_check_interval_sec":300`)
	assert.Contains(t, rows[1].MetadataJson, `"prev_mod_check_interval_sec":720`)
}

func TestUpdateScheduleHotReconfigResetsRunningTimers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := setup(t, 1732400000)
	dl := &recordingDownloader{}
	e.svc.Mods = dl
	e.svc.Now = time.Now
	e.svc.Cfg.ModCheckInterval = 15 * time.Minute
	e.svc.Cfg.ServerCheckInterval = 30 * time.Minute
	e.svc.TickEvery = 500 * time.Millisecond
	// Timers iniciais curtos; a reconfiguracao a quente vai empurra-los para 10 m / 20 m antes de dispararem.
	e.svc.InitialModDelay = 120 * time.Millisecond
	e.svc.InitialServerDelay = 120 * time.Millisecond
	e.addMod(t, "111", "mod", "1", "1")

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.svc.Run(ctx)
	}()

	// Aguarda Run inicializar next_mod_check_at.
	require.Eventually(t, func() bool {
		return e.svc.ScheduleStatus(ctx).NextModCheckAt != nil
	}, time.Second, 5*time.Millisecond)

	before := time.Now()
	st, err := e.svc.UpdateSchedule(ctx, 10*time.Minute, 20*time.Minute, "admin_hot")
	require.NoError(t, err)
	require.NotNil(t, st.NextModCheckAt)
	require.NotNil(t, st.NextServerCheckAt)
	assert.GreaterOrEqual(t, *st.NextModCheckAt, before.Add(9*time.Minute).UnixMilli())
	assert.GreaterOrEqual(t, *st.NextServerCheckAt, before.Add(19*time.Minute).UnixMilli())

	// Passa alem dos 120 ms iniciais: os timers foram resetados e nao devem disparar.
	time.Sleep(220 * time.Millisecond)
	assert.Empty(t, dl.snapshot(), "timer inicial deve ter sido resetado a quente via canal reconfig")
	assert.Zero(t, e.sup.count(), "ADR-03: nenhuma instancia reiniciada")

	cancel()
	<-done
}

func withInMemoryWorkshop(e *env, apiTime int64) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_ = r.ParseForm()
		var out []map[string]any
		for i := 0; ; i++ {
			id := r.PostForm.Get(fmt.Sprintf("publishedfileids[%d]", i))
			if id == "" {
				break
			}
			out = append(out, map[string]any{"publishedfileid": id, "result": 1, "title": "m", "time_updated": apiTime, "consumer_app_id": 221100})
		}
		body, _ := json.Marshal(map[string]any{"response": map[string]any{"result": 1, "publishedfiledetails": out}})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(body))),
		}, nil
	})}
	e.svc.Workshop = &workshop.Client{HTTP: client, BaseURL: "http://workshop.test"}
}

func TestForceCheckScopesActorPropagationAndAudit(t *testing.T) {
	ctx := context.Background()
	e := setup(t, 1732400000)
	withInMemoryWorkshop(e, 1732400000)
	stream := steamcmd.NewStreamBroker()
	e.svc.Runner.Stream = stream
	dl := &recordingDownloader{}
	e.svc.Mods = dl
	e.svc.Audit = audit.New(e.st)
	e.addMod(t, "111", "mod", "1731004800", "1731004800")

	// Escopo invalido -> ExitUsage.
	_, err := e.svc.ForceCheck(ctx, "invalid", "pedro")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Escopo vazio equivale a "all": verifica mods (propagando actor) e servidor.
	res, err := e.svc.ForceCheck(ctx, "", "pedro_admin")
	require.NoError(t, err)
	assert.Equal(t, updates.ScopeAll, res.Scope)
	assert.True(t, res.TriggeredMods)
	assert.True(t, res.TriggeredServer)
	assert.Equal(t, "pedro_admin", res.RequestedBy)

	e.svc.Wait()

	calls := dl.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, "111", calls[0].id)
	assert.Equal(t, "pedro_admin", calls[0].requestedBy, "ator manual deve ser propagado no EnqueueDownload")
	assert.Zero(t, e.sup.count(), "ADR-03: ForceCheck nunca reinicia instancias diretamente")

	st := e.svc.ScheduleStatus(ctx)
	assert.False(t, st.CheckingMods)
	assert.False(t, st.CheckingServer)
	require.NotNil(t, st.LastModCheckAt)
	require.NotNil(t, st.LastServerCheckAt)
	require.NotNil(t, st.LastModResult)
	assert.Equal(t, "ok", st.LastModResult.Status)
	assert.Equal(t, "pedro_admin", st.LastModResult.RequestedBy)
	assert.Equal(t, 1, st.LastModResult.Checked)
	assert.Equal(t, 1, st.LastModResult.Enqueued)
	require.NotNil(t, st.LastServerResult)
	assert.Equal(t, "ok", st.LastServerResult.Status)
	assert.Equal(t, "pedro_admin", st.LastServerResult.RequestedBy)
	assert.Equal(t, 1, st.LastServerResult.Checked)

	// Auditoria registrada e integra.
	n, err := audit.Verify(ctx, e.st)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	rows, err := e.st.R.ListAuditFiltered(ctx, dbq.ListAuditFilteredParams{Action: "updates.check_forced", Lim: 5})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "pedro_admin", rows[0].ActorID)
	assert.Equal(t, audit.ResultSuccess, rows[0].Result)

	// Eventos de force_check publicados no StreamBroker com operacao correta e sem segredos.
	snap := stream.Snapshot()
	require.NotEmpty(t, snap)
	hasCmd, hasStatus := false, false
	for _, ev := range snap {
		assert.Equal(t, "force_check", ev.Operation)
		if ev.Kind == steamcmd.KindCmd {
			hasCmd = true
		}
		if ev.Kind == steamcmd.KindStatus {
			hasStatus = true
		}
	}
	assert.True(t, hasCmd, "app_info_print deve publicar comando sanitizado no stream")
	assert.True(t, hasStatus, "verificacao forcada deve publicar eventos de status no stream")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestForceCheckSingleFlightConcurrency(t *testing.T) {
	ctx := context.Background()
	e := setup(t, 1732400000)

	// Transporte HTTP em memoria controlado por canais para travar a checagem de mods em voo.
	modStarted := make(chan struct{}, 1)
	modRelease := make(chan struct{})
	var modHits atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		modHits.Add(1)
		select {
		case modStarted <- struct{}{}:
		default:
		}
		select {
		case <-modRelease:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		_ = r.ParseForm()
		id := r.PostForm.Get("publishedfileids[0]")
		body, _ := json.Marshal(map[string]any{
			"response": map[string]any{
				"result": 1,
				"publishedfiledetails": []map[string]any{
					{"publishedfileid": id, "result": 1, "title": "m", "time_updated": 1732400000, "consumer_app_id": 221100},
				},
			},
		})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(body))),
		}, nil
	})}

	e.svc.Workshop = &workshop.Client{HTTP: client, BaseURL: "http://workshop.test"}
	e.svc.Audit = audit.New(e.st)
	e.addMod(t, "111", "mod", "1731004800", "1731004800")

	// Dispara mods (fica bloqueado no transporte HTTP).
	r1, err := e.svc.ForceCheck(ctx, updates.ScopeMods, "op1")
	require.NoError(t, err)
	assert.True(t, r1.TriggeredMods)
	assert.False(t, r1.TriggeredServer)
	select {
	case <-modStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando inicio da verificacao de mods")
	}

	assert.True(t, e.svc.ScheduleStatus(ctx).CheckingMods)

	// Disparo concorrente de "mods" falha com ErrCheckInProgress + ExitConflict.
	_, err = e.svc.ForceCheck(ctx, updates.ScopeMods, "op2")
	require.Error(t, err)
	assert.ErrorIs(t, err, updates.ErrCheckInProgress)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// Enquanto "mods" esta em andamento, "all" dispara apenas "server" sem duplicar "mods".
	r2, err := e.svc.ForceCheck(ctx, updates.ScopeAll, "op3")
	require.NoError(t, err)
	assert.False(t, r2.TriggeredMods)
	assert.True(t, r2.TriggeredServer)

	// Rajada concorrente no escopo "mods" enquanto ainda bloqueado: todas falham com conflito.
	var wg sync.WaitGroup
	var conflicts atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cerr := e.svc.ForceCheck(ctx, updates.ScopeMods, "burst")
			if errors.Is(cerr, updates.ErrCheckInProgress) && cli.Code(cerr) == cli.ExitConflict {
				conflicts.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 8, conflicts.Load())
	assert.EqualValues(t, 1, modHits.Load(), "apenas uma execucao de mods deve ocorrer em paralelo")

	close(modRelease)
	e.svc.Wait()
	assert.False(t, e.svc.ScheduleStatus(ctx).CheckingMods)

	// Depois que terminou, novo ForceCheck volta a ser aceito.
	r3, err := e.svc.ForceCheck(ctx, updates.ScopeMods, "op4")
	require.NoError(t, err)
	assert.True(t, r3.TriggeredMods)
	e.svc.Wait()
	assert.EqualValues(t, 2, modHits.Load())
}

func TestPausedSubsystemSuspendsPeriodicChecksButAllowsManualForceCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := setup(t, 1732400000)
	withInMemoryWorkshop(e, 1732400000)
	dl := &recordingDownloader{}
	e.svc.Mods = dl
	e.svc.Now = time.Now
	e.svc.TickEvery = 20 * time.Millisecond
	e.svc.InitialModDelay = 20 * time.Millisecond
	e.svc.InitialServerDelay = 20 * time.Millisecond
	e.svc.Cfg.ModCheckInterval = time.Minute
	e.svc.Cfg.ServerCheckInterval = time.Minute
	e.addMod(t, "111", "mod", "1", "1")
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='immediate' WHERE id='i1'`)

	e.svc.SetPaused(true)

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.svc.Run(ctx)
	}()

	time.Sleep(80 * time.Millisecond)
	assert.Empty(t, dl.snapshot(), "checagens periodicas devem permanecer suspensas com updates pausado")
	assert.Zero(t, e.sup.count(), "planejador de restart nao deve rodar com updates pausado")
	assert.True(t, e.svc.ScheduleStatus(ctx).Paused)

	// Verificacao forcada manual ainda pode ser solicitada, sem despausar nem reiniciar instancias.
	res, err := e.svc.ForceCheck(ctx, updates.ScopeMods, "manual_admin")
	require.NoError(t, err)
	assert.True(t, res.TriggeredMods)

	require.Eventually(t, func() bool {
		return len(dl.snapshot()) == 1
	}, time.Second, 5*time.Millisecond)
	assert.True(t, e.svc.Paused(), "ForceCheck nao despausa o subsistema updates")
	assert.Zero(t, e.sup.count(), "ADR-03: nenhuma instancia reiniciada")

	cancel()
	<-done
}

func TestCheckSummaryRedactsSensitiveErrors(t *testing.T) {
	ctx := context.Background()
	e := setup(t, 1732400000)
	withInMemoryWorkshop(e, 1732400000)
	dl := &recordingDownloader{err: errors.New("falha com password=supersecret token=abc123")}
	e.svc.Mods = dl
	e.addMod(t, "111", "mod", "1", "1")

	err := e.svc.CheckMods(ctx)
	require.Error(t, err)
	st := e.svc.ScheduleStatus(ctx)
	require.NotNil(t, st.LastModResult)
	assert.Equal(t, "error", st.LastModResult.Status)
	assert.NotContains(t, st.LastModResult.Error, "supersecret")
	assert.NotContains(t, st.LastModResult.Error, "abc123")

	// Simula falha classificada do SteamCMD (Steam Guard): apenas o codigo classificado entra no resumo.
	t.Setenv("ORD_FAKE_STEAM_MODE", "guard")
	e.svc.Runner = &steamcmd.Runner{Path: e.svc.Runner.Path}
	e.svc.Queue = jobs.New(e.st, nil)
	err = e.svc.CheckServer(ctx)
	require.Error(t, err)
	st = e.svc.ScheduleStatus(ctx)
	require.NotNil(t, st.LastServerResult)
	assert.Equal(t, "error", st.LastServerResult.Status)
	assert.Equal(t, fmt.Sprintf("steamcmd: %s", steamcmd.FailSteamGuard), st.LastServerResult.Error)
}
