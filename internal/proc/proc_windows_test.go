//go:build windows

package proc_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/sys/windows"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

// O proprio binario de teste serve de processo filho: com ORD_PROC_HELPER=1 ele so dorme.
func TestMain(m *testing.M) {
	if os.Getenv("ORD_PROC_HELPER") == "1" {
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	goleak.VerifyTestMain(m)
}

func spawnHelper(t *testing.T, affinity uint64) *proc.SpawnResult {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("ORD_PROC_HELPER", "1") // herdado pelo filho
	res, err := proc.Spawn(proc.SpawnSpec{
		Exe: exe, CommandLine: fmt.Sprintf("%q -test.run=^$", exe), Dir: os.TempDir(), Affinity: affinity,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = res.Process.Kill()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = res.Process.Wait(ctx)
		res.Process.Close()
	})
	return res
}

func TestSpawnIdentityAndReopen(t *testing.T) {
	res := spawnHelper(t, 0)
	id := res.Process.Identity()
	t.Logf("pid=%d inicio=%d exe=%s breakaway=%v", id.PID, id.StartedAt, id.Exe, res.BrokeAway)

	assert.Positive(t, id.PID)
	assert.InDelta(t, time.Now().UnixMilli(), id.StartedAt, 10_000)
	exe, _ := os.Executable()
	assert.True(t, proc.SameExe(exe, id.Exe))
	assert.True(t, res.Process.Alive())

	p, err := proc.Open(id)
	require.NoError(t, err)
	p.Close()

	mem, err := res.Process.PrivateBytes()
	require.NoError(t, err)
	assert.Positive(t, mem)
}

func TestRecycledPIDIsRejected(t *testing.T) { // T-2
	res := spawnHelper(t, 0)
	id := res.Process.Identity()

	other := id
	other.StartedAt -= 60_000 // mesmo PID, inicio diferente: outro processo
	_, err := proc.Open(other)
	require.ErrorIs(t, err, proc.ErrMismatch)

	other = id
	other.Exe = `C:\Windows\System32\notepad.exe`
	_, err = proc.Open(other)
	require.ErrorIs(t, err, proc.ErrMismatch)
}

func TestKillWaitAndGone(t *testing.T) {
	res := spawnHelper(t, 0)
	id := res.Process.Identity()
	require.NoError(t, res.Process.Kill())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := res.Process.Wait(ctx)
	require.NoError(t, err)
	assert.False(t, res.Process.Alive())

	_, err = proc.Open(id)
	require.Error(t, err)
	assert.True(t, errors.Is(err, proc.ErrNotRunning) || errors.Is(err, proc.ErrMismatch))
}

func TestWaitHonorsContext(t *testing.T) {
	res := spawnHelper(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := res.Process.Wait(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, res.Process.Alive(), "Wait com prazo nao mata o processo")
}

func TestAffinity(t *testing.T) {
	res := spawnHelper(t, 0x1)
	got, err := res.Process.Affinity()
	require.NoError(t, err)
	assert.Equal(t, uint64(0x1), got)
}

func TestOpenUnknownPID(t *testing.T) {
	_, err := proc.Open(proc.Identity{PID: 0})
	require.ErrorIs(t, err, proc.ErrNotRunning)
}

func TestC9OpenAccessDeniedMapsToErrMismatch(t *testing.T) {
	// Caso 1: tanto openAccess quanto PROCESS_QUERY_LIMITED_INFORMATION retornam ERROR_ACCESS_DENIED -> ErrMismatch.
	restore := proc.SetOpenProcessForTest(func(_ uint32, _ bool, _ uint32) (windows.Handle, error) {
		return 0, windows.ERROR_ACCESS_DENIED
	})
	_, err := proc.Open(proc.Identity{PID: 4, StartedAt: 1, Exe: `C:\ToxicLoopZ\instances\i1\server\DayZServer_x64.exe`})
	restore()
	require.ErrorIs(t, err, proc.ErrMismatch)

	// Caso 2: openAccess retorna ERROR_ACCESS_DENIED, mas PROCESS_QUERY_LIMITED_INFORMATION abre o processo atual
	// cuja identidade nao bate com o DayZServer gravado -> ErrMismatch.
	selfPID := os.Getpid()
	restore = proc.SetOpenProcessForTest(func(access uint32, inherit bool, pid uint32) (windows.Handle, error) {
		if access != windows.PROCESS_QUERY_LIMITED_INFORMATION {
			return 0, windows.ERROR_ACCESS_DENIED
		}
		return windows.OpenProcess(access, inherit, pid)
	})
	defer restore()
	_, err = proc.Open(proc.Identity{
		PID:       selfPID,
		StartedAt: 1,
		Exe:       `C:\ToxicLoopZ\instances\i1\server\DayZServer_x64.exe`,
	})
	require.ErrorIs(t, err, proc.ErrMismatch)
}
