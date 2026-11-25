# Spike S-5: o SteamCMD reescreve arquivos do Workshop no lugar ou grava um arquivo novo e renomeia?
# Mede o FileId do NTFS de cada arquivo antes e depois de um update/validate de mod.
#   - FileId igual e conteudo mudou  -> reescrita no lugar  (hardlink cache->depot seria corrompido: manter a proibicao)
#   - FileId novo                    -> arquivo novo + rename (hardlink seria seguro)
#
# Uso:
#   1. .\spike-s5-workshop.ps1 -Mode Snapshot              (antes de atualizar os mods)
#   2. Atualize os mods pelo OmegaManager / SteamCMD (um update real, ou "workshop_download_item 221100 <id> validate"
#      depois de editar um arquivo do mod para forcar a regravacao)
#   3. .\spike-s5-workshop.ps1 -Mode Compare
param(
  [ValidateSet('Snapshot','Compare')][string]$Mode = 'Snapshot',
  [string]$Content = 'C:\Dayz\OmegaManager\steamcmd\steamapps\workshop\content\221100',
  [string]$State   = 'C:\Dayz\Temp\ord-spike\s5-snapshot.csv'
)
$ErrorActionPreference = 'Stop'
Add-Type @'
using System; using System.IO; using System.Runtime.InteropServices; using Microsoft.Win32.SafeHandles;
public static class FileIdent {
  // FILETIME tem alinhamento de 4 bytes: usar pares de uint (com long o struct desalinhava e lia os campos errados)
  [StructLayout(LayoutKind.Sequential)] struct BHFI { public uint a, cLo, cHi, lLo, lHi, wLo, wHi, vol, sizeHi, sizeLo, links, idxHi, idxLo; }
  [DllImport("kernel32.dll", SetLastError=true)] static extern bool GetFileInformationByHandle(SafeFileHandle h, out BHFI i);
  public static string Get(string p) {
    using (var fs = new FileStream(p, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete)) {
      BHFI i; if (!GetFileInformationByHandle(fs.SafeFileHandle, out i)) return "?";
      return string.Format("{0:X8}-{1:X8}{2:X8}-{3}", i.vol, i.idxHi, i.idxLo, i.links);
    }
  }
}
'@
$big = 1MB   # hash so dos arquivos ate 1 MB para ser rapido; os maiores usam tamanho + mtime
function Get-Rows {
  Get-ChildItem $Content -Recurse -File | ForEach-Object {
    [pscustomobject]@{ Path = $_.FullName.Substring($Content.Length + 1); FileId = [FileIdent]::Get($_.FullName)
      Size = $_.Length; MTime = $_.LastWriteTimeUtc.ToString('o')
      Sha = if ($_.Length -le $big) { (Get-FileHash $_.FullName -Algorithm SHA1).Hash } else { '' } }
  }
}
if ($Mode -eq 'Snapshot') {
  New-Item -ItemType Directory -Force (Split-Path $State) | Out-Null
  $rows = Get-Rows; $rows | Export-Csv $State -NoTypeInformation -Encoding utf8
  "Snapshot de $($rows.Count) arquivos salvo em $State. Atualize os mods e rode com -Mode Compare."
  return
}
$old = @{}; Import-Csv $State | ForEach-Object { $old[$_.Path] = $_ }
$now = Get-Rows
$changed = foreach ($r in $now) {
  $o = $old[$r.Path]; if (-not $o) { continue }
  if ($o.Size -ne "$($r.Size)" -or $o.MTime -ne $r.MTime -or $o.Sha -ne $r.Sha) {
    [pscustomobject]@{ Path = $r.Path; MesmoFileId = ($o.FileId -eq $r.FileId); Antes = $o.FileId; Depois = $r.FileId }
  }
}
$new = ($now | Where-Object { -not $old.ContainsKey($_.Path) }).Count
"Arquivos alterados: $(@($changed).Count)   novos: $new"
if (@($changed).Count -eq 0) { "Nenhum arquivo mudou. Rode de novo depois de um update real (ou de um validate apos editar um arquivo)."; return }
$inPlace = @($changed | Where-Object MesmoFileId).Count
"  reescritos no lugar (mesmo FileId): $inPlace"
"  substituidos por arquivo novo (FileId novo): $(@($changed).Count - $inPlace)"
$changed | Select-Object -First 20 | Format-Table -AutoSize | Out-String -Width 220
if ($inPlace -gt 0) { "CONCLUSAO: o SteamCMD reescreve no lugar -> manter a proibicao de hardlinks cache->depot." }
else { "CONCLUSAO: o SteamCMD grava arquivo novo + rename -> hardlinks cache->depot seriam seguros." }
