# Spikes S-8 (RConIP 127.0.0.1), S-6 (tempo de readiness) e observacao do S-4 (autoatualizacao do BattlEye no -BEpath).
# Sobe um servidor DayZ vanilla isolado em C:\Dayz\Temp\ord-spike, sem tocar nas instancias do OmegaManager.
# Uso:  .\spike-rcon-ready.ps1 [-Server <pasta do DayZServer>] [-Mods "@a;@b"] [-Mission <pasta>] [-KeepRunning]
param(
  [string]$Server  = 'C:\Dayz\OmegaManager\steamcmd\steamapps\common\DayZServer',
  [string]$Root    = 'C:\Dayz\Temp\ord-spike',
  [string]$Mission = '',              # vazio = copia dayzOffline.chernarusplus do servidor
  [string]$Mods    = '',              # ex.: "@CF;@VPPAdminTools" (caminhos relativos ao servidor ou absolutos)
  [string]$ServerMods = '',           # -serverMod=
  [int]$GamePort   = 2402,
  [int]$QueryPort  = 27116,
  [int]$RconPort   = 2410,
  [int]$TimeoutSec = 600,
  [switch]$KeepRunning,
  [switch]$SkipDllCopy,             # nao copia a DLL (testa se o proprio DayZ a coloca no BEpath)
  [switch]$DefaultBEpath            # usa <profiles>\BattlEye sem passar -BEpath (como o OmegaManager)
)
$ErrorActionPreference = 'Stop'

# ---------- utilitarios ----------
$crcTable = [long[]]::new(256)
for ($i = 0; $i -lt 256; $i++) { [long]$c = $i; for ($k = 0; $k -lt 8; $k++) { if ($c -band 1) { $c = 3988292384L -bxor ($c -shr 1) } else { $c = $c -shr 1 } }; $crcTable[$i] = $c }
function Get-Crc32([byte[]]$d) { [long]$c = 4294967295L; foreach ($b in $d) { $c = $crcTable[($c -bxor $b) -band 0xFF] -bxor ($c -shr 8) }; [uint32]($c -bxor 4294967295L) }
function Test-RconLogin([string]$ip, [int]$port, [string]$pw) {
  $payload = [byte[]](@(0xFF, 0x00) + [Text.Encoding]::ASCII.GetBytes($pw))
  $pkt = [byte[]](@(0x42, 0x45) + [BitConverter]::GetBytes((Get-Crc32 $payload)) + $payload)
  $u = [Net.Sockets.UdpClient]::new(); $u.Client.ReceiveTimeout = 1500
  try { [void]$u.Send($pkt, $pkt.Length, $ip, $port); $ep = $null; $r = $u.Receive([ref]$ep)
        if ($r.Length -ge 9 -and $r[7] -eq 0x00) { return [int]$r[8] } ; return -2 }   # 1 = aceito, 0 = senha recusada
  catch { return -1 } finally { $u.Close() }                                           # -1 = sem resposta
}

function Test-A2S([string]$ip, [int]$port) {
  $req = [byte[]](@(0xFF,0xFF,0xFF,0xFF,0x54) + [Text.Encoding]::ASCII.GetBytes("Source Engine Query") + @(0))
  $u = [Net.Sockets.UdpClient]::new(); $u.Client.ReceiveTimeout = 1500
  try { [void]$u.Send($req, $req.Length, $ip, $port); $ep = $null; $r = $u.Receive([ref]$ep)
        if ($r[4] -eq 0x41) { $req2 = [byte[]]($req + $r[5..8]); [void]$u.Send($req2, $req2.Length, $ip, $port); $r = $u.Receive([ref]$ep) }
        return ($r[4] -eq 0x49) }
  catch { return $false } finally { $u.Close() }
}

