//go:build dayz && windows

package integration

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// TestSupervisorRealDayZ: start com readiness, "daemon" reiniciando com a instancia viva (T-1)
// e parada graciosa, tudo pelo supervisor contra o DayZServer real.
//
//	go test -tags dayz -run TestSupervisorRealDayZ -v -timeout 20m ./internal/integration/
func TestSupervisorRealDayZ(t *testing.T) {
	install := env("ORD_IT_SERVER", `C:\Dayz\OmegaManager\steamcmd\steamapps\common\DayZServer`)
	if _, err := os.Stat(filepath.Join(install, "DayZServer_x64.exe")); err != nil {
		t.Skipf("DayZServer nao encontrado em %s", install)
	}
	root := env("ORD_IT_ROOT", `C:\Dayz\Temp\ord-it`) + "-sup"
	require.NoError(t, prepareRoot(t, install, root))

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	rconPw, _ := secrets.RandomPassword(24)
	rconEnc, _ := box.Encrypt(rconPw)
	adminEnc, _ := box.Encrypt("ordit-adm")
	joinEnc, _ := box.Encrypt("ordit")
	now := time.Now().UnixMilli()
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "ordit", Name: "ord-it", RootPath: root, MissionTemplate: template, MissionFolder: mission,
		PortSlot: slot, GamePort: gamePort, QueryPort: queryPort, RconPort: rconPort, RconPasswordEnc: rconEnc,
		CpuCount: 2, LimitFps: 60, CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "ordit", Hostname: "ord-it (supervisor)", PasswordEnc: &joinEnc, AdminPasswordEnc: adminEnc,
		PasswordVer: 1, MaxPlayers: 4,
	}))

	cfg := &config.Config{
		ShutdownTimeout: 90 * time.Second, ReadyTimeout: 10 * time.Minute, RPTInspect: time.Minute,
		LivenessInterval: 30 * time.Second, LivenessFailures: 4, CrashLoopMax: 3,
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	newSup := func() *supervisor.Supervisor {
		return supervisor.New(supervisor.Options{Config: cfg, Store: st, Box: box, Logger: log})
	}
	inst := func() dbq.Instance {
		i, err := st.R.GetInstance(ctx, "ordit")
		require.NoError(t, err)
		return i
	}

	// ---- start ----
	sup := newSup()
	startCtx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	t0 := time.Now()
	require.NoError(t, sup.Start(startCtx, "ordit"))
	i := inst()
	require.Equal(t, supervisor.StatusRunning, i.Status)
	t.Logf("running em %s (last_ready_ms=%d)", time.Since(t0).Round(time.Second), *i.LastReadyMs)
	id := proc.Identity{PID: int(*i.Pid), StartedAt: *i.PidStartedAt, Exe: *i.PidExecutablePath}
	t.Logf("tupla: %+v", id)
	t.Cleanup(func() { // seguranca: nunca deixar o servidor de teste rodando
		if p, err := proc.Open(id); err == nil {
			_ = p.Kill()
			p.Close()
		}
	})
	active, _ := filepath.Glob(filepath.Join(root, "battleye", "BEServer_x64_active_*.cfg"))
	t.Logf("active cfg durante a execucao: %v", active)

	// ---- T-1: o daemon para, a instancia continua ----
	sup.Close()
	time.Sleep(3 * time.Second)
	p, err := proc.Open(id)
	require.NoError(t, err, "a instancia sobrevive ao fim do supervisor")
	defer p.Close()

	sup = newSup()
	defer sup.Close()
	require.NoError(t, sup.Reconcile(ctx))
	require.Equal(t, supervisor.StatusRunning, inst().Status, "reconciliacao retoma a instancia")

	// ---- parada graciosa ----
	stopCtx, cancelStop := context.WithTimeout(ctx, 3*time.Minute)
	defer cancelStop()
	t1 := time.Now()
	require.NoError(t, sup.Stop(stopCtx, "ordit", supervisor.StopOptions{}))
	t.Logf("parada graciosa em %s", time.Since(t1).Round(time.Second))
	i = inst()
	require.Equal(t, supervisor.StatusStopped, i.Status)
	require.Nil(t, i.Pid)
	require.False(t, p.Alive())
	require.True(t, bootdiag.GracefulEnd(filepath.Join(root, "profiles")), "o .RPT termina com a marca de encerramento limpo")
	active, _ = filepath.Glob(filepath.Join(root, "battleye", "BEServer_x64_active_*.cfg"))
	require.Empty(t, active, "nenhum cfg com senha sobra apos a parada")
}
