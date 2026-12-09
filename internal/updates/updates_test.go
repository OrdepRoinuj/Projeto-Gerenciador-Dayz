package updates_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakesteamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

func TestMain(m *testing.M) {
	if fakesteamcmd.Enabled() {
		fakesteamcmd.Main()
	}
	os.Exit(m.Run())
}

func TestDue(t *testing.T) {
	first := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	client := updates.Pending{Mods: []string{"1"}, ClientMods: true}
	server := updates.Pending{Mods: []string{"2"}} // so servermod

	due, ok := updates.Due("immediate", "0 4 * * *", client, first, 30*time.Minute)
	assert.True(t, ok)
	assert.Equal(t, first, due)

	_, ok = updates.Due("manual", "0 4 * * *", client, first, 30*time.Minute)
	assert.False(t, ok, "manual nunca aplica sozinho")

	due, _ = updates.Due("scheduled", "0 4 * * *", client, first, 30*time.Minute)
	assert.Equal(t, first.Add(30*time.Minute), due, "mod de cliente: no maximo ORD_CLIENT_UPDATE_MAX_DELAY")

	due, _ = updates.Due("scheduled", "0 4 * * *", server, first, 30*time.Minute)
	assert.Equal(t, time.Date(2026, 11, 26, 4, 0, 0, 0, time.Local), due, "servermod espera a janela")

	due, _ = updates.Due("scheduled", "15 10 * * *", client, first, 30*time.Minute)
	assert.Equal(t, first.Add(15*time.Minute), due, "a janela vem antes do prazo maximo")

	due, _ = updates.Due("scheduled", "", server, first, 30*time.Minute)
	assert.Equal(t, first.Add(30*time.Minute), due, "sem restart_cron usa o prazo maximo")

	_, ok = updates.Due("immediate", "", updates.Pending{}, first, time.Minute)
	assert.False(t, ok)
}

type fakeRestarter struct {
	mu     sync.Mutex
	calls  []supervisor.RestartOptions
	booted int
}

func (f *fakeRestarter) Restart(ctx context.Context, _ string, opt supervisor.RestartOptions) error {
	f.mu.Lock()
	f.calls = append(f.calls, opt)
	f.mu.Unlock()
	if opt.BeforeStart != nil {
		if err := opt.BeforeStart(ctx); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.booted++
	f.mu.Unlock()
	return nil
}

func (f *fakeRestarter) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
func (f *fakeRestarter) bootCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.booted
}

type fakeDownloader struct{ ids []string }

func (f *fakeDownloader) EnqueueDownload(_ context.Context, id, _ string) (string, error) {
	f.ids = append(f.ids, id)
	return "job-" + id, nil
}

type fakeDeployer struct {
	st    *store.Store
	calls int
}

func (f *fakeDeployer) Redeploy(ctx context.Context, id, _ string) (string, error) {
	f.calls++
	jid := jobs.NewID()
	_, err := f.st.W.InsertJob(ctx, dbq.InsertJobParams{ID: jid, Queue: "steamcmd", InstanceID: &id, JobType: "update_server",
		Priority: 1, PayloadJson: "{}", RequestedBy: "system", CreatedAt: 1})
	if err != nil {
		return "", err
	}
	done := int64(2)
	_ = f.st.W.FinishJob(ctx, dbq.FinishJobParams{Status: "completed", FinishedAt: &done, ID: jid})
	return jid, nil
}

type env struct {
	st    *store.Store
	svc   *updates.Service
	sup   *fakeRestarter
	dl    *fakeDownloader
	dep   *fakeDeployer
	clock *time.Time
}

func setup(t *testing.T, apiTime int64) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "i1", Name: "i1", RootPath: `C:\x\i1`,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: 0, GamePort: 2302,
		QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	_, err = st.Write.Exec(`UPDATE instances SET status='running', desired_state='running', server_build_id='100' WHERE id='i1'`)
	require.NoError(t, err)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		var out []map[string]any
		for i := 0; ; i++ {
			id := r.PostForm.Get(fmt.Sprintf("publishedfileids[%d]", i))
			if id == "" {
				break
			}
			if id == "999" {
				out = append(out, map[string]any{"publishedfileid": id, "result": 9})
				continue
			}
			out = append(out, map[string]any{"publishedfileid": id, "result": 1, "title": "m", "time_updated": apiTime, "consumer_app_id": 221100})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"result": 1, "publishedfiledetails": out}})
	}))
	t.Cleanup(api.Close)

	exe, _ := os.Executable()
	t.Setenv("ORD_FAKE_STEAMCMD", "1")
	t.Setenv("ORD_FAKE_STEAM_MODE", "ok")
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	e := &env{st: st, sup: &fakeRestarter{}, dl: &fakeDownloader{}, dep: &fakeDeployer{st: st}, clock: &now}
	e.svc = &updates.Service{Cfg: &config.Config{ClientUpdateMaxDelay: 30 * time.Minute}, Store: st, Sup: e.sup, Mods: e.dl,
		Prov: e.dep, Queue: jobs.New(st, nil), Runner: &steamcmd.Runner{Path: exe}, Workshop: &workshop.Client{HTTP: api.Client(), BaseURL: api.URL},
		Now: func() time.Time { return *e.clock }, Players: func(context.Context, dbq.Instance) (int, error) { return 0, nil }}
	return e
}

