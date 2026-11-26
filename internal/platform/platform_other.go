//go:build !windows

package platform

const (
	// ServerBinary e o executavel do DayZ Server Linux.
	ServerBinary = "DayZServer"
	// SteamCMDBinary e o script do SteamCMD.
	SteamCMDBinary = "steamcmd.sh"
	// CaseInsensitiveFS indica que o sistema de arquivos padrao nao diferencia maiusculas.
	// Nomes do BattlEye no Linux em minusculas: a confirmar na rodada real da F4 (spec 14.1, fatia 4).
	// BattlEyeLib e a biblioteca do BattlEye em server/battleye.
	BattlEyeLib = "beserver_x64.so"
	// BattlEyeCfg e a configuracao gerada no -BEpath (spec §4.6).
	BattlEyeCfg = "beserver_x64.cfg"
	// CaseInsensitiveFS = false
)
