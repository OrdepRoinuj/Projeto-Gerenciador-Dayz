//go:build windows

package supervisor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/testutil/fakedayz"
)

func TestMain(m *testing.M) {
	if fakedayz.Enabled() {
		fakedayz.Main()
	}
	goleak.VerifyTestMain(m)
}

var portSeq atomic.Int64

// freeGamePort escolhe uma porta de jogo cujo slot inteiro (P..P+4, P+8, query) esteja livre.
func freeGamePort(t *testing.T) (game, query, rconPort int) {
	t.Helper()
	for range 50 {
		g := 31000 + int(portSeq.Add(1)%300)*20 + int(time.Now().UnixNano()%7)*2
		ports := []int{g, g + 1, g + 2, g + 3, g + 4, g + 8, g + 12}
		ok := true
		for _, p := range ports {
			c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: p})
			if err != nil {
				ok = false
				break
			}
			_ = c.Close()
		}
		if ok {
			return g, g + 12, g + 8
		}
	}
	t.Fatal("sem portas livres")
	return
}

type env struct {
	t   *testing.T
	st  *store.Store
	box *secrets.Box
	cfg *config.Config
	sup *supervisor.Supervisor
	id  string
}

func newEnv(t *testing.T, mode string, tweak func(*config.Config)) *env {
	t.Helper()
	t.Setenv("FAKE_DAYZ", "1") // herdado pelo processo filho
	t.Setenv("FAKE_DAYZ_MODE", mode)

	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	cfg := &config.Config{
		ShutdownTimeout: 10 * time.Second, ReadyTimeout: 20 * time.Second, RPTInspect: time.Second,
		LivenessInterval: time.Hour, LivenessFailures: 2, CrashLoopMax: 3,
	}
	if tweak != nil {
		tweak(cfg)
	}

	root := filepath.Join(dir, "instances", "teste")
	server := filepath.Join(root, "server")
	require.NoError(t, os.MkdirAll(filepath.Join(server, "battleye"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(server, "mpmissions", "ord.chernarusplus"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(server, "battleye", "BEServer_x64.dll"), []byte("fake"), 0o640))
	self, err := os.Executable()
	require.NoError(t, err)
	copyFile(t, self, filepath.Join(server, "DayZServer_x64.exe"))

	game, query, rp := freeGamePort(t)
	rconEnc, _ := box.Encrypt("RconTeste123")
	adminEnc, _ := box.Encrypt("adm")
	now := time.Now().UnixMilli()
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "teste", Name: "Teste", RootPath: root, MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 1, GamePort: int64(game), QueryPort: int64(query), RconPort: int64(rp), RconPasswordEnc: rconEnc,
		CpuCount: 2, LimitFps: 60, CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "teste", Hostname: "fake-teste", AdminPasswordEnc: adminEnc, MaxPlayers: 4,
	}))

	e := &env{t: t, st: st, box: box, cfg: cfg, id: "teste"}
	e.sup = e.newSupervisor()
	t.Cleanup(func() {
		e.sup.Close()
		e.killLeftover()
	})
	return e
}

func (e *env) newSupervisor() *supervisor.Supervisor {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return supervisor.New(supervisor.Options{Config: e.cfg, Store: e.st, Box: e.box, Logger: log,
		RestartBackoff: 200 * time.Millisecond, StableAfter: time.Hour})
}

func (e *env) inst() dbq.Instance {
	i, err := e.st.R.GetInstance(context.Background(), e.id)
	require.NoError(e.t, err)
	return i
}

func (e *env) waitStatus(status string, within time.Duration) dbq.Instance {
	e.t.Helper()
	var last dbq.Instance
	require.Eventually(e.t, func() bool { last = e.inst(); return last.Status == status }, within, 50*time.Millisecond,
		"esperava status %s", status)
	return last
}

func (e *env) identity() (proc.Identity, bool) {
	i := e.inst()
	if i.Pid == nil {
		return proc.Identity{}, false
	}
	return proc.Identity{PID: int(*i.Pid), StartedAt: *i.PidStartedAt, Exe: *i.PidExecutablePath}, true
}

func (e *env) killLeftover() {
	id, ok := e.identity()
	if !ok {
		return
	}
	if p, err := proc.Open(id); err == nil {
		_ = p.Kill()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = p.Wait(ctx)
		cancel()
		p.Close()
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dst, b, 0o750))
}

