//go:build windows

package firewall

import (
	"context"
	"os/exec"
)

// listScript le, so para leitura, as regras amarradas a DayZServer_x64.exe pelo objeto COM
// HNetCfg.FwPolicy2: valores numericos (independentes do idioma) e ~0,5 s, contra ~90 s dos cmdlets
// Get-NetFirewall* em maquinas com centenas de regras.
const listScript = `$ErrorActionPreference='SilentlyContinue'
$out = foreach ($x in (New-Object -ComObject HNetCfg.FwPolicy2).Rules) {
  if ($x.ApplicationName -notlike '*DayZServer_x64.exe') { continue }
  $lp = [string]$x.LocalPorts; if ($lp -eq '' -or $lp -eq '*') { $lp = 'Any' }
  [pscustomobject]@{ Name=[string]$x.Name; Program=[string]$x.ApplicationName;
    Action=$(if ($x.Action -eq 1) {'Allow'} else {'Block'}); Direction=$(if ($x.Direction -eq 1) {'Inbound'} else {'Outbound'});
    Enabled=$(if ($x.Enabled) {'True'} else {'False'}); LocalPort=$lp }
}
@($out) | ConvertTo-Json -Compress`

// ListAppRules le as regras de DayZServer_x64.exe sem precisar de elevacao.
func ListAppRules(ctx context.Context) ([]AppRule, error) {
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", listScript).Output()
	if err != nil {
		return nil, err
	}
	return ParseAppRules(out)
}