func (e *env) addMod(t *testing.T, id, typ, active string, versions ...string) {
	t.Helper()
	_, err := e.st.Write.Exec(`INSERT OR IGNORE INTO mods (workshop_id, name, source) VALUES (?, ?, 'steam')`, id, "m"+id)
	require.NoError(t, err)
	for i, v := range versions {
		_, err := e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES (?, ?, ?, 1, 'h', ?)`,
			id, v, `C:\depot\`+id+`\`+v, i+1)
		require.NoError(t, err)
	}
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('i1', ?, ?, (SELECT COUNT(*)+1 FROM instance_mods), 0, ?)`,
		id, typ, active)
	require.NoError(t, err)
}

func (e *env) advance(d time.Duration) { *e.clock = e.clock.Add(d) }

func TestCheckModsEnqueuesNewVersionsAndFlagsRemoved(t *testing.T) {
	e := setup(t, 1732400000)
	e.addMod(t, "111", "mod", "1731004800", "1731004800")
	e.addMod(t, "222", "mod", "1732400000", "1732400000") // ja atualizado
	e.addMod(t, "999", "mod", "1", "1")                   // removido do Workshop
	require.NoError(t, e.svc.CheckMods(context.Background()))
	assert.Equal(t, []string{"111"}, e.dl.ids)
	m, _ := e.st.R.GetMod(context.Background(), "999")
	assert.Equal(t, "removed", m.RemoteStatus)
	m, _ = e.st.R.GetMod(context.Background(), "111")
	assert.EqualValues(t, 1732400000000, m.RemoteUpdatedAt)
}

func TestImmediateRolloutRestartsWithWarnings(t *testing.T) {
	e := setup(t, 0)
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='immediate' WHERE id='i1'`)
	e.addMod(t, "111", "mod", "1", "1", "2")
	e.svc.Tick(context.Background())
	e.svc.Wait()
	require.Equal(t, 1, e.sup.count())
	assert.Equal(t, []int{10, 5, 1}, e.sup.calls[0].WarnMins, "shutdown_warn_mins_json da instancia")
	assert.Equal(t, "atualizacao", e.sup.calls[0].Reason)
	assert.Zero(t, e.dep.calls, "sem update de servidor")

	rows, _ := e.st.R.ListRecentJobs(context.Background(), dbq.ListRecentJobsParams{Queue: "instance", Limit: 5})
	require.Len(t, rows, 1)
	assert.Equal(t, "apply_update", rows[0].JobType)
	assert.Equal(t, "completed", rows[0].Status)
}

func TestScheduledClientModWaitsMaxDelay(t *testing.T) {
	e := setup(t, 0)
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='scheduled', restart_cron='0 4 * * *' WHERE id='i1'`)
	e.addMod(t, "111", "mod", "1", "1", "2")
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Zero(t, e.sup.count(), "ainda dentro do prazo")
	e.advance(31 * time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Equal(t, 1, e.sup.count(), "aplicado ao fim de ORD_CLIENT_UPDATE_MAX_DELAY")
}