func ctxT(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestStartAndGracefulStop(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))

	i := e.inst()
	assert.Equal(t, supervisor.StatusRunning, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
	require.NotNil(t, i.LastReadyMs)
	require.NotNil(t, i.Pid)
	id, _ := e.identity()
	p, err := proc.Open(id)
	require.NoError(t, err, "tupla gravada identifica o processo")
	defer p.Close()

	// arquivos gerados
	be, err := os.ReadFile(filepath.Join(i.RootPath, "battleye", "BEServer_x64.cfg"))
	require.NoError(t, err)
	assert.Contains(t, string(be), "RConIP 127.0.0.1")
	assert.Contains(t, string(be), fmt.Sprintf("RConPort %d", i.RconPort))

	// iniciar de novo e conflito
	err = e.sup.Start(ctxT(t, 5*time.Second), e.id)
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
	i = e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Equal(t, supervisor.StatusStopped, i.DesiredState)
	assert.Nil(t, i.Pid)
	assert.False(t, p.Alive(), "o processo saiu pelo #shutdown")
	assert.EqualValues(t, 0, i.CrashCount)
}

func TestStopWithoutRConRefusesThenForce(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))

	// Senha trocada no banco: o RCon recusa o login, como num RCon indisponivel.
	wrong, _ := e.box.Encrypt("outra")
	_, err := e.st.Write.Exec("UPDATE instances SET rcon_password_enc = ? WHERE id = ?", wrong, e.id)
	require.NoError(t, err)

	err = e.sup.Stop(ctxT(t, 20*time.Second), e.id, supervisor.StopOptions{})
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	i := e.inst()
	assert.Equal(t, supervisor.StatusRunning, i.Status, "sem RCon a instancia segue rodando")
	id, _ := e.identity()
	p, err := proc.Open(id)
	require.NoError(t, err)
	defer p.Close()

	require.NoError(t, e.sup.Stop(ctxT(t, 20*time.Second), e.id, supervisor.StopOptions{Force: true}))
	assert.Equal(t, supervisor.StatusStopped, e.inst().Status)
	assert.False(t, p.Alive())
}

func TestShutdownTimeoutKills(t *testing.T) {
	e := newEnv(t, "hang_shutdown", func(c *config.Config) { c.ShutdownTimeout = 2 * time.Second })
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	err := e.sup.Stop(ctxT(t, 20*time.Second), e.id, supervisor.StopOptions{})
	require.Error(t, err)
	assert.Equal(t, cli.ExitShutdownTimeout, cli.Code(err))
	assert.Equal(t, supervisor.StatusStopped, e.inst().Status)
}

func TestStopForceAfter(t *testing.T) {
	e := newEnv(t, "hang_shutdown", func(c *config.Config) { c.ShutdownTimeout = 2 * time.Second })
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))

	err := e.sup.Stop(ctxT(t, 5*time.Second), e.id, supervisor.StopOptions{ForceAfter: time.Second})
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err), "--force-after abaixo de ORD_SHUTDOWN_TIMEOUT_SEC e recusado (spec 5.6)")
	assert.Equal(t, supervisor.StatusRunning, e.inst().Status, "nada foi feito")

	start := time.Now()
	err = e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{ForceAfter: 4 * time.Second})
	require.Error(t, err)
	assert.Equal(t, cli.ExitShutdownTimeout, cli.Code(err))
	assert.GreaterOrEqual(t, time.Since(start), 4*time.Second, "esperou o --force-after, nao so o timeout padrao")
	assert.Equal(t, supervisor.StatusStopped, e.inst().Status)
}

func TestBootFailureIsDiagnosed(t *testing.T) {
	e := newEnv(t, "missing_addon", func(c *config.Config) { c.CrashLoopMax = 10 })
	// desired_state volta para stopped logo depois, para o reinicio automatico nao interferir
	err := e.sup.Start(ctxT(t, 30*time.Second), e.id)
	require.Error(t, err)
	i := e.inst()
	require.NotNil(t, i.LastBootFailureJson)
	var d bootdiag.Diagnosis
	require.NoError(t, json.Unmarshal([]byte(*i.LastBootFailureJson), &d))
	assert.Equal(t, bootdiag.MissingAddon, d.Code)
	assert.NotEmpty(t, d.LogLines)
	assert.GreaterOrEqual(t, i.CrashCount, int64(1))
	require.NoError(t, e.sup.Stop(ctxT(t, 10*time.Second), e.id, supervisor.StopOptions{}))
}

