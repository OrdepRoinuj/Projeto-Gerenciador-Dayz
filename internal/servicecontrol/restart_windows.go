//go:build windows

package servicecontrol

import (
	"fmt"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
)

// BuildRestartSelfCommandLine monta de forma segura a linha de comando do helper restart-self
// usando windows.ComposeCommandLine, evitando quebra quando caminhos terminam em '\'.
func BuildRestartSelfCommandLine(exe string, pid int, dataDir, configFile string) string {
	args := []string{exe, "service", "restart-self", "--wait-pid", strconv.Itoa(pid)}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if configFile != "" {
		args = append(args, "--config", configFile)
	}
	return windows.ComposeCommandLine(args)
}

// SpawnRestartSelf lanca o helper destacado "ordd service restart-self --wait-pid <pid>"
// com --data-dir (e --config, se definido) e stdin/stdout/stderr em NUL (spec §3.2).
func SpawnRestartSelf(exe string, pid int, dataDir, configFile string) error {
	cmdLine := BuildRestartSelfCommandLine(exe, pid, dataDir, configFile)
	res, err := proc.Spawn(proc.SpawnSpec{
		Exe:         exe,
		CommandLine: cmdLine,
		Dir:         filepath.Dir(exe),
	})
	if err != nil {
		return fmt.Errorf("servicecontrol: lancando restart-self: %w", err)
	}
	res.Process.Close()
	return nil
}

// RunRestartSelf solicita parada limpa no SCM, aguarda SERVICE_STOPPED + termino de waitPID
// e reinicia o servico dentro da janela de 120 s (M2).
func RunRestartSelf(waitPID int) error {
	return service.RestartSelf(waitPID)
}
