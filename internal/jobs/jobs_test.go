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
