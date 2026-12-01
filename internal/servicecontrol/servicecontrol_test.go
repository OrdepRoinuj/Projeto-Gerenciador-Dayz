package servicecontrol_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
)

func TestSubsystemsPauseResumeAndVolatileOnRestart(t *testing.T) {
	defer goleak.VerifyNone(t)

	var updPaused, livePaused atomic.Bool
	now := time.UnixMilli(1_796_000_000_000)

	newCtrl := func() *servicecontrol.Controller {
		updPaused.Store(false)
		livePaused.Store(false)
		return servicecontrol.New(servicecontrol.Options{
			Version:           "0.1.0",
			Commit:            "abc1234",
			NamedPipe:         `\\.\pipe\ordd`,
			HTTPBind:          "127.0.0.1:8740",
			TLSEnabled:        true,
			DiscordConfigured: true,
			RunningAsService:  true,
			WSClients:         func() int { return 3 },
			QueryService: func() (service.Status, error) {
				return service.Status{Installed: true, State: "running", StartType: "automatic", Account: `NT SERVICE\ToxicLoopZDaemon`, Binary: `C:\ToxicLoopZ\bin\ordd.exe`}, nil
			},
			SelfMemoryBytes: func() (uint64, error) { return 24 * (1 << 20), nil },
			Now:             func() time.Time { return now },
			Subsystems: []servicecontrol.Subsystem{
				{ID: "updates", Name: "Atualizações", SetPaused: updPaused.Store, IsPaused: updPaused.Load},
				{ID: "liveness", Name: "Liveness", RequiresMFAStop: true, SetPaused: livePaused.Store, IsPaused: livePaused.Load},
			},
		})
	}

	ctrl := newCtrl()
	st := ctrl.Status(context.Background())
	assert.Equal(t, 40, st.Process.MemoryBudgetMB)
	assert.Equal(t, 24.0, st.Process.PrivateMB)
	assert.Equal(t, 3, st.Listeners.WSClients)
	assert.True(t, st.Listeners.TLSEnabled)
	assert.True(t, st.Listeners.DiscordConfigured)
	assert.Empty(t, ctrl.PausedSubsystems())

	// T-39: pausar updates e retomar.
	s, err := ctrl.StopSubsystem("updates", "admin1")
	require.NoError(t, err)
	assert.Equal(t, "stopped", s.Status)
	require.NotNil(t, s.PausedSince)
	require.NotNil(t, s.PausedBy)
	assert.Equal(t, "admin1", *s.PausedBy)
	assert.True(t, updPaused.Load())
	assert.Equal(t, []string{"updates"}, ctrl.PausedSubsystems())

	s, err = ctrl.StartSubsystem("updates")
	require.NoError(t, err)
	assert.Equal(t, "running", s.Status)
	assert.Nil(t, s.PausedSince)
	assert.False(t, updPaused.Load())

	// T-40: pausar liveness (MFA requerido) e simular restart do daemon -> volta a running.
	reqMFA, err := ctrl.SubsystemRequiresMFA("liveness")
	require.NoError(t, err)
	assert.True(t, reqMFA)

	_, err = ctrl.StopSubsystem("liveness", "owner1")
	require.NoError(t, err)
	assert.True(t, livePaused.Load())

	ctrl2 := newCtrl()
	assert.Empty(t, ctrl2.PausedSubsystems())
	assert.False(t, livePaused.Load())
}

func TestDoctorSummaryCachedAndNotRunSynchronously(t *testing.T) {
	defer goleak.VerifyNone(t)

	var runs atomic.Int32
	ctrl := servicecontrol.New(servicecontrol.Options{
		DoctorTTL: time.Hour,
		QueryService: func() (service.Status, error) {
			return service.Status{}, nil
		},
		SelfMemoryBytes: func() (uint64, error) { return 10 * (1 << 20), nil },
		RunDoctor: func(context.Context) servicecontrol.DoctorSummary {
			runs.Add(1)
			return servicecontrol.DoctorSummary{OK: 7, Warn: 1, Error: 0, CheckedAt: time.Now().UnixMilli()}
		},
	})

	sum := ctrl.RefreshDoctor(context.Background())
	require.NotNil(t, sum)
	assert.Equal(t, 7, sum.OK)
	assert.Equal(t, int32(1), runs.Load())

	// Multiplos polls de Status nao disparam doctor de novo enquanto TTL valido.
	for range 5 {
		st := ctrl.Status(context.Background())
		require.NotNil(t, st.DoctorSummary)
		assert.Equal(t, 7, st.DoctorSummary.OK)
	}
	assert.Equal(t, int32(1), runs.Load())
}

func TestScheduleRestartFlushesBeforeSpawn(t *testing.T) {
	defer goleak.VerifyNone(t)

	called := make(chan int, 1)
	var gotDataDir, gotCfg string
	ctrl := servicecontrol.New(servicecontrol.Options{
		RunningAsService: true,
		DataDir:          `C:\ToxicLoopZ`,
		ConfigFile:       `C:\ToxicLoopZ\config\ord.toml`,
		ActionDelay:      20 * time.Millisecond,
		SpawnRestart: func(_ string, pid int, dataDir, cfgFile string) error {
			gotDataDir, gotCfg = dataDir, cfgFile
			called <- pid
			return nil
		},
	})
	start := time.Now()
	require.NoError(t, ctrl.ScheduleRestart())
	pid := <-called
	assert.Positive(t, pid)
	assert.Equal(t, `C:\ToxicLoopZ`, gotDataDir)
	assert.Equal(t, `C:\ToxicLoopZ\config\ord.toml`, gotCfg)
	assert.GreaterOrEqual(t, time.Since(start), 15*time.Millisecond)
}
