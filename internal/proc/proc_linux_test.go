//go:build linux

package proc

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sleepBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("sleep")
	require.NoError(t, err)
	return p
}

func TestSpawnIdentityAndKill(t *testing.T) {
	res, err := Spawn(SpawnSpec{Exe: sleepBin(t), Args: []string{"30"}, Dir: t.TempDir(), Affinity: 1})
	require.NoError(t, err)
	p := res.Process
	t.Cleanup(func() { _ = p.Kill() })

	id := p.Identity()
	assert.Positive(t, id.PID)
	assert.Equal(t, "sleep", filepath.Base(id.Exe))
	assert.InDelta(t, time.Now().UnixMilli(), id.StartedAt, 5000, "inicio vem de btime + starttime")
	assert.True(t, p.Alive())

	again, err := Open(id)
	require.NoError(t, err, "a mesma tupla reabre o processo")
	assert.True(t, again.Alive())

	_, err = Open(Identity{PID: id.PID, StartedAt: id.StartedAt + 5000, Exe: id.Exe})
	require.ErrorIs(t, err, ErrMismatch, "PID igual com outro inicio e PID reciclado")
	_, err = Open(Identity{PID: id.PID, StartedAt: id.StartedAt, Exe: "/outro/binario"})
	require.ErrorIs(t, err, ErrMismatch)

	mask, err := p.Affinity()
	require.NoError(t, err)
	assert.Equal(t, uint64(1), mask, "CPUAffinity aplicada no spawn")
	_, err = p.CPUTime()
	require.NoError(t, err)
	mem, err := p.PrivateBytes()
	require.NoError(t, err)
	assert.Positive(t, mem)

	// o processo reaberto (nao filho) acompanha por polling
	waited := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := again.Wait(ctx)
		waited <- err
	}()

	require.NoError(t, p.Kill())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := p.Wait(ctx)
	require.NoError(t, err)
	assert.Equal(t, uint32(0xFFFFFFFF), code, "morto por sinal: ExitCode -1")
	require.NoError(t, <-waited)
	assert.False(t, p.Alive())
	assert.False(t, again.Alive())
	_, err = Open(id)
	require.ErrorIs(t, err, ErrNotRunning)
	require.NoError(t, p.Kill(), "matar processo ja morto nao e erro")
}

func TestSpawnDetachedSession(t *testing.T) {
	res, err := Spawn(SpawnSpec{Exe: sleepBin(t), Args: []string{"30"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = res.Process.Kill() })
	out, err := exec.Command("ps", "-o", "sid=", "-p", strconv.Itoa(res.Process.Identity().PID)).Output()
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(res.Process.Identity().PID), strings.TrimSpace(string(out)), "setsid: o processo lidera a propria sessao")
}

func TestOpenMissing(t *testing.T) {
	_, err := Open(Identity{PID: 1 << 22, StartedAt: 1, Exe: "/x"})
	require.ErrorIs(t, err, ErrNotRunning)
}