function Get-DllInfo($p) {
  if (-not (Test-Path $p)) { return 'ausente' }
  $b = [IO.File]::ReadAllBytes($p); $pe = [BitConverter]::ToInt32($b, 0x3C); $ts = [BitConverter]::ToUInt32($b, $pe + 8)
  "sha256={0} pe_time={1:s} mtime={2:s} size={3}" -f (Get-FileHash $p).Hash.Substring(0,16), [DateTimeOffset]::FromUnixTimeSeconds($ts).UtcDateTime, (Get-Item $p).LastWriteTime, $b.Length
}

# ---------- preparacao ----------
if (-not (Test-Path (Join-Path $Server 'DayZServer_x64.exe'))) { throw "Nao achei DayZServer_x64.exe em $Server" }
if (Get-NetUDPEndpoint -LocalPort $GamePort,($GamePort+2),$QueryPort,$RconPort -ErrorAction SilentlyContinue) { throw "Alguma porta do spike ja esta em uso" }

# Raiz de servidor isolada: arquivos do topo copiados, pastas como junctions para a instalacao,
# e mpmissions proprio (o -mission= abre um modo de teste que encerra sozinho, entao usamos template).
$srv = "$Root\server"
$bePath = if ($DefaultBEpath) { "$Root\profiles\BattlEye" } else { "$Root\battleye" }
New-Item -ItemType Directory -Force "$Root\profiles", $bePath, "$srv\mpmissions" | Out-Null
Get-ChildItem $Server -Force | Where-Object { $_.Name -notin 'mpmissions','profiles','storage_1','logs','backups','changes' } | ForEach-Object {
  $dst = Join-Path $srv $_.Name
  if (Test-Path $dst) { return }
  if ($_.PSIsContainer) { New-Item -ItemType Junction -Path $dst -Target $_.FullName | Out-Null } else { Copy-Item $_.FullName $dst }
}
if (-not $Mission) { $Mission = "$Server\mpmissions\dayzOffline.chernarusplus" }
$template = Split-Path $Mission -Leaf
if (-not (Test-Path "$srv\mpmissions\$template")) { Copy-Item $Mission "$srv\mpmissions" -Recurse }
$exe = Join-Path $srv 'DayZServer_x64.exe'
Get-ChildItem $bePath -Filter 'BEServer_x64_active_*.cfg' -ErrorAction SilentlyContinue | Remove-Item
$dllSrc = Join-Path $Server 'battleye\BEServer_x64.dll'; $dllDst = "$bePath\BEServer_x64.dll"
if ($SkipDllCopy) { Remove-Item $dllDst -ErrorAction SilentlyContinue } elseif (-not (Test-Path $dllDst)) { Copy-Item $dllSrc $dllDst }

$pw = -join ((48..57) + (65..90) + (97..122) | Get-Random -Count 24 | ForEach-Object { [char]$_ })
Set-Content "$bePath\BEServer_x64.cfg" -Encoding ascii -Value @("RConPassword $pw", "RConIP 127.0.0.1", "RConPort $RconPort", "RestrictRCon 0")
# Parte do serverDZ.cfg de exemplo que vem com o servidor e troca so o necessario.
$cfg = Get-Content (Join-Path $Server 'serverDZ.cfg') | Where-Object { $_ -notmatch '^\s*steamQueryPort\s*=' } | ForEach-Object {
  $_ -replace '^(\s*hostname\s*=\s*)".*?"', '$1"ord-spike (teste local)"' `
     -replace '^(\s*password\s*=\s*)".*?"', '$1"spike"' `
     -replace '^(\s*passwordAdmin\s*=\s*)".*?"', '$1""' `
     -replace '^(\s*maxPlayers\s*=\s*)\d+', '${1}4' `
     -replace '(template\s*=\s*)".*?"', "`$1`"$template`""
}
Set-Content "$Root\serverDZ.cfg" -Encoding ascii -Value (@("steamQueryPort = $QueryPort;") + $cfg)

$lanIp = (Get-NetIPAddress -AddressFamily IPv4 | Where-Object { $_.IPAddress -notlike '127.*' -and $_.IPAddress -notlike '169.254.*' -and $_.PrefixOrigin -ne 'WellKnown' } | Select-Object -First 1).IPAddress
$dllBefore = Get-DllInfo $dllDst

$argv = @("`"-config=$Root\serverDZ.cfg`"", "-port=$GamePort", "`"-profiles=$Root\profiles`"",
          "-doLogs", "-adminLog", "-freezeCheck")