func TestServerUpdateRunsWithInstanceStopped(t *testing.T) {
	e := setup(t, 0)
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='immediate', auto_update_server=1 WHERE id='i1'`)
	require.NoError(t, e.svc.CheckServer(context.Background()))
	p, err := e.svc.PendingFor(context.Background(), mustInst(t, e))
	require.NoError(t, err)
	assert.True(t, p.Server, "buildid publicado (%s) difere do instalado (100)", fakesteamcmd.BuildID)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	require.Equal(t, 1, e.sup.count())
	assert.Equal(t, 1, e.dep.calls, "app_update roda no BeforeStart, com a instancia parada")
}

func mustInst(t *testing.T, e *env) dbq.Instance {
	i, err := e.st.R.GetInstance(context.Background(), "i1")
	require.NoError(t, err)
	return i
}

func TestScheduledRestartDefersWhilePlayersOnline(t *testing.T) {
	e := setup(t, 0)
	_, _ = e.st.Write.Exec(`UPDATE instances SET restart_cron='0 */6 * * *', restart_when_empty=1, restart_max_defer_min=60 WHERE id='i1'`)
	players := 3
	e.svc.Players = func(context.Context, dbq.Instance) (int, error) { return players, nil }

	e.svc.Tick(context.Background()) // registra a proxima janela (12:00)
	e.advance(2*time.Hour + time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Zero(t, e.sup.count(), "adiado com jogadores")
	e.advance(30 * time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Zero(t, e.sup.count(), "ainda dentro de restart_max_defer_min")
	e.advance(31 * time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	require.Equal(t, 1, e.sup.count(), "esgotado o limite, reinicia mesmo com jogadores")
	assert.Equal(t, "reinicio agendado", e.sup.calls[0].Reason)

	// proxima janela (18:00), servidor vazio: reinicia na hora
	players = 0
	e.advance(5*time.Hour + 30*time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Equal(t, 2, e.sup.count())
}

func TestManualModeNeverApplies(t *testing.T) {
	e := setup(t, 0)
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='manual', restart_cron=NULL WHERE id='i1'`)
	e.addMod(t, "111", "mod", "1", "1", "2")
	e.svc.Tick(context.Background())
	e.advance(24 * time.Hour)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Zero(t, e.sup.count())
}

type fakeBackuper struct{ kinds []string }

func (f *fakeBackuper) CreateLocked(_ context.Context, _, kind, _, _ string) (backup.Backup, error) {
	f.kinds = append(f.kinds, kind)
	return backup.Backup{Kind: kind}, nil
}

func TestPreUpdateBackup(t *testing.T) {
	e := setup(t, 0)
	fb := &fakeBackuper{}
	e.svc.Backups = fb
	_, _ = e.st.Write.Exec(`UPDATE instances SET update_mode='immediate' WHERE id='i1'`) // backup_before_upd = 1 por padrao
	e.addMod(t, "111", "mod", "1", "1", "2")
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Equal(t, []string{backup.KindPreUpdate}, fb.kinds, "snapshot pre_update dentro do restart (instancia parada)")

	// restart agendado sem atualizacao nao faz backup
	fb.kinds = nil
	_, _ = e.st.Write.Exec(`DELETE FROM instance_mods`)
	_, _ = e.st.Write.Exec(`UPDATE instances SET restart_cron='* * * * *' WHERE id='i1'`)
	e.svc.Tick(context.Background())
	e.advance(2 * time.Minute)
	e.svc.Tick(context.Background())
	e.svc.Wait()
	assert.Empty(t, fb.kinds)
}

