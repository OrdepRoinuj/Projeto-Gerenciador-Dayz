//go:build windows

package service_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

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

func TestStopTimeoutTriggersForcedExitHook(t *testing.T) {
	assert.Equal(t, 20*time.Second, service.DefaultStopTimeout)
	assert.Equal(t, 120*time.Second, service.RestartSelfTimeout)

	for _, tc := range []struct {
		name string
		cmd  svc.Cmd
	}{
		{name: "stop", cmd: svc.Stop},
		{name: "shutdown", cmd: svc.Shutdown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unblock := make(chan struct{})
			t.Cleanup(func() { close(unblock) })

			var mu sync.Mutex
			var events []string
			var gotExitCode int

			h := &service.Handler{
				Body: func(context.Context) error {
					// Simula goroutine travada ignorando cancelamento de ctx.
					<-unblock
					return nil
				},
				PreShutdown: func(context.Context) {},
				StopTimeout: 80 * time.Millisecond,
				Tick:        20 * time.Millisecond,
				OnStopTimeout: func() {
					mu.Lock()
					events = append(events, "on_timeout")
					mu.Unlock()
				},
				ExitFn: func(code int) {
					mu.Lock()
					gotExitCode = code
					events = append(events, "exit")
					mu.Unlock()
				},
			}

			r := start(t, h)
			t0 := time.Now()
			r.req <- svc.ChangeRequest{Cmd: tc.cmd}
			select {
			case <-r.done:
			case <-time.After(2 * time.Second):
				t.Fatal("Execute deveria disparar ExitFn ao exceder StopTimeout")
			}

			assert.Less(t, time.Since(t0), time.Second)
			assert.True(t, r.errExit)
			mu.Lock()
			assert.Equal(t, []string{"on_timeout", "exit"}, events)
			assert.Equal(t, 1, gotExitCode)
			mu.Unlock()
		})
	}
}

type fakeRestartSvc struct {
	mu          sync.Mutex
	queryStates []svc.State
	queryIdx    int
	stopSent    bool
	startCalls  int
	failStarts  int
}

func (f *fakeRestartSvc) Query() (svc.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queryStates) == 0 {
		return svc.Status{State: svc.Stopped}, nil
	}
	idx := f.queryIdx
	if idx >= len(f.queryStates) {
		idx = len(f.queryStates) - 1
	}
	f.queryIdx++
	return svc.Status{State: f.queryStates[idx]}, nil
}

func (f *fakeRestartSvc) Control(c svc.Cmd) (svc.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c == svc.Stop {
		f.stopSent = true
	}
	return svc.Status{State: svc.StopPending}, nil
}

func (f *fakeRestartSvc) Start(_ ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startCalls <= f.failStarts {
		return errors.New("scm busy")
	}
	return nil
}

func TestRestartSelfRetriesUntilWindowExpires(t *testing.T) {
	fake := &fakeRestartSvc{
		queryStates: []svc.State{svc.Running, svc.StopPending, svc.StopPending, svc.Stopped},
		failStarts:  3, // sucesso na 4a tentativa dentro da janela
	}
	var waitedPID int
	err := service.RestartSelfWithForTest(
		fake,
		12345,
		func(pid int, _ time.Duration) error {
			waitedPID = pid
			return nil
		},
		2*time.Second,
		5*time.Millisecond,
		10*time.Millisecond,
	)
	require.NoError(t, err)
	assert.True(t, fake.stopSent)
	assert.Equal(t, 12345, waitedPID)
	assert.Equal(t, 4, fake.startCalls, "retenta Start alem de 3 vezes enquanto dentro da janela")
}

type fakeSCMService struct {
	cfg           mgr.Config
	updatedCfg    *mgr.Config
	preshutdown   time.Duration
	daclApplied   bool
	recovery      []mgr.RecoveryAction
	recoveryReset uint32
	deleted       bool
	closed        bool
}

