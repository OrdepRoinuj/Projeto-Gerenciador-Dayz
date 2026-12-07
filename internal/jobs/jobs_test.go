package jobs_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func setup(t *testing.T) (*store.Store, *jobs.Queue) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	return st, jobs.New(st, nil)
}

func runQueue(t *testing.T, q *jobs.Queue) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitTerminal(t *testing.T, st *store.Store, id string) dbq.Job {
	t.Helper()
	var j dbq.Job
	require.Eventually(t, func() bool {
		var err error
		j, err = st.R.GetJob(context.Background(), id)
		return err == nil && jobs.Terminal(j.Status)
	}, 5*time.Second, 10*time.Millisecond)
	return j
}

func TestOrderOneAtATimeAndProgress(t *testing.T) {
	st, q := setup(t)
	var mu sync.Mutex
	var order []string
	running := 0
	maxRunning := 0
	gate := make(chan struct{})
	q.Register("download_mod", func(_ context.Context, j dbq.Job, progress func(int)) error {
		mu.Lock()
		running++
		maxRunning = max(maxRunning, running)
		order = append(order, j.PayloadJson)
		mu.Unlock()
		if j.PayloadJson == `"a"` {
			<-gate // segura o primeiro enquanto os outros entram na fila
		}
		progress(50)
		progress(100)
		mu.Lock()
		running--
		mu.Unlock()
		return nil
	})
	q.Register("update_server", func(_ context.Context, j dbq.Job, _ func(int)) error {
		mu.Lock()
		order = append(order, j.PayloadJson)
		mu.Unlock()
		return nil
	})
	ctx := context.Background()
	a, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: "a", RequestedBy: "system"})
	runQueue(t, q)
	require.Eventually(t, func() bool { j, _ := st.R.GetJob(ctx, a); return j.Status == jobs.StatusRunning }, 5*time.Second, 5*time.Millisecond)
	b, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: "b", RequestedBy: "system"})
	c, _ := q.Add(ctx, jobs.Enqueue{JobType: "update_server", Payload: "c", Urgent: true, RequestedBy: "system"})
	close(gate)

	for _, id := range []string{a, b, c} {
		j := waitTerminal(t, st, id)
		assert.Equal(t, jobs.StatusCompleted, j.Status)
	}
	assert.Equal(t, []string{`"a"`, `"c"`, `"b"`}, order, "urgente passa na frente, sem interromper o job em curso")
	assert.Equal(t, 1, maxRunning, "uma execucao por vez")
	j, _ := st.R.GetJob(ctx, b)
	require.NotNil(t, j.ProgressPct)
	assert.EqualValues(t, 100, *j.ProgressPct)
}

func TestFailuresAndSteamGuard(t *testing.T) {
	st, q := setup(t)
	q.Register("deploy", func(context.Context, dbq.Job, func(int)) error {
		return &steamcmd.Error{Code: steamcmd.FailSteamGuard, Line: "Steam Guard code:"}
	})
	q.Register("download_mod", func(context.Context, dbq.Job, func(int)) error { panic("boom") })
	runQueue(t, q)
	ctx := context.Background()
	d, _ := q.Add(ctx, jobs.Enqueue{JobType: "deploy", RequestedBy: "system"})
	p, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", RequestedBy: "system"})
	u, _ := q.Add(ctx, jobs.Enqueue{JobType: "update_server", RequestedBy: "system"}) // sem handler

	j := waitTerminal(t, st, d)
	assert.Equal(t, jobs.StatusFailed, j.Status)
	assert.Equal(t, "steam_guard_required", *j.ErrorMessage, "mensagem reconhecida pela CLI (spec §5.1)")
	j = waitTerminal(t, st, p)
	assert.Equal(t, jobs.StatusFailed, j.Status)
	assert.Contains(t, *j.ErrorMessage, "panico")
	j = waitTerminal(t, st, u)
	assert.Contains(t, *j.ErrorMessage, "nenhum handler")
}

func TestCancelOnlyQueued(t *testing.T) {
	st, q := setup(t)
	ctx := context.Background()
	id, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", RequestedBy: "system"})
	require.NoError(t, q.Cancel(ctx, id))
	j, _ := st.R.GetJob(ctx, id)
	assert.Equal(t, jobs.StatusCancelled, j.Status)

	err := q.Cancel(ctx, id)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	err = q.Cancel(ctx, "NAOEXISTE")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
}