func TestCrashLoopPausesRestarts(t *testing.T) {
	e := newEnv(t, "crash_ready", func(c *config.Config) { c.CrashLoopMax = 2 })
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id), "o primeiro boot fica pronto")
	i := e.waitStatus(supervisor.StatusCrashLoop, 60*time.Second)
	assert.EqualValues(t, 1, i.RestartPaused)
	assert.EqualValues(t, 2, i.CrashCount)

	// start manual tira do crash_loop (e cai de novo no mesmo modo, mas zera a contagem antes)
	t.Setenv("FAKE_DAYZ_MODE", "normal")
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	i = e.inst()
	assert.Equal(t, supervisor.StatusRunning, i.Status)
	assert.EqualValues(t, 0, i.RestartPaused)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestFrozenInstanceIsKilledAndRestarted(t *testing.T) {
	e := newEnv(t, "freeze_ready", func(c *config.Config) {
		c.LivenessInterval = 300 * time.Millisecond
		c.CrashLoopMax = 10
	})
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	first, _ := e.identity()
	t.Setenv("FAKE_DAYZ_MODE", "normal") // o reinicio sobe saudavel
	require.Eventually(t, func() bool {
		i := e.inst()
		id, ok := e.identity()
		return i.Status == supervisor.StatusRunning && ok && id.PID != first.PID && i.CrashCount >= 1
	}, 60*time.Second, 100*time.Millisecond, "frozen -> kill -> reinicio")
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestPortInUse(t *testing.T) {
	e := newEnv(t, "normal", nil)
	busy, err := net.ListenUDP("udp4", &net.UDPAddr{Port: int(e.inst().GamePort) + 2})
	require.NoError(t, err)
	defer func() { _ = busy.Close() }()

	err = e.sup.Start(ctxT(t, 10*time.Second), e.id)
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	require.NotNil(t, i.LastBootFailureJson)
	assert.Contains(t, *i.LastBootFailureJson, bootdiag.PortInUse)
	assert.Contains(t, *i.LastBootFailureJson, fmt.Sprint(os.Getpid()), "nomeia o processo dono")
}

func TestDaemonRestartKeepsInstance(t *testing.T) { // T-1
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	id, _ := e.identity()

	e.sup.Close() // "daemon" para: a instancia continua
	p, err := proc.Open(id)
	require.NoError(t, err, "instancia sobrevive ao fim do supervisor")
	defer p.Close()

	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	assert.Equal(t, supervisor.StatusRunning, e.inst().Status)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
	assert.False(t, p.Alive())
}

func TestReconcileMarksCrashWhenProcessDiedWhileDown(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	e.sup.Close()
	_, _ = e.st.Write.Exec("UPDATE instances SET desired_state = 'stopped' WHERE id = ?", e.id) // sem reinicio automatico
	e.killLeftover()

	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	i := e.inst()
	assert.Equal(t, supervisor.StatusCrashed, i.Status)
	assert.EqualValues(t, 1, i.CrashCount)
	assert.Nil(t, i.Pid)
}

func TestReconcileRejectsRecycledPID(t *testing.T) { // T-2
	e := newEnv(t, "normal", nil)
	// Grava como "running" a tupla do proprio processo de teste com outro horario de inicio:
	// mesmo PID vivo, mas nao e a instancia. O daemon nao pode adotar nem sinalizar.
	self, _ := os.Executable()
	_, err := e.st.Write.Exec(`UPDATE instances SET status='running', desired_state='stopped', pid=?, pid_started_at=?, pid_executable_path=? WHERE id=?`,
		os.Getpid(), int64(1), self, e.id)
	require.NoError(t, err)
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	assert.Equal(t, supervisor.StatusCrashed, e.inst().Status, "PID reciclado tratado como processo morto")
}

func TestExternalGracefulShutdownIsNotACrash(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	_, _ = e.st.Write.Exec("UPDATE instances SET desired_state = 'stopped' WHERE id = ?", e.id)

	i := e.inst()
	c, err := rcon.Dial(ctxT(t, 5*time.Second), rcon.Config{Addr: fmt.Sprintf("127.0.0.1:%d", i.RconPort), Password: "RconTeste123"})
	require.NoError(t, err)
	_, _ = c.Command(ctxT(t, 5*time.Second), "#shutdown")
	_ = c.Close()

	i = e.waitStatus(supervisor.StatusStopped, 20*time.Second)
	assert.EqualValues(t, 0, i.CrashCount)
}

func TestHostShutdownKeepsDesiredStateAndRestartsOnBoot(t *testing.T) {
	e := newEnv(t, "normal", nil)
	_, err := e.st.Write.Exec(`UPDATE instances SET auto_restart = 1 WHERE id = ?`, e.id)
	require.NoError(t, err)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	id, _ := e.identity()
	p, err := proc.Open(id)
	require.NoError(t, err)
	defer p.Close()

	e.sup.ShutdownAll(ctxT(t, 30*time.Second)) // PRESHUTDOWN do Windows
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState, "o desejo do operador sobrevive ao reboot")
	assert.False(t, p.Alive(), "parada graciosa pelo #shutdown")

	e.sup.Close() // host "reinicia"
	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	e.waitStatus(supervisor.StatusRunning, 30*time.Second)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestHostShutdownWithAutoRestartOffStaysStoppedOnBoot(t *testing.T) {
	e := newEnv(t, "normal", nil)
	assert.EqualValues(t, 0, e.inst().AutoRestart, "padrao e off (somente inicio manual)")
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	id, _ := e.identity()
	p, err := proc.Open(id)
	require.NoError(t, err)
	defer p.Close()

	e.sup.ShutdownAll(ctxT(t, 30*time.Second))
	assert.Equal(t, supervisor.StatusStopped, e.inst().Status)
	assert.False(t, p.Alive())

	// Reinicio do host/daemon com auto_restart=0: instancia NAO sobe automaticamente.
	e.sup.Close()
	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	time.Sleep(600 * time.Millisecond) // maior que RestartBackoff (200ms)
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status, "com auto_restart=off a instancia aguarda start manual")
	assert.Nil(t, i.Pid)

	// Start manual continua funcionando normalmente.
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	assert.Equal(t, supervisor.StatusRunning, e.inst().Status)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestDaemonRestartWithAutoRestartOffKeepsAliveAndDoesNotStartDead(t *testing.T) {
	e := newEnv(t, "normal", nil)
	assert.EqualValues(t, 0, e.inst().AutoRestart)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	id, _ := e.identity()

	// ADR-03: reiniciar o daemon com auto_restart=0 NUNCA derruba processo vivo.
	e.sup.Close()
	p, err := proc.Open(id)
	require.NoError(t, err)
	defer p.Close()
	assert.True(t, p.Alive())

	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	assert.Equal(t, supervisor.StatusRunning, e.inst().Status)
	assert.True(t, p.Alive())

	// Se o processo morreu enquanto o daemon estava parado e auto_restart=0, fica crashed sem auto-start.
	e.sup.Close()
	e.killLeftover()
	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	time.Sleep(600 * time.Millisecond)
	i := e.inst()
	assert.Equal(t, supervisor.StatusCrashed, i.Status)
	assert.Nil(t, i.Pid)
}

// publishMod cria uma versao no deposito com uma .bikey e registra mods/mod_versions.
func (e *env) publishMod(id, version, keyName, keyContent string) {
	e.t.Helper()
	ctx := context.Background()
	src := filepath.Join(e.t.TempDir(), id+"-"+version)
	require.NoError(e.t, os.MkdirAll(filepath.Join(src, "keys"), 0o750))
	require.NoError(e.t, os.MkdirAll(filepath.Join(src, "addons"), 0o750))
	require.NoError(e.t, os.WriteFile(filepath.Join(src, "keys", keyName), []byte(keyContent), 0o640))
	require.NoError(e.t, os.WriteFile(filepath.Join(src, "addons", "x.pbo"), []byte(version), 0o640))
	pub, err := depot.Publish(e.cfg.DepotDir, id, version, src)
	require.NoError(e.t, err)
	keysJSON, _ := json.Marshal(pub.BiKeys)
	_, _ = e.st.Write.Exec(`INSERT OR IGNORE INTO mods (workshop_id, name, source) VALUES (?, ?, 'steam')`, id, "mod "+id)
	require.NoError(e.t, e.st.W.InsertModVersion(ctx, dbq.InsertModVersionParams{WorkshopID: id, Version: version, Path: pub.Path,
		SizeBytes: pub.SizeBytes, ContentHash: pub.ContentHash, BikeysJson: string(keysJSON), InstalledAt: time.Now().UnixNano()}))
}

func (e *env) attachMod(id string, order int, active string) {
	e.t.Helper()
	_, err := e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES (?, ?, 'mod', ?, 1, ?)`,
		e.id, id, order, active)
	require.NoError(e.t, err)
}

func TestBootAdvancesModVersionAndSyncsKeys(t *testing.T) {
	e := newEnv(t, "normal", func(c *config.Config) { c.DepotDir = filepath.Join(t.TempDir(), "depot") })
	e.publishMod("111", "1700000000", "k111.bikey", "chave v1")
	e.publishMod("111", "1700000100", "k111.bikey", "chave v2") // versao nova baixada
	e.attachMod("111", 1, "1700000000")

	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	i := e.inst()
	var active string
	require.NoError(t, e.st.Read.QueryRow(`SELECT active_version FROM instance_mods WHERE instance_id=? AND workshop_id='111'`, e.id).Scan(&active))
	assert.Equal(t, "1700000100", active, "auto_update: o boot usa a versao mais recente")
	target, err := depot.ReadJunction(filepath.Join(i.RootPath, "server", "@mod_111"))
	require.NoError(t, err)
	assert.Equal(t, depot.VersionDir(e.cfg.DepotDir, "111", "1700000100"), target)
	key, err := os.ReadFile(filepath.Join(i.RootPath, "server", "keys", "k111.bikey"))
	require.NoError(t, err)
	assert.Equal(t, "chave v2", string(key))
	assert.EqualValues(t, 0, i.ConfigPendingRestart)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestBiKeyConflictAbortsBoot(t *testing.T) { // T-7
	e := newEnv(t, "normal", func(c *config.Config) { c.DepotDir = filepath.Join(t.TempDir(), "depot") })
	e.publishMod("201", "1", "mesma.bikey", "A")
	e.publishMod("202", "1", "mesma.bikey", "B")
	e.attachMod("201", 1, "1")
	e.attachMod("202", 2, "1")

	err := e.sup.Start(ctxT(t, 30*time.Second), e.id)
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	require.NotNil(t, i.LastBootFailureJson)
	assert.Contains(t, *i.LastBootFailureJson, bootdiag.BiKeyConflict)
	assert.Contains(t, *i.LastBootFailureJson, "mod 201")
	assert.Contains(t, *i.LastBootFailureJson, "mod 202")
	assert.Nil(t, i.Pid, "o processo nem foi lancado")
}

func rptText(t *testing.T, root string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, "profiles", "*.RPT"))
	var all strings.Builder
	for _, f := range files {
		b, _ := os.ReadFile(f)
		all.Write(b)
	}
	return all.String()
}

func TestRestartWithWarnings(t *testing.T) {
	e := newEnv(t, "normal", nil)
	e.sup = supervisor.New(supervisor.Options{Config: e.cfg, Store: e.st, Box: e.box, RestartBackoff: 200 * time.Millisecond,
		StableAfter: time.Hour, WarnUnit: 300 * time.Millisecond})
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	first, _ := e.identity()

	var hookRan bool
	require.NoError(t, e.sup.Restart(ctxT(t, 60*time.Second), e.id, supervisor.RestartOptions{
		WarnMins: []int{1, 2}, Reason: "teste",
		BeforeStart: func(context.Context) error {
			hookRan = true
			assert.Equal(t, supervisor.StatusStopped, e.inst().Status, "o hook roda com a instancia parada")
			return nil
		},
	}))
	assert.True(t, hookRan)
	i := e.inst()
	assert.Equal(t, supervisor.StatusRunning, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
	second, _ := e.identity()
	assert.NotEqual(t, first.PID, second.PID)

	rpt := rptText(t, i.RootPath)
	i2 := strings.Index(rpt, "RCON> say -1 O servidor sera reiniciado em 2 minuto(s). Motivo: teste")
	i1 := strings.Index(rpt, "RCON> say -1 O servidor sera reiniciado em 1 minuto.")
	il := strings.Index(rpt, "RCON> #lock")
	is := strings.Index(rpt, "RCON> #shutdown")
	require.True(t, i2 >= 0 && i1 > i2 && il > i1 && is > il, "ordem: aviso 2, aviso 1, #lock, #shutdown\n%s", rpt)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestStopWithWarnMins(t *testing.T) {
	e := newEnv(t, "normal", nil)
	e.sup = supervisor.New(supervisor.Options{Config: e.cfg, Store: e.st, Box: e.box, StableAfter: time.Hour, WarnUnit: 200 * time.Millisecond})
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	start := time.Now()
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{WarnMins: []int{2}}))
	assert.GreaterOrEqual(t, time.Since(start), 400*time.Millisecond, "esperou os avisos")
	assert.Contains(t, rptText(t, e.inst().RootPath), "RCON> say -1 O servidor sera reiniciado em 2 minuto(s).")
}

func TestRConSendAndACL(t *testing.T) {
	e := newEnv(t, "normal", nil)
	_, err := e.sup.RCon(ctxT(t, 5*time.Second), e.id, "players")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "parada")
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	out, err := e.sup.RCon(ctxT(t, 10*time.Second), e.id, "players")
	require.NoError(t, err)
	assert.Contains(t, out, "Players on server")

	// §3.6: configs/ e battleye/ com ACL restrita depois do boot
	sddl, err := acl.Describe(filepath.Join(e.inst().RootPath, "battleye"))
	require.NoError(t, err)
	assert.Contains(t, sddl, "D:P")
	assert.NotContains(t, sddl, ";;;BU)")
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestMemoryRestartAndMetrics(t *testing.T) { // spec §5.5.2
	e := newEnv(t, "normal", nil)
	events := make(chan map[string]any, 4)
	e.sup.Close()
	e.sup = supervisor.New(supervisor.Options{Config: e.cfg, Store: e.st, Box: e.box, Logger: slog.New(slog.DiscardHandler),
		RestartBackoff: 200 * time.Millisecond, StableAfter: time.Hour, MetricsInterval: 100 * time.Millisecond, WarnUnit: time.Millisecond,
		OnEvent: func(id, action string, meta map[string]any) {
			if action == "instance.mem_restart" {
				// desliga o limite para o boot seguinte nao reiniciar de novo
				_, _ = e.st.Write.Exec(`UPDATE instances SET mem_restart_mb = NULL WHERE id = ?`, id)
				events <- meta
			}
		}})
	_, err := e.st.Write.Exec(`UPDATE instances SET mem_restart_mb = 1, shutdown_warn_mins_json = '[]' WHERE id = ?`, e.id)
	require.NoError(t, err)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	firstPID := *e.inst().Pid

	select {
	case meta := <-events:
		assert.Greater(t, meta["private_mb"], int64(1), "PrivateUsage do processo acima do limite de 1 MB")
	case <-time.After(15 * time.Second):
		t.Fatal("restart por memoria nao disparou")
	}
	require.Eventually(t, func() bool {
		i := e.inst()
		return i.Status == supervisor.StatusRunning && i.Pid != nil && *i.Pid != firstPID
	}, 30*time.Second, 100*time.Millisecond, "instancia voltou com outro processo")

	require.Eventually(t, func() bool {
		li, ok := e.sup.Live(e.id)
		return ok && li.PrivateMB > 0 && !li.MetricsAt.IsZero()
	}, 5*time.Second, 50*time.Millisecond, "metricas de CPU/RAM disponiveis")
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}

func TestPrepareRejectsGCPendingModVersion(t *testing.T) {
	depotDir := t.TempDir()
	e := newEnv(t, "ready", func(c *config.Config) {
		c.DepotDir = depotDir
	})

	verDir := depot.VersionDir(depotDir, "900", "1")
	require.NoError(t, os.MkdirAll(verDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(verDir, "mod.pbo"), []byte("pbo"), 0o640))

	_, err := e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('900', 'GCMod', 'steam')`)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, status, installed_at) VALUES ('900', '1', ?, 3, 'h', 'gc_pending', 1)`, verDir)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, auto_update, active_version, pinned_version) VALUES (?, '900', 'mod', 1, 1, 1, 0, '1', '1')`, e.id)
	require.NoError(t, err)

	err = e.sup.Start(ctxT(t, 15*time.Second), e.id)
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Contains(t, err.Error(), "gc_pending")
	assert.Equal(t, supervisor.StatusStopped, e.inst().Status)
	assert.Nil(t, e.inst().Pid)
}

