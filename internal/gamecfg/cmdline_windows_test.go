//go:build windows

package gamecfg_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
)

// A linha exata do CreateProcessW so faz sentido no Windows (caminhos com \ e aspas).

func TestLaunchBuildMatchesSpecOrder(t *testing.T) {
	cmd, err := gamecfg.Launch{
		Root: `C:\ToxicLoopZ\instances\chernarus_1`, GamePort: 2302, CPUCount: 4, LimitFPS: 200,
		Mods: []string{"@1559212036", "@1564026768"}, ServerMods: []string{"@local_server_tweaks"},
		ExtraFlags: []string{"-doLogs", "-adminLog", "-netLog", "-freezeCheck"},
	}.Build()
	require.NoError(t, err)

	want := `"C:\ToxicLoopZ\instances\chernarus_1\server\DayZServer_x64.exe" ` +
		`"-config=C:\ToxicLoopZ\instances\chernarus_1\configs\serverDZ.cfg" -port=2302 ` +
		`"-profiles=C:\ToxicLoopZ\instances\chernarus_1\profiles" "-BEpath=C:\ToxicLoopZ\instances\chernarus_1\battleye" ` +
		`-cpuCount=4 -limitFPS=200 "-mod=@1559212036;@1564026768" "-serverMod=@local_server_tweaks" ` +
		`"-par=C:\ToxicLoopZ\instances\chernarus_1\configs\launch_params.txt"`
	assert.Equal(t, want, cmd.CommandLine)
	assert.Equal(t, `C:\ToxicLoopZ\instances\chernarus_1\server`, cmd.Dir)
	assert.Equal(t, "-doLogs\r\n-adminLog\r\n-netLog\r\n-freezeCheck\r\n", string(cmd.ParContent))
}

func TestTrailingBackslashIsEscaped(t *testing.T) {
	cmd, err := gamecfg.Launch{Root: `C:\`, GamePort: 2302, CPUCount: 4, LimitFPS: 200}.Build()
	require.NoError(t, err)
	assert.Contains(t, cmd.CommandLine, `"-profiles=C:\profiles"`)
}