func TestBatchGroupingPriorityOrderAndMaxBatch(t *testing.T) {
	st, q := setup(t)
	q.SetPaused(true)

	var mu sync.Mutex
	var trace []string

	q.Register("download_mod", func(_ context.Context, j dbq.Job, progress func(int)) error {
		mu.Lock()
		trace = append(trace, "one:"+j.PayloadJson)
		mu.Unlock()
		progress(100)
		return nil
	})
	q.RegisterBatch("download_mod", 2, func(_ context.Context, batch []jobs.BatchJob) error {
		ids := make([]string, 0, len(batch))
		for _, item := range batch {
			ids = append(ids, item.Job.PayloadJson)
			item.Progress(100)
			item.Finish(nil)
		}
		mu.Lock()
		trace = append(trace, "batch:"+joinCSV(ids))
		mu.Unlock()
		return nil
	})
	q.Register("deploy", func(_ context.Context, j dbq.Job, _ func(int)) error {
		mu.Lock()
		trace = append(trace, "deploy:"+j.PayloadJson)
		mu.Unlock()
		return nil
	})

	ctx := context.Background()
	a, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "1"}, RequestedBy: "system"})
	b, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "2"}, RequestedBy: "system"})
	c, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "3"}, RequestedBy: "system"})
	d, _ := q.Add(ctx, jobs.Enqueue{JobType: "deploy", Payload: "srv", RequestedBy: "system"})
	e, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "4"}, RequestedBy: "system"})
	f, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "5"}, RequestedBy: "system"})
	u1, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Urgent: true, Payload: map[string]string{"workshop_id": "10"}, RequestedBy: "system"})
	u2, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Urgent: true, Payload: map[string]string{"workshop_id": "11"}, RequestedBy: "system"})

	runQueue(t, q)
	q.SetPaused(false)

	for _, id := range []string{a, b, c, d, e, f, u1, u2} {
		j := waitTerminal(t, st, id)
		assert.Equal(t, jobs.StatusCompleted, j.Status)
	}

	assert.Equal(t, []string{
		`batch:{"workshop_id":"10"},{"workshop_id":"11"}`,
		`batch:{"workshop_id":"1"},{"workshop_id":"2"}`,
		`one:{"workshop_id":"3"}`,
		`deploy:"srv"`,
		`batch:{"workshop_id":"4"},{"workshop_id":"5"}`,
	}, trace, "agrupa por prioridade e tipo sem furar fila nem atravessar deploy")
}

func TestBatchDeduplicatesWorkshopIDAndReadsPromotedPayload(t *testing.T) {
	st, q := setup(t)
	q.SetPaused(true)

	var mu sync.Mutex
	var batches [][]string
	q.Register("download_mod", func(_ context.Context, j dbq.Job, _ func(int)) error {
		mu.Lock()
		batches = append(batches, []string{"one:" + j.PayloadJson})
		mu.Unlock()
		return nil
	})
	q.RegisterBatch("download_mod", 10, func(_ context.Context, batch []jobs.BatchJob) error {
		cur := make([]string, 0, len(batch))
		for _, it := range batch {
			cur = append(cur, it.Job.PayloadJson)
			it.Finish(nil)
		}
		mu.Lock()
		batches = append(batches, cur)
		mu.Unlock()
		return nil
	})

	ctx := context.Background()
	j1, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "100"}, RequestedBy: "system"})
	j2, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "100"}, RequestedBy: "system"})
	j3, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "200"}, RequestedBy: "system"})
	j4, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]any{"workshop_id": "300"}, RequestedBy: "system"})

	// Cancela j4 e promove j3 para repair antes de despausar.
	require.NoError(t, q.Cancel(ctx, j4))
	n, err := st.W.PromoteModDownloadToRepair(ctx, dbq.PromoteModDownloadToRepairParams{
		PayloadJson: `{"workshop_id":"200","repair":true}`,
		ID:          j3,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	runQueue(t, q)
	q.SetPaused(false)

	for _, id := range []string{j1, j2, j3} {
		assert.Equal(t, jobs.StatusCompleted, waitTerminal(t, st, id).Status)
	}
	j4row, err := st.R.GetJob(ctx, j4)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusCancelled, j4row.Status)

	// j1 nao pode entrar no mesmo lote que j2 (mesmo workshop_id), entao j1 roda unitario
	// e j2 + j3 rodam juntos com o payload promovido de j3.
	require.Len(t, batches, 2)
	assert.Equal(t, []string{`one:{"workshop_id":"100"}`}, batches[0])
	assert.Equal(t, []string{`{"workshop_id":"100"}`, `{"workshop_id":"200","repair":true}`}, batches[1])
}

func TestBatchEarlyFinishAndShutdownLeavesPendingRunning(t *testing.T) {
	st, q := setup(t)
	q.SetPaused(true)

	firstDone := make(chan struct{})
	q.RegisterBatch("download_mod", 10, func(ctx context.Context, batch []jobs.BatchJob) error {
		require.Len(t, batch, 2)
		batch[0].Progress(100)
		batch[0].Finish(nil)
		close(firstDone)
		<-ctx.Done()
		return ctx.Err()
	})

	ctx := context.Background()
	j1, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "1"}, RequestedBy: "system"})
	j2, _ := q.Add(ctx, jobs.Enqueue{JobType: "download_mod", Payload: map[string]string{"workshop_id": "2"}, RequestedBy: "system"})

	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { q.Run(qctx); close(done) }()
	q.SetPaused(false)

	<-firstDone
	// Primeiro item ja esta completed enquanto o segundo ainda esta running.
	row1, err := st.R.GetJob(ctx, j1)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusCompleted, row1.Status)
	row2, err := st.R.GetJob(ctx, j2)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusRunning, row2.Status)

	// Shutdown do daemon: j2 permanece running para reconciliacao posterior.
	cancel()
	<-done
	row2, err = st.R.GetJob(ctx, j2)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusRunning, row2.Status)
}

func joinCSV(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}