func TestDynamicClientUpdateMaxDelayPauseAndRace(t *testing.T) {
	e := setup(t, 0)
	ctx := context.Background()
	pol := store.NewOperationalPolicies(e.st, e.svc.Cfg)
	require.NoError(t, pol.Load(ctx))
	e.svc.Policies = pol

	_, err := e.st.Write.Exec(`UPDATE instances SET update_mode='scheduled', restart_cron='0 4 * * *' WHERE id='i1'`)
	require.NoError(t, err)
	e.addMod(t, "111", "mod", "1", "1", "2")

	// Primeiro tick registra firstSeen; com padrao de 30m, 5m depois ainda nao aplica.
	e.svc.Tick(ctx)
	e.advance(5 * time.Minute)
	e.svc.Tick(ctx)
	e.svc.Wait()
	assert.Zero(t, e.sup.count(), "com 30m padrao ainda nao venceu o prazo")

	// Pausa o subsistema updates: atualizar politica NAO pode ignorar a pausa em Run.
	e.svc.SetPaused(true)
	shortDelay := int64(60)
	_, _, err = pol.Update(ctx, store.OperationalPoliciesPatch{ClientUpdateMaxDelaySec: &shortDelay}, "owner")
	require.NoError(t, err)

	rctx, cancel := context.WithCancel(ctx)
	e.svc.TickEvery = 15 * time.Millisecond
	e.svc.InitialModDelay = time.Hour
	e.svc.InitialServerDelay = time.Hour
	done := make(chan struct{})
	go func() {
		e.svc.Run(rctx)
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	assert.Zero(t, e.sup.count(), "atualizar politica nao deve ignorar subsistema updates pausado")

	// Ao retomar, o novo prazo dinamico (60s < 5m ja decorridos) aplica imediatamente no proximo Tick.
	e.svc.SetPaused(false)
	e.svc.Tick(ctx)
	e.svc.Wait()
	assert.Equal(t, 1, e.sup.count(), "novo client_update_max_delay_sec=60s aplicado a quente")

	// Concorrencia sob -race: leituras de Tick simultaneas a Update/Reset da politica.
	_, err = e.st.Write.Exec(`UPDATE instances SET update_mode='manual', restart_cron=NULL WHERE id='i1'`)
	require.NoError(t, err)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 25 {
			d := int64(60 + (i%5)*60)
			_, _, uerr := pol.Update(ctx, store.OperationalPoliciesPatch{ClientUpdateMaxDelaySec: &d}, "owner")
			assert.NoError(t, uerr)
			if i%5 == 0 {
				_, _, rerr := pol.Reset(ctx, store.PolicyClientUpdateMaxDelaySec)
				assert.NoError(t, rerr)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 25 {
			e.svc.Tick(ctx)
		}
	}()
	wg.Wait()
	e.svc.Wait()
}

func TestC10ApplyUpdateRefusedWhenQueuePaused(t *testing.T) {
	e := setup(t, 0)
	ctx := context.Background()
	q := jobs.New(e.st, nil)
	q.SetPaused(true)
	e.svc.Queue = q

	_, err := e.st.Write.Exec(`UPDATE instances SET update_mode='immediate', auto_update_server=1, server_build_id='100' WHERE id='i1'`)
	require.NoError(t, err)
	e.svc.SetBuild(223350, "200")

	e.svc.Tick(ctx)
	e.svc.Wait()
	assert.Zero(t, e.sup.count(), "C10: apply_update de servidor deve ser recusado antes de parar a instancia quando Queue.Paused()==true")

	// Ao despausar a fila, o proximo Tick dispara o apply_update normalmente.
	q.SetPaused(false)
	e.svc.Tick(ctx)
	e.svc.Wait()
	assert.Equal(t, 1, e.sup.count(), "apos retomar a fila, apply_update e executado")
}

type queueDeployer struct {
	q *jobs.Queue
}

func (d *queueDeployer) Redeploy(ctx context.Context, id, by string) (string, error) {
	return d.q.Add(ctx, jobs.Enqueue{JobType: "deploy", InstanceID: id, Urgent: true, RequestedBy: by})
}

func TestC10ApplyUpdateTimeoutCancelsJobBootsCurrentAndAlerts(t *testing.T) {
	e := setup(t, 0)
	ctx := context.Background()
	q := jobs.New(e.st, nil)
	started := make(chan string, 1)
	cancelled := make(chan struct{}, 1)
	q.Register("deploy", func(jctx context.Context, job dbq.Job, _ func(int)) error {
		select {
		case started <- job.ID:
		default:
		}
		<-jctx.Done()
		select {
		case cancelled <- struct{}{}:
		default:
		}
		return jctx.Err()
	})
	qctx, stopQ := context.WithCancel(ctx)
	qdone := make(chan struct{})
	go func() { q.Run(qctx); close(qdone) }()
	t.Cleanup(func() { stopQ(); <-qdone })

	var evMu sync.Mutex
	var events []string
	e.svc.Queue = q
	e.svc.Prov = &queueDeployer{q: q}
	e.svc.ServerUpdateTimeout = 200 * time.Millisecond
	e.svc.OnEvent = func(id, action string, _ map[string]any) {
		evMu.Lock()
		events = append(events, id+":"+action)
		evMu.Unlock()
	}

	_, err := e.st.Write.Exec(`UPDATE instances SET update_mode='immediate', auto_update_server=1, server_build_id='100' WHERE id='i1'`)
	require.NoError(t, err)
	e.svc.SetBuild(223350, "200")

	e.svc.Tick(ctx)
	var deployJobID string
	select {
	case deployJobID = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job deploy nao iniciou")
	}
	e.svc.Wait()

	// 1. Job de deploy foi cancelado pelo timeout.
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("job deploy nao recebeu cancelamento no timeout")
	}
	require.Eventually(t, func() bool {
		j, err := e.st.R.GetJob(ctx, deployJobID)
		return err == nil && j.Status == jobs.StatusCancelled
	}, 3*time.Second, 25*time.Millisecond, "job deploy deve ficar cancelled no banco")

	// 2. A instancia voltou a subir com os binarios atuais (BeforeStart retornou nil no timeout).
	assert.Equal(t, 1, e.sup.count())
	assert.Equal(t, 1, e.sup.bootCount(), "C10: instancia deve subir novamente com os binarios atuais apos update_timeout")

	// 3. Alerta update_timeout foi disparado.
	evMu.Lock()
	gotEvents := append([]string(nil), events...)
	evMu.Unlock()
	assert.Contains(t, gotEvents, "i1:update_timeout")
}