// T-55 (C1): com um Restart em curso (warn [10]), disparar PRESHUTDOWN (Drain + ShutdownAll) deve
// cancelar warn(), liberar a trava em < 1 s, enviar #shutdown em < 10 s e impedir qualquer boot apos o sinal.
func TestT55PreShutdownDrainsActiveRestartAndBlocksBoot(t *testing.T) {
	e := newEnv(t, "normal", nil)
	e.sup = supervisor.New(supervisor.Options{
		Config:         e.cfg,
		Store:          e.st,
		Box:            e.box,
		RestartBackoff: 200 * time.Millisecond,
		StableAfter:    time.Hour,
		WarnUnit:       2 * time.Second, // warn [10] = 20 s se nao fosse drenado
	})
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	firstID, ok := e.identity()
	require.True(t, ok)
	p, err := proc.Open(firstID)
	require.NoError(t, err)
	defer p.Close()

	restartDone := make(chan error, 1)
	go func() {
		restartDone <- e.sup.Restart(ctxT(t, 60*time.Second), e.id, supervisor.RestartOptions{
			WarnMins: []int{10},
			Reason:   "manutencao",
		})
	}()

	// Aguarda o aviso "10 minuto(s)" chegar ao RPT: prova que Restart esta segurando a trava dentro de warn().
	require.Eventually(t, func() bool {
		return strings.Contains(rptText(t, e.inst().RootPath), "say -1 O servidor sera reiniciado em 10 minuto(s).")
	}, 10*time.Second, 50*time.Millisecond, "Restart deveria estar dentro de warn([10])")

	// Dispara PRESHUTDOWN simulado: Drain() seguido de ShutdownAll().
	t0 := time.Now()
	e.sup.Drain()
	e.sup.ShutdownAll(ctxT(t, 15*time.Second))
	elapsed := time.Since(t0)

	assert.Less(t, elapsed, 10*time.Second, "T-55: instancia deve receber #shutdown e encerrar em < 10 s")
	assert.False(t, p.Alive(), "processo original deve ter encerrado pelo #shutdown")
	assert.Contains(t, rptText(t, e.inst().RootPath), "RCON> #shutdown")

	select {
	case rerr := <-restartDone:
		require.Error(t, rerr, "Restart interrompido por Drain deve retornar erro sem subir novo boot")
	case <-time.After(3 * time.Second):
		t.Fatal("Restart nao liberou apos Drain")
	}

	// Nenhum boot pode acontecer depois do sinal PRESHUTDOWN.
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
	assert.Nil(t, i.Pid)
	err = e.sup.Start(ctxT(t, 5*time.Second), e.id)
	require.ErrorIs(t, err, supervisor.ErrDraining)
}

