package gamecfg_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
)

func baseCfg() gamecfg.ServerDZ {
	return gamecfg.ServerDZ{
		Hostname: `DIE "Deer Isle" #1`, AdminPassword: "adm", MaxPlayers: 60, InstanceID: 1,
		VerifySignatures: 2, ServerTime: "SystemTime", TimeAccel: 4, NightAccel: 8,
		SteamQueryPort: 27016, MissionFolder: "ord.deerisle",
	}
}

func TestServerDZRender(t *testing.T) {
	c := baseCfg()
	c.TimeAccel = 1.5
	c.ExtraJSON = `{"disableVoN": true, "vonCodecQuality": 20, "motd": "Bem-vindo", "lightingConfig": 0}`
	out, err := c.Render()
	require.NoError(t, err)
	s := string(out)

	assert.Contains(t, s, "hostname = \"DIE \"\"Deer Isle\"\" #1\";\r\n", "aspas internas sao dobradas")
	assert.Contains(t, s, "password = \"\";\r\n", "sem senha gera string vazia")
	assert.Contains(t, s, "serverTimeAcceleration = 1.5;\r\n")
	assert.Contains(t, s, "steamQueryPort = 27016;\r\n")
	assert.Contains(t, s, "instanceId = 1;\r\n")
	assert.Contains(t, s, "disableVoN = 1;\r\n", "booleano vira 1/0")
	assert.Contains(t, s, "motd = \"Bem-vindo\";\r\n")
	assert.Contains(t, s, "class Missions\r\n{\r\n\tclass DayZ\r\n\t{\r\n\t\ttemplate = \"ord.deerisle\";\r\n\t};\r\n};\r\n")
	assert.Equal(t, 1, strings.Count(s, "class Missions"))

	// extras em ordem alfabetica: saida deterministica
	assert.Less(t, strings.Index(s, "disableVoN"), strings.Index(s, "lightingConfig"))
	assert.Less(t, strings.Index(s, "lightingConfig"), strings.Index(s, "motd"))

	again, err := c.Render()
	require.NoError(t, err)
	assert.Equal(t, out, again)
}

func TestServerDZRejectsManagedAndComplexExtras(t *testing.T) {
	for _, extra := range []string{
		`{"STEAMQUERYPORT": 1}`,      // chave gerenciada, em qualquer caixa
		`{"hostname": "x"}`,          // chave gerenciada
		`{"class": "Missions"}`,      // tentativa de bloco
		`{"x": {"y": 1}}`,            // so escalares
		`{"x": [1, 2]}`,              // so escalares
		`{"bad key": 1}`,             // nao e identificador
		`{"motd": "linha1\nlinha2"}`, // quebra de linha
		`[1]`,                        // nao e objeto
		`{"a": 1} {"b": 2}`,          // lixo depois do objeto
	} {
		c := baseCfg()
		c.ExtraJSON = extra
		_, err := c.Render()
		require.ErrorIs(t, err, gamecfg.ErrInvalid, extra)
	}
}

func TestServerDZValidation(t *testing.T) {
	c := baseCfg()
	c.MissionFolder = `..\..\x`
	c.MaxPlayers = 0
	_, err := c.Render()
	require.ErrorIs(t, err, gamecfg.ErrInvalid)
	assert.Contains(t, err.Error(), "maxPlayers")
	assert.Contains(t, err.Error(), "missao")
}

func TestBattlEyeRender(t *testing.T) {
	out, err := gamecfg.BattlEye{RConPassword: "Abc123", RConPort: 2310, GamePort: 2302}.Render()
	require.NoError(t, err)
	assert.Equal(t, "RConPassword Abc123\r\nRConIP 127.0.0.1\r\nRConPort 2310\r\nRestrictRCon 0\r\n", string(out))
}

func TestBattlEyeValidation(t *testing.T) {
	cases := map[string]gamecfg.BattlEye{
		"senha vazia":      {RConPort: 2310, GamePort: 2302},
		"senha com espaco": {RConPassword: "a b", RConPort: 2310, GamePort: 2302},
		"porta do jogo":    {RConPassword: "x", RConPort: 2302, GamePort: 2302},
		"faixa do motor":   {RConPassword: "x", RConPort: 2306, GamePort: 2302},
		"porta invalida":   {RConPassword: "x", RConPort: 70000, GamePort: 2302},
	}
	for name, c := range cases {
		_, err := c.Render()
		require.ErrorIs(t, err, gamecfg.ErrInvalid, name)
	}
}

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

func TestLaunchOmitsEmptyParts(t *testing.T) {
	cmd, err := gamecfg.Launch{Root: `C:\ord\x`, GamePort: 2402, CPUCount: 2, LimitFPS: 60}.Build()
	require.NoError(t, err)
	assert.NotContains(t, cmd.CommandLine, "-mod=")
	assert.NotContains(t, cmd.CommandLine, "-serverMod=")
	assert.NotContains(t, cmd.CommandLine, "-par=")
	assert.Empty(t, cmd.ParPath)
	assert.Nil(t, cmd.ParContent)
}

func TestExtraFlagsValidation(t *testing.T) {
	require.NoError(t, gamecfg.ValidateExtraFlags([]string{"-doLogs", "-adminLog", "-netLog", "-freezeCheck", "-filePatching"}))

	for _, f := range []string{
		"-config=x.cfg", "-PORT=2302", "-BEpath=C:\\x", "-mod=@1", "-serverMod=@2", "-cpuCount=4",
		"-limitFPS=60", "-par=x.txt", "-mission=C:\\m", "-profiles=p",
		"-foo=C:\\bar", "-foo=a/b", "-queryPort=27016", "semtraco", "-", "-x y",
	} {
		require.ErrorIs(t, gamecfg.ValidateExtraFlags([]string{f}), gamecfg.ErrInvalid, f)
	}
}

func TestLaunchValidation(t *testing.T) {
	_, err := gamecfg.Launch{Root: `relativo\x`, GamePort: 2302, CPUCount: 4, LimitFPS: 200}.Build()
	require.ErrorIs(t, err, gamecfg.ErrInvalid)

	_, err = gamecfg.Launch{Root: `C:\x`, GamePort: 2302, CPUCount: 4, LimitFPS: 200,
		Mods: []string{"@1", "@1"}}.Build()
	require.ErrorIs(t, err, gamecfg.ErrInvalid, "mod repetido")

	_, err = gamecfg.Launch{Root: `C:\x`, GamePort: 2302, CPUCount: 4, LimitFPS: 200,
		Mods: []string{"@a;@b"}}.Build()
	require.ErrorIs(t, err, gamecfg.ErrInvalid, "separador dentro do nome")
}

func TestCommandLineLimit(t *testing.T) {
	mods := make([]string, 0, 3000)
	for i := range 3000 {
		mods = append(mods, "@"+strings.Repeat("9", 10)+string(rune('a'+i%26))+strings.Repeat("x", i%7)+"_"+itoa(i))
	}
	_, err := gamecfg.Launch{Root: `C:\x`, GamePort: 2302, CPUCount: 4, LimitFPS: 200, Mods: mods}.Build()
	require.ErrorIs(t, err, gamecfg.ErrCommandLineTooLong)
}

func TestTrailingBackslashIsEscaped(t *testing.T) {
	cmd, err := gamecfg.Launch{Root: `C:\`, GamePort: 2302, CPUCount: 4, LimitFPS: 200}.Build()
	require.NoError(t, err)
	assert.Contains(t, cmd.CommandLine, `"-profiles=C:\profiles"`)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}
