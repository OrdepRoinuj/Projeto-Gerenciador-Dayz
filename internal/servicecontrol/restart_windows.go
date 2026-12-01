//go:build windows

package servicecontrol

import (
	"fmt"
	"path/filepath"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
)

// SpawnRestartSelf lanca o helper destacado "ordd service restart-self --wait-pid <pid>"
// com --data-dir (e --config, se definido) e stdin/stdout/stderr em NUL (spec §3.2).
func SpawnRestartSelf(exe string, pid int, dataDir, configFile string) error {
	cmdLine := fmt.Sprintf(`"%s" service restart-self --wait-pid %d`, exe, pid)
	if dataDir != "" {
		cmdLine += fmt.Sprintf(` --data-dir "%s"`, dataDir)
	}
	if configFile != "" {
		cmdLine += fmt.Sprintf(` --config "%s"`, configFile)
	}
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
// e reinicia o servico (ate 3 retentativas).
func RunRestartSelf(waitPID int) error {
	return service.RestartSelf(waitPID)
}
