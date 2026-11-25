//go:build dayz && windows

// Teste de integracao contra um DayZServer real. Nao roda no "go test ./..." normal.
//
//	go test -tags dayz -run TestRealDayZ -v -timeout 15m ./internal/integration/
//
// Variaveis:
//
//	ORD_IT_SERVER  pasta de uma instalacao do DayZServer (padrao: a do SteamCMD do OmegaManager)
//	ORD_IT_ROOT    raiz descartavel da instancia de teste (padrao: C:\Dayz\Temp\ord-it)
//
// A raiz de teste usa junctions para a instalacao (nada e copiado alem dos arquivos do topo e da
// missao) e e removida no fim, desfazendo as junctions antes, para nunca apagar a instalacao.
package integration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
)

const (
	slot      = 1
	gamePort  = 2302 + slot*100 // 2402
	queryPort = 27016 + slot*10 // 27026
	rconPort  = gamePort + 8    // 2410
	template  = "dayzOffline.chernarusplus"
	mission   = "ord.chernarusplus"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func TestRealDayZ(t *testing.T) {
	install := env("ORD_IT_SERVER", `C:\Dayz\OmegaManager\steamcmd\steamapps\common\DayZServer`)
	if _, err := os.Stat(filepath.Join(install, "DayZServer_x64.exe")); err != nil {
		t.Skipf("DayZServer nao encontrado em %s", install)
	}
	root := env("ORD_IT_ROOT", `C:\Dayz\Temp\ord-it`)
	require.NoError(t, prepareRoot(t, install, root))

	// ---- configs geradas pelo ToxicLoopZ ----
	password := "OrdIt" + fmt.Sprint(time.Now().UnixNano()%1_000_000_000)
	cfg, err := gamecfg.ServerDZ{
		Hostname: "ord-it (teste de integracao)", Password: "ordit", AdminPassword: "ordit-adm",
		MaxPlayers: 4, InstanceID: 1, VerifySignatures: 2, ServerTime: "SystemTime",
		TimeAccel: 1, NightAccel: 1, SteamQueryPort: queryPort, MissionFolder: mission,
	}.Render()
	require.NoError(t, err)
	be, err := gamecfg.BattlEye{RConPassword: password, RConPort: rconPort, GamePort: gamePort}.Render()
	require.NoError(t, err)
	launch, err := gamecfg.Launch{
		Root: root, GamePort: gamePort, CPUCount: 2, LimitFPS: 60,
		ExtraFlags: []string{"-doLogs", "-adminLog", "-freezeCheck"},
	}.Build()
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(root, "configs", "serverDZ.cfg"), cfg, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "battleye", "BEServer_x64.cfg"), be, 0o600))
	require.NoError(t, os.WriteFile(launch.ParPath, launch.ParContent, 0o600))
	t.Logf("linha de comando: %s", launch.CommandLine)

	// ---- boot ----
	proc := &exec.Cmd{
		Path: launch.Exe,
		Dir:  launch.Dir,
		SysProcAttr: &syscall.SysProcAttr{
			CmdLine:       launch.CommandLine,
			CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		},
	}
	start := time.Now()
	require.NoError(t, proc.Start())
	exited := make(chan error, 1)
	go func() { exited <- proc.Wait() }()
	t.Cleanup(func() {
		if proc.ProcessState == nil {
			_ = proc.Process.Kill()
			t.Logf("processo encerrado a forca: %v", <-exited)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	// ---- readiness: A2S e RCon com os clientes do ToxicLoopZ ----
	var info *a2s.ServerInfo
	var client *rcon.Client
	var tA2S, tRCon time.Duration
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for info == nil || client == nil {
		select {
		case err := <-exited:
			t.Fatalf("o servidor encerrou durante o boot (%v); veja os logs em %s", err, filepath.Join(root, "profiles"))
		case <-ctx.Done():
			t.Fatalf("readiness nao atingida: a2s=%v rcon=%v", info != nil, client != nil)
		case <-tick.C:
		}
		if info == nil {
			qctx, qc := context.WithTimeout(ctx, 2*time.Second)
			if in, err := a2s.Info(qctx, fmt.Sprintf("127.0.0.1:%d", queryPort)); err == nil {
				info, tA2S = in, time.Since(start)
			}
			qc()
		}
		if client == nil {
			dctx, dc := context.WithTimeout(ctx, 3*time.Second)
			c, err := rcon.Dial(dctx, rcon.Config{Addr: fmt.Sprintf("127.0.0.1:%d", rconPort), Password: password, Timeout: 2 * time.Second})
			dc()
			if err == nil {
				client, tRCon = c, time.Since(start)
			} else if errors.Is(err, rcon.ErrAuth) {
				t.Fatalf("BattlEye recusou a senha gerada: %v", err)
			}
		}
	}
	defer func() { _ = client.Close() }()
	t.Logf("A2S respondeu em %s: %q mapa=%s versao=%s jogadores=%d/%d porta=%d",
		tA2S.Round(time.Second), info.Name, info.Map, info.Version, info.Players, info.MaxPlayers, info.Port)
	t.Logf("RCon aceitou login em %s", tRCon.Round(time.Second))
	require.Equal(t, "ord-it (teste de integracao)", info.Name)
	require.True(t, info.Password)

	if rules, err := a2s.Rules(ctx, fmt.Sprintf("127.0.0.1:%d", queryPort)); err == nil {
		t.Logf("A2S_RULES: %d regras", len(rules))
	} else {
		t.Logf("A2S_RULES falhou: %v", err)
	}

	// ---- comandos RCon ----
	players, err := client.Command(ctx, "players")
	require.NoError(t, err)
	t.Logf("RCon players:\n%s", players)

	// keep-alive real: fica ocioso por mais tempo que o limite de ~45 s do BattlEye
	t.Log("aguardando 50 s ocioso para testar o keep-alive...")
	select {
	case <-time.After(50 * time.Second):
	case err := <-exited:
		t.Fatalf("o servidor encerrou sozinho: %v", err)
	}
	require.True(t, client.Connected(), "a sessao deve sobreviver ao periodo ocioso")
	_, err = client.Command(ctx, "players")
	require.NoError(t, err, "comando apos o periodo ocioso")

	// ---- desligamento gracioso ----
	_, err = client.Command(ctx, "#lock")
	require.NoError(t, err)
	shutdownAt := time.Now()
	_, err = client.Command(ctx, "#shutdown")
	if err != nil {
		t.Logf("#shutdown sem resposta (esperado se o servidor fecha antes de responder): %v", err)
	}
	select {
	case err := <-exited:
		t.Logf("servidor encerrou %s apos o #shutdown (wait: %v)", time.Since(shutdownAt).Round(time.Second), err)
	case <-time.After(3 * time.Minute):
		t.Fatal("o servidor nao encerrou em 3 min apos o #shutdown")
	}

	// O BattlEye renomeia o cfg para BEServer_x64_active_<hex>.cfg durante a execucao (spec §4.6).
	active, _ := filepath.Glob(filepath.Join(root, "battleye", "BEServer_x64_active_*.cfg"))
	t.Logf("arquivos active do BattlEye apos a parada: %v", active)
}

// prepareRoot monta <root>/server com junctions para a instalacao, missao clonada como ord.<mapa>
// e as pastas da instancia (spec §4.1). Registra a limpeza segura em t.Cleanup.
func prepareRoot(t *testing.T, install, root string) error {
	t.Helper()
	if err := removeRoot(root); err != nil {
		return fmt.Errorf("limpando raiz anterior: %w", err)
	}
	server := filepath.Join(root, "server")
	for _, d := range []string{filepath.Join(server, "mpmissions"), filepath.Join(root, "configs"),
		filepath.Join(root, "profiles"), filepath.Join(root, "battleye")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}
	t.Cleanup(func() {
		if os.Getenv("ORD_IT_KEEP") != "" {
			return
		}
		if err := removeRoot(root); err != nil {
			t.Logf("limpeza da raiz falhou: %v", err)
		}
	})

	entries, err := os.ReadDir(install)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		src, dst := filepath.Join(install, name), filepath.Join(server, name)
		switch {
		case strings.EqualFold(name, "mpmissions"), strings.EqualFold(name, "profiles"),
			strings.HasPrefix(strings.ToLower(name), "storage_"), strings.HasSuffix(strings.ToLower(name), ".log"):
			continue
		case e.IsDir():
			// battleye/ precisa existir ao lado do exe: o DayZ copia a DLL de la para o -BEpath (S-4).
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", dst, src).CombinedOutput(); err != nil {
				return fmt.Errorf("junction %s: %w: %s", name, err, out)
			}
		default:
			if err := copyFile(src, dst); err != nil {
				return err
			}
		}
	}
	return os.CopyFS(filepath.Join(server, "mpmissions", mission), os.DirFS(filepath.Join(install, "mpmissions", template)))
}

// removeRoot desfaz as junctions de <root>/server (so o link, nunca o alvo) e apaga o resto.
func removeRoot(root string) error {
	server := filepath.Join(root, "server")
	entries, err := os.ReadDir(server)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(server, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 || isJunction(p) {
			if err := os.Remove(p); err != nil { // remove apenas o reparse point
				return fmt.Errorf("removendo junction %s: %w", p, err)
			}
		}
	}
	// Confere que nada restante e link antes do RemoveAll.
	for _, e := range entries {
		if isJunction(filepath.Join(server, e.Name())) {
			return fmt.Errorf("junction %s ainda existe; abortando a limpeza", e.Name())
		}
	}
	return os.RemoveAll(root)
}

func isJunction(p string) bool {
	p16, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(p16)
	return err == nil && attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o640)
}