// C4: pending_mission_folder gravada enquanto a instancia rodava e promovida para mission_folder no prepare()/boot.
func TestC4PendingMissionPromotedOnPrepareAndBoot(t *testing.T) {
	e := newEnv(t, "normal", nil)
	root := e.inst().RootPath
	require.NoError(t, os.MkdirAll(filepath.Join(root, "server", "mpmissions", "dayzOffline.enoch"), 0o750))
	_, err := e.st.Write.Exec(`UPDATE instances SET pending_mission_folder = 'dayzOffline.enoch', config_pending_restart = 1 WHERE id = ?`, e.id)
	require.NoError(t, err)

	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	defer func() { _ = e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}) }()

	i := e.inst()
	assert.Equal(t, "dayzOffline.enoch", i.MissionFolder)
	assert.Empty(t, i.PendingMissionFolder)
	assert.EqualValues(t, 0, i.ConfigPendingRestart)
	cfgBytes, err := os.ReadFile(filepath.Join(root, "configs", "serverDZ.cfg"))
	require.NoError(t, err)
	assert.Contains(t, string(cfgBytes), `template = "dayzOffline.enoch";`)
}

// C9: PID reciclado por processo privilegiado do Windows (PID 4 System -> ERROR_ACCESS_DENIED)
// e tratado como ErrMismatch na reconciliacao, sem deixar a instancia presa em "running fantasma".
func TestC9ReconcileAccessDeniedClearsGhostRunning(t *testing.T) {
	e := newEnv(t, "normal", nil)
	fakePID := int64(4)
	fakeStart := time.Now().Add(-time.Hour).UnixMilli()
	fakeExe := filepath.Join(e.inst().RootPath, "server", "DayZServer_x64.exe")
	_, err := e.st.Write.Exec(
		`UPDATE instances SET status='running', desired_state='running', pid=?, pid_started_at=?, pid_executable_path=? WHERE id=?`,
		fakePID, fakeStart, fakeExe, e.id,
	)
	require.NoError(t, err)

	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	i := e.inst()
	assert.Equal(t, supervisor.StatusCrashed, i.Status, "C9: ERROR_ACCESS_DENIED nao pode deixar instancia em running fantasma")
	assert.Nil(t, i.Pid)
}

