//go:build windows

package service_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/svc"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
)

type run struct {
	req     chan svc.ChangeRequest
	status  chan svc.Status
	done    chan struct{}
	errExit bool
	states  []svc.Status
}

func start(t *testing.T, h *service.Handler) *run {
	t.Helper()
	r := &run{req: make(chan svc.ChangeRequest), status: make(chan svc.Status, 100), done: make(chan struct{})}
	go func() {
		r.errExit, _ = h.Execute(nil, r.req, r.status)
		close(r.done)
	}()
	waitState(t, r, svc.Running)
	return r
}

func waitState(t *testing.T, r *run, want svc.State) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case s := <-r.status:
			r.states = append(r.states, s)
			if s.State == want {
				return
			}
		case <-deadline:
			t.Fatalf("estado %v nao reportado; vistos %v", want, r.states)
		}
	}
}

func drain(r *run) {
	for {
		select {
		case s := <-r.status:
			r.states = append(r.states, s)
		default:
			return
		}
	}
}

func TestStopEndsOnlyTheDaemon(t *testing.T) {
	var bodyStopped, preCalled atomic.Bool
	h := &service.Handler{
		Body:        func(ctx context.Context) error { <-ctx.Done(); bodyStopped.Store(true); return nil },
		PreShutdown: func(context.Context) { preCalled.Store(true) },
		Timeout:     time.Minute, Tick: 20 * time.Millisecond,
	}
	r := start(t, h)
	assert.NotZero(t, r.states[len(r.states)-1].Accepts&svc.AcceptPreShutdown, "aceita PRESHUTDOWN")
	r.req <- svc.ChangeRequest{Cmd: svc.Stop}
	<-r.done
	assert.True(t, bodyStopped.Load())
	assert.False(t, preCalled.Load(), "Stop do servico nao para as instancias")
	assert.False(t, r.errExit)
}

func TestPreShutdownStopsInstancesWithCheckpoints(t *testing.T) {
	var order []string
	h := &service.Handler{
		Body: func(ctx context.Context) error { <-ctx.Done(); order = append(order, "body"); return nil },
		PreShutdown: func(context.Context) {
			time.Sleep(150 * time.Millisecond) // instancias encerrando
			order = append(order, "instancias")
		},
		Timeout: 2 * time.Minute, Tick: 20 * time.Millisecond,
	}
	r := start(t, h)
	r.req <- svc.ChangeRequest{Cmd: svc.PreShutdown}
	<-r.done
	drain(r)

	require.Equal(t, []string{"instancias", "body"}, order, "instancias param antes do daemon")
	var cps []uint32
	for _, s := range r.states {
		if s.State == svc.StopPending {
			cps = append(cps, s.CheckPoint)
		}
	}
	require.GreaterOrEqual(t, len(cps), 3, "StopPending reportado periodicamente")
	for i := 1; i < len(cps); i++ {
		if cps[i] <= cps[i-1] && cps[i] != 1 {
			t.Fatalf("CheckPoint precisa crescer: %v", cps)
		}
	}
	assert.Equal(t, uint32((2 * time.Minute).Milliseconds()), r.states[slicesIndexStopPending(r.states)].WaitHint,
		"primeiro WaitHint cobre o prazo de PRESHUTDOWN")
}

func slicesIndexStopPending(s []svc.Status) int {
	for i, x := range s {
		if x.State == svc.StopPending {
			return i
		}
	}
	return 0
}

func TestBodyFailureReportsError(t *testing.T) {
	h := &service.Handler{Body: func(context.Context) error { return assert.AnError }, PreShutdown: func(context.Context) {}}
	r := &run{req: make(chan svc.ChangeRequest), status: make(chan svc.Status, 10), done: make(chan struct{})}
	go func() { r.errExit, _ = h.Execute(nil, r.req, r.status); close(r.done) }()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Execute nao retornou")
	}
	assert.True(t, r.errExit, "erro fatal deixa o SCM aplicar a recuperacao")
}

func TestPreShutdownCallsDrainBeforeShutdownAll(t *testing.T) {
	var order []string
	h := &service.Handler{
		Body:  func(ctx context.Context) error { <-ctx.Done(); order = append(order, "body"); return nil },
		Drain: func() { order = append(order, "drain") },
		PreShutdown: func(context.Context) {
			order = append(order, "shutdown_all")
		},
		Timeout: time.Minute, Tick: 20 * time.Millisecond,
	}
	r := start(t, h)
	r.req <- svc.ChangeRequest{Cmd: svc.PreShutdown}
	<-r.done
	drain(r)
	require.Equal(t, []string{"drain", "shutdown_all", "body"}, order, "C1: Drain deve rodar antes de ShutdownAll")
}

func TestQueryWithoutElevation(t *testing.T) {
	st, err := service.Query()
	require.NoError(t, err)
	t.Logf("servico instalado: %v (%s)", st.Installed, st.State)
}
