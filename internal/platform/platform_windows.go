//go:build windows

package platform

const (
	// ServerBinary e o executavel do DayZ Server.
	ServerBinary = "DayZServer_x64.exe"
	// SteamCMDBinary e o executavel do SteamCMD.
	SteamCMDBinary = "steamcmd.exe"
	// CaseInsensitiveFS indica que o sistema de arquivos padrao nao diferencia maiusculas (NTFS).
	// BattlEyeLib e a biblioteca do BattlEye em server/battleye.
	BattlEyeLib = "BEServer_x64.dll"
	// BattlEyeCfg e a configuracao gerada no -BEpath (spec §4.6).
	BattlEyeCfg = "BEServer_x64.cfg"
	// CaseInsensitiveFS = true
)