// C10: falha na persistencia da tupla PID apos CREATE_SUSPENDED termina o processo antes de ResumeThread (zero orfaos).
func TestC10SuspendedSpawnKillsOnPersistFailure(t *testing.T) {
	e := newEnv(t, "normal", nil)
	restore := e.sup.SetSaveIdentityForTest(func(context.Context, *dbq.Instance) error {
		return errors.New("sqlite disk full simulado")
	})
	defer restore()

	err := e.sup.Start(ctxT(t, 15*time.Second), e.id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sqlite disk full simulado")

	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Nil(t, i.Pid)

	exe := filepath.Join(i.RootPath, "server", "DayZServer_x64.exe")
	found, ferr := proc.FindByExe(exe)
	if found != nil {
		_ = found.Kill()
		found.Close()
	}
	assert.ErrorIs(t, ferr, proc.ErrNotRunning, "C10: nenhum processo orfao pode restar vivo apos falha ao persistir PID")
}

// C10: na reconciliacao, processo vivo de <root>\server\DayZServer_x64.exe sem tupla PID no banco e adotado com alerta adopted_process.
func TestC10ReconcileAdoptsOrphanProcessByExe(t *testing.T) {
	e := newEnv(t, "normal", nil)
	var evMu sync.Mutex
	var events []string
	e.sup = supervisor.New(supervisor.Options{
		Config: e.cfg, Store: e.st, Box: e.box, RestartBackoff: 200 * time.Millisecond, StableAfter: time.Hour,
		OnEvent: func(id, action string, _ map[string]any) {
			evMu.Lock()
			events = append(events, id+":"+action)
			evMu.Unlock()
		},
	})
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	origID, ok := e.identity()
	require.True(t, ok)

	// Simula queda do daemon com tupla PID ausente no banco enquanto o processo continua vivo.
	e.sup.Close()
	_, err := e.st.Write.Exec(`UPDATE instances SET status='stopped', pid=NULL, pid_started_at=NULL, pid_executable_path=NULL WHERE id=?`, e.id)
	require.NoError(t, err)

	e.sup = supervisor.New(supervisor.Options{
		Config: e.cfg, Store: e.st, Box: e.box, RestartBackoff: 200 * time.Millisecond, StableAfter: time.Hour,
		OnEvent: func(id, action string, _ map[string]any) {
			evMu.Lock()
			events = append(events, id+":"+action)
			evMu.Unlock()
		},
	})
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
	defer func() { _ = e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}) }()

	i := e.inst()
	assert.Equal(t, supervisor.StatusRunning, i.Status, "processo orfao deve ser adotado como running")
	require.NotNil(t, i.Pid)
	assert.Equal(t, int64(origID.PID), *i.Pid)
	evMu.Lock()
	gotEvents := append([]string(nil), events...)
	evMu.Unlock()
	assert.Contains(t, gotEvents, e.id+":instance.adopted_process")
}