func (f *fakeSCMService) Config() (mgr.Config, error) { return f.cfg, nil }
func (f *fakeSCMService) UpdateConfig(c mgr.Config) error {
	cp := c
	f.updatedCfg = &cp
	f.cfg = c
	return nil
}
func (f *fakeSCMService) SetPreshutdownTimeout(d time.Duration) error {
	f.preshutdown = d
	return nil
}
func (f *fakeSCMService) ApplySelfRestartDACL() error {
	f.daclApplied = true
	return nil
}
func (f *fakeSCMService) SetRecoveryActions(a []mgr.RecoveryAction, reset uint32) error {
	f.recovery = append([]mgr.RecoveryAction(nil), a...)
	f.recoveryReset = reset
	return nil
}
func (f *fakeSCMService) Delete() error { f.deleted = true; return nil }
func (f *fakeSCMService) Close() error  { f.closed = true; return nil }

type fakeSCMManager struct {
	existing      *fakeSCMService
	createdCalled bool
	disconnected  bool
}

func (f *fakeSCMManager) OpenService(name string) (service.SCMService, error) {
	if f.existing != nil && name == service.Name {
		return f.existing, nil
	}
	return nil, windows.ERROR_SERVICE_DOES_NOT_EXIST
}

func (f *fakeSCMManager) CreateService(string, string, mgr.Config, ...string) (service.SCMService, error) {
	f.createdCalled = true
	return &fakeSCMService{}, nil
}

func (f *fakeSCMManager) Disconnect() error {
	f.disconnected = true
	return nil
}

func parseCommandLine(t *testing.T, cmdLine string) []string {
	t.Helper()
	cmdPtr, err := syscall.UTF16PtrFromString(cmdLine)
	require.NoError(t, err)
	var argc int32
	argv, err := syscall.CommandLineToArgv(cmdPtr, &argc)
	require.NoError(t, err)
	defer func() { _, _ = syscall.LocalFree(syscall.Handle(unsafe.Pointer(argv))) }()
	out := make([]string, argc)
	for i := range argc {
		out[i] = syscall.UTF16ToString(argv[i][:])
	}
	return out
}

func TestInstallIdempotentReappliesConfigPreshutdownAndDACL(t *testing.T) {
	existing := &fakeSCMService{
		cfg: mgr.Config{
			ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
			StartType:        mgr.StartManual,
			ErrorControl:     windows.SERVICE_ERROR_NORMAL,
			BinaryPathName:   `"C:\OldPath\ordd.exe" run --data-dir C:\OldData`,
			ServiceStartName: "LocalSystem",
			DisplayName:      "Old Name",
			Description:      "Old Desc",
			SidType:          windows.SERVICE_SID_TYPE_NONE,
		},
	}
	fakeMgr := &fakeSCMManager{existing: existing}

	exe := `C:\Program Files\ToxicLoopZ\ordd.exe`
	args := []string{"run", "--data-dir", `C:\ToxicLoopZ Data\`, "--config", `C:\ToxicLoopZ Data\ord.toml`}
	pre := 2 * time.Minute

	err := service.InstallWithSCMForTest(func() (service.SCMManager, error) {
		return fakeMgr, nil
	}, exe, args, pre)

	require.ErrorIs(t, err, service.ErrAlreadyInstalled)
	assert.False(t, fakeMgr.createdCalled, "nao deve recriar servico ja existente")
	assert.True(t, fakeMgr.disconnected)
	assert.True(t, existing.closed)
	assert.False(t, existing.deleted)

	require.NotNil(t, existing.updatedCfg, "UpdateConfig deve ser chamado em servico ja existente")
	assert.Equal(t, service.Account, existing.updatedCfg.ServiceStartName)
	assert.Equal(t, "", existing.updatedCfg.Password)
	assert.Equal(t, uint32(mgr.StartAutomatic), existing.updatedCfg.StartType)
	assert.Equal(t, uint32(windows.SERVICE_WIN32_OWN_PROCESS), existing.updatedCfg.ServiceType)
	assert.Equal(t, uint32(windows.SERVICE_SID_TYPE_UNRESTRICTED), existing.updatedCfg.SidType)
	assert.Equal(t, "ToxicLoopZ Daemon", existing.updatedCfg.DisplayName)
	assert.Equal(t, append([]string{exe}, args...), parseCommandLine(t, existing.updatedCfg.BinaryPathName))

	assert.Equal(t, pre, existing.preshutdown, "PRESHUTDOWN deve ser reaplicado")
	assert.True(t, existing.daclApplied, "DACL de restart-self deve ser reaplicada")
	require.Len(t, existing.recovery, 3, "acoes de recuperacao devem ser reaplicadas")
	assert.EqualValues(t, 86400, existing.recoveryReset)
}
