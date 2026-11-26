// Package platform concentra os nomes que mudam entre Windows e Linux (spec 14.1), para que
// nenhum outro pacote fixe "DayZServer_x64.exe" ou "steamcmd.exe" no codigo.
package platform

import (
	"path/filepath"
	"strings"
)

// ServerPath devolve o caminho do binario do servidor dentro da pasta server/ da instancia.
func ServerPath(root string) string { return filepath.Join(root, "server", ServerBinary) }

// BattlEyeActiveGlob casa as copias "_active_" que o servidor cria a cada boot.
func BattlEyeActiveGlob() string { return strings.TrimSuffix(BattlEyeCfg, ".cfg") + "_active_*.cfg" }