// M2: reconciliacao de instancia em stopping cujo processo ja morreu deve preservar desired_state
// quando stop_reason == 'host_preshutdown' e zerar desired_state em paradas manuais ou sem motivo.
func TestReconcileStoppingDeadPreservesDesiredOnHostPreShutdown(t *testing.T) {
	t.Run("host_preshutdown_auto_restart_off", func(t *testing.T) {
		e := newEnv(t, "normal", nil)
		_, err := e.st.Write.Exec(
			`UPDATE instances SET status='stopping', desired_state='running', stop_reason=?, auto_restart=0, pid=999999, pid_started_at=1, pid_executable_path='C:\none.exe' WHERE id=?`,
			supervisor.StopReasonHostPreShutdown, e.id,
		)
		require.NoError(t, err)

		require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
		i := e.inst()
		assert.Equal(t, supervisor.StatusStopped, i.Status)
		assert.Equal(t, supervisor.StatusRunning, i.DesiredState, "desired_state deve ser preservado apos PRESHUTDOWN")
		assert.Equal(t, supervisor.StopReasonNone, i.StopReason, "stop_reason limpo apos concluir transicao")
		assert.Nil(t, i.Pid)
	})

	t.Run("host_preshutdown_auto_restart_on_restarts", func(t *testing.T) {
		e := newEnv(t, "normal", nil)
		_, err := e.st.Write.Exec(
			`UPDATE instances SET status='stopping', desired_state='running', stop_reason=?, auto_restart=1, pid=999999, pid_started_at=1, pid_executable_path='C:\none.exe' WHERE id=?`,
			supervisor.StopReasonHostPreShutdown, e.id,
		)
		require.NoError(t, err)

		require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
		i := e.waitStatus(supervisor.StatusRunning, 30*time.Second)
		assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
		assert.Equal(t, supervisor.StopReasonNone, i.StopReason)
		require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
	})

	for _, tc := range []struct {
		name   string
		reason string
	}{
		{name: "manual", reason: supervisor.StopReasonManual},
		{name: "empty", reason: supervisor.StopReasonNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "normal", nil)
			_, err := e.st.Write.Exec(
				`UPDATE instances SET status='stopping', desired_state='running', stop_reason=?, auto_restart=1, pid=999999, pid_started_at=1, pid_executable_path='C:\none.exe' WHERE id=?`,
				tc.reason, e.id,
			)
			require.NoError(t, err)

			require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))
			i := e.inst()
			assert.Equal(t, supervisor.StatusStopped, i.Status)
			assert.Equal(t, supervisor.StatusStopped, i.DesiredState, "parada manual/legada deve zerar desired_state")
			assert.Nil(t, i.Pid)
		})
	}
}

