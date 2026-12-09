//go:build windows

package servicecontrol_test

import (
	"syscall"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
)

func parseWinCommandLine(t *testing.T, cmdLine string) []string {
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

func TestBuildRestartSelfCommandLineHandlesTrailingBackslashAndSpaces(t *testing.T) {
	exe := `C:\Program Files\ToxicLoopZ\ordd.exe`
	dataDir := `C:\ToxicLoopZ Data\`
	cfgFile := `C:\ToxicLoopZ Configs\dir with space\ord.toml`

	cmdLine := servicecontrol.BuildRestartSelfCommandLine(exe, 4242, dataDir, cfgFile)
	args := parseWinCommandLine(t, cmdLine)

	assert.Equal(t, []string{
		exe,
		"service",
		"restart-self",
		"--wait-pid",
		"4242",
		"--data-dir",
		dataDir,
		"--config",
		cfgFile,
	}, args)
}

func TestBuildRestartSelfCommandLineOmitsOptionalFlags(t *testing.T) {
	exe := `C:\ToxicLoopZ\ordd.exe`
	cmdLine := servicecontrol.BuildRestartSelfCommandLine(exe, 99, "", "")
	args := parseWinCommandLine(t, cmdLine)

	assert.Equal(t, []string{exe, "service", "restart-self", "--wait-pid", "99"}, args)
}
