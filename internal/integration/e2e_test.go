//go:build dayz && windows

package integration

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// TestEndToEndBinaries usa os executaveis reais: ordd run + ord instance contra o DayZ real.
//
//	go test -tags dayz -run TestEndToEndBinaries -v -timeout 25m ./internal/integration/
func TestEndToEndBinaries(t *testing.T) {
	install := env("ORD_IT_SERVER", `C:\Dayz\OmegaManager\steamcmd\steamapps\common\DayZServer`)
	if _, err := os.Stat(filepath.Join(install, "DayZServer_x64.exe")); err != nil {
		t.Skipf("DayZServer nao encontrado em %s", install)
	}
	base := env("ORD_IT_ROOT", `C:\Dayz\Temp\ord-it`) + "-e2e"
	dataDir := filepath.Join(base, "data")
	root := filepath.Join(base, "instance")
	require.NoError(t, os.MkdirAll(dataDir, 0o750))
	require.NoError(t, prepareRoot(t, install, root))
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })

	bin := t.TempDir()
	for _, c := range []string{"ordd", "ord"} {
		out, err := exec.Command("go", "build", "-o", filepath.Join(bin, c+".exe"), "github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/cmd/"+c).CombinedOutput()
		require.NoError(t, err, string(out))
	}

	// ---- banco, chave e instancia com um mod local vindo do depot ----
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	envv := append(os.Environ(), "ORD_ENV=development", "ORD_MASTER_KEY="+hex.EncodeToString(key), "ORD_LOG_FORMAT=console")
	pipe := fmt.Sprintf(`\\.\pipe\ordd-e2e-%d`, time.Now().UnixNano())

	run := func(name string, args ...string) (string, int) {
		cmd := exec.Command(filepath.Join(bin, name+".exe"), args...)
		cmd.Env = envv
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return out.String(), code
	}
	out, code := run("ordd", "migrate", "up", "--data-dir", dataDir)
	require.Zero(t, code, out)

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "data", "ord.db"))
	require.NoError(t, err)
	rconPw, _ := secrets.RandomPassword(24)
	rconEnc, _ := box.Encrypt(rconPw)
	adminEnc, _ := box.Encrypt("e2e-adm")
	now := time.Now().UnixMilli()
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "e2e", Name: "ord e2e", RootPath: root, MissionTemplate: template, MissionFolder: mission,
		PortSlot: slot, GamePort: gamePort, QueryPort: queryPort, RconPort: rconPort, RconPasswordEnc: rconEnc,
		CpuCount: 2, LimitFps: 60, CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "e2e", Hostname: "ord e2e (binarios)", AdminPasswordEnc: adminEnc, MaxPlayers: 4,
	}))
	// Mod local vazio (so mod.cpp) no depot: valida a junction e o -serverMod= contra o DayZ real.
	modDir := depot.VersionDir(filepath.Join(dataDir, "depot"), "local_e2e", "sha256-e2e")
	require.NoError(t, os.MkdirAll(modDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "mod.cpp"), []byte("name = \"ord e2e\";\n"), 0o640))
	_, err = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, local_source_path) VALUES ('local_e2e','ord e2e','local','C:\x')`)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('local_e2e','sha256-e2e',?,1,'x',1)`, modDir)
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('e2e','local_e2e','servermod',1,0,'sha256-e2e')`)
	require.NoError(t, err)
	require.NoError(t, st.Close())

	// ---- daemon ----
	startDaemon := func() *exec.Cmd {
		d := exec.Command(filepath.Join(bin, "ordd.exe"), "run", "--data-dir", dataDir, "--pipe", pipe)
		d.Env = envv
		logf, _ := os.Create(filepath.Join(base, fmt.Sprintf("ordd-console-%d.log", time.Now().UnixNano())))
		d.Stdout, d.Stderr = logf, logf
		require.NoError(t, d.Start())
		cl, _ := api.NewClient("pipe:" + pipe)
		require.Eventually(t, func() bool {
			hctx, c := context.WithTimeout(ctx, time.Second)
			defer c()
			_, err := cl.Health(hctx)
			return err == nil
		}, 20*time.Second, 200*time.Millisecond, "ordd sobe e abre o pipe")
		return d
	}
	daemon := startDaemon()
	t.Cleanup(func() { _ = daemon.Process.Kill(); _ = daemon.Wait() })
	ord := func(args ...string) (string, int) {
		return run("ord", append([]string{"--api-url", "pipe:" + pipe}, args...)...)
	}

	// ---- start ----
	t0 := time.Now()
	out, code = ord("instance", "start", "e2e", "--json")
	require.Zero(t, code, out)
	t.Logf("ord instance start: %s", time.Since(t0).Round(time.Second))
	var inst api.Instance
	require.NoError(t, json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &inst))
	require.Equal(t, "running", inst.Runtime.Status)
	link, err := depot.ReadJunction(filepath.Join(root, "server", "@local_e2e"))
	require.NoError(t, err, "junction do mod criada no boot")
	require.Equal(t, modDir, link)
	id := proc.Identity{PID: int(*inst.Runtime.PID), StartedAt: *inst.Runtime.PIDStartedAt}
	t.Cleanup(func() {
		if p, err := proc.Open(proc.Identity{PID: id.PID, StartedAt: id.StartedAt, Exe: filepath.Join(root, "server", "DayZServer_x64.exe")}); err == nil {
			_ = p.Kill()
			p.Close()
		}
	})

	out, code = ord("instance", "list")
	require.Zero(t, code, out)
	t.Logf("ord instance list:\n%s", out)
	out, code = ord("instance", "start", "e2e")
	require.Equal(t, 6, code, "start de instancia rodando e conflito (exit 6): %s", out)
	out, code = ord("instance", "relink", "e2e")
	require.Equal(t, 9, code, "relink exige instancia parada (exit 9): %s", out)

	// ---- o daemon morre; a instancia nao ----
	require.NoError(t, daemon.Process.Kill())
	_ = daemon.Wait()
	_, code = ord("instance", "list")
	require.Equal(t, 4, code, "daemon fora: exit 4")
	p, err := proc.Open(proc.Identity{PID: id.PID, StartedAt: id.StartedAt, Exe: filepath.Join(root, "server", "DayZServer_x64.exe")})
	require.NoError(t, err, "a instancia sobrevive ao kill do daemon")
	defer p.Close()
	daemon = startDaemon()

	out, code = ord("instance", "inspect", "e2e")
	require.Zero(t, code, out)
	require.Contains(t, out, "running")
	t.Logf("ord instance inspect:\n%s", out)

	// ---- parada ----
	out, code = ord("instance", "stop", "e2e", "--force")
	require.Equal(t, 2, code, "--force sem --yes fora de TTY e recusado: %s", out)
	t1 := time.Now()
	out, code = ord("instance", "stop", "e2e")
	require.Zero(t, code, out)
	t.Logf("ord instance stop: %s", time.Since(t1).Round(time.Second))
	require.False(t, p.Alive())

	out, code = ord("instance", "relink", "e2e")
	require.Zero(t, code, out)
	t.Logf("ord instance relink:\n%s", out)

	// ---- auditoria e log ----
	_ = daemon.Process.Kill()
	_ = daemon.Wait()
	st, err = store.Open(ctx, filepath.Join(dataDir, "data", "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	rows, _ := st.R.ListAuditChain(ctx)
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action+":"+r.Result)
	}
	t.Logf("auditoria (%d linhas, cadeia integra): %v", n, actions)
	require.FileExists(t, filepath.Join(dataDir, "logs", "ordd.log"))
}