if (-not $DefaultBEpath) { $argv += "`"-BEpath=$bePath`"" }
if ($Mods) { $argv += "`"-mod=$Mods`"" }
if ($ServerMods) { $argv += "`"-serverMod=$ServerMods`"" }

# ---------- boot ----------
"Iniciando servidor isolado (portas game $GamePort, query $QueryPort, rcon $RconPort)..."
$t0 = Get-Date
$proc = Start-Process -FilePath $exe -ArgumentList $argv -WorkingDirectory $srv -WindowStyle Minimized -PassThru
$tRcon = $null; $tA2s = $null; $rconEndpoint = $null
while (((Get-Date) - $t0).TotalSeconds -lt $TimeoutSec -and -not $proc.HasExited) {
  Start-Sleep -Milliseconds 1000
  $eps = Get-NetUDPEndpoint -OwningProcess $proc.Id -ErrorAction SilentlyContinue
  if (-not $rconEndpoint) { $rconEndpoint = $eps | Where-Object LocalPort -eq $RconPort | Select-Object -First 1 }
  if (-not $tRcon -and $rconEndpoint -and (Test-RconLogin '127.0.0.1' $RconPort $pw) -eq 1) { $tRcon = ((Get-Date) - $t0).TotalSeconds }
  if (-not $tA2s -and (Test-A2S '127.0.0.1' $QueryPort)) { $tA2s = ((Get-Date) - $t0).TotalSeconds }
  if ($tRcon -and $tA2s) { break }
}

# ---------- resultado ----------
$eps = Get-NetUDPEndpoint -OwningProcess $proc.Id -ErrorAction SilentlyContinue | Sort-Object LocalPort
$lanRcon = if ($lanIp) { Test-RconLogin $lanIp $RconPort $pw } else { 'sem IP de LAN' }
$report = @(
  "=== Spike ToxicLoopZ $(Get-Date -Format s) ===",
  "Servidor: $exe ($((Get-Item $exe).VersionInfo.FileVersion))",
  "Mods: $(if ($Mods) { $Mods } else { '(vanilla)' })",
  "Processo encerrou sozinho: $($proc.HasExited)",
  "",
  "[S-8] Endpoints UDP do PID $($proc.Id):",
  ($eps | ForEach-Object { "  {0}:{1}" -f $_.LocalAddress, $_.LocalPort }),
  "  RCon ligado em: $(if ($rconEndpoint) { $rconEndpoint.LocalAddress } else { 'nao apareceu' })",
  "  Login RCon via 127.0.0.1: $(if ($tRcon) { 'aceito' } else { 'falhou' })",
  "  Login RCon via LAN ($lanIp): $lanRcon   (1 = aceito, 0 = recusado, -1 = sem resposta)",
  "",
  "[S-6] Readiness desde o start:",
  "  RCon aceito em: $(if ($tRcon) { '{0:N1} s' -f $tRcon } else { 'timeout' })",
  "  A2S respondeu em: $(if ($tA2s) { '{0:N1} s' -f $tA2s } else { 'timeout' })",
  "",
  "[S-4] BEServer_x64.dll",
  "  origem (server\battleye): $(Get-DllInfo $dllSrc)",
  "  -BEpath antes do boot:    $dllBefore",
  "  -BEpath depois do boot:   $(Get-DllInfo $dllDst)",
  "  arquivos no -BEpath:      $((Get-ChildItem $bePath -File | Select-Object -Expand Name) -join ', ')"
)
$report | Tee-Object -FilePath "$Root\resultado-$(Get-Date -Format yyyyMMdd-HHmmss).txt"

if (-not $KeepRunning -and -not $proc.HasExited) { Stop-Process -Id $proc.Id -Force; "Servidor de teste encerrado." }