// M2: PRESHUTDOWN sem RCon persiste stop_reason='host_preshutdown' em stopping e, apos reboot,
// a reconciliacao finaliza para stopped preservando desired_state='running'.
func TestPreShutdownWithoutRConPersistsStopReasonAndPreservesDesiredOnReboot(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	assert.Equal(t, supervisor.StopReasonNone, e.inst().StopReason)

	// Quebra a senha RCon no banco para simular RCon indisponivel durante PRESHUTDOWN.
	wrong, err := e.box.Encrypt("senha-errada")
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`UPDATE instances SET rcon_password_enc = ? WHERE id = ?`, wrong, e.id)
	require.NoError(t, err)

	e.sup.ShutdownAll(ctxT(t, 15*time.Second))
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopping, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
	assert.Equal(t, supervisor.StopReasonHostPreShutdown, i.StopReason)

	// Simula o Windows encerrando o processo e reiniciando o host.
	e.sup.Close()
	e.killLeftover()
	e.sup = e.newSupervisor()
	require.NoError(t, e.sup.Reconcile(ctxT(t, 10*time.Second)))

	i = e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Equal(t, supervisor.StatusRunning, i.DesiredState)
	assert.Equal(t, supervisor.StopReasonNone, i.StopReason)
	assert.Nil(t, i.Pid)
}

// M2: Stop manual grava stop_reason='manual' e o Start seguinte limpa stop_reason=”.
func TestManualStopPersistsStopReasonAndStartClearsIt(t *testing.T) {
	e := newEnv(t, "normal", nil)
	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	assert.Equal(t, supervisor.StopReasonNone, e.inst().StopReason)

	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
	i := e.inst()
	assert.Equal(t, supervisor.StatusStopped, i.Status)
	assert.Equal(t, supervisor.StatusStopped, i.DesiredState)
	assert.Equal(t, supervisor.StopReasonManual, i.StopReason)

	require.NoError(t, e.sup.Start(ctxT(t, 30*time.Second), e.id))
	assert.Equal(t, supervisor.StopReasonNone, e.inst().StopReason)
	require.NoError(t, e.sup.Stop(ctxT(t, 30*time.Second), e.id, supervisor.StopOptions{}))
}
