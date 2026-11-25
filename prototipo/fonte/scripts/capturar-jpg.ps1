# Captura as telas estáticas do protótipo em JPG (1440 px de largura) com o Chrome headless.
# Uso (na pasta prototipo\fonte\scripts):  .\capturar-jpg.ps1
param(
  [string]$Prototipo = (Resolve-Path "$PSScriptRoot\..\..").Path,
  [string]$Chrome = "C:\Program Files\Google\Chrome\Application\chrome.exe",
  [int]$Qualidade = 92
)
Add-Type -AssemblyName System.Drawing
$tmp = Join-Path $env:TEMP "toxicloopz-capturas"
New-Item -ItemType Directory -Force $tmp | Out-Null
$codec = [System.Drawing.Imaging.ImageCodecInfo]::GetImageEncoders() | Where-Object { $_.MimeType -eq 'image/jpeg' }
$ep = New-Object System.Drawing.Imaging.EncoderParameters 1
$ep.Param[0] = New-Object System.Drawing.Imaging.EncoderParameter ([System.Drawing.Imaging.Encoder]::Quality, [long]$Qualidade)

# h = altura final de cada captura (a tela da instância é mais baixa que as demais)
$telas = @(
  @{ n = "index";      f = "ToxicLoopZ-visao-geral.jpg";      h = 1240 },
  @{ n = "index-menu"; f = "ToxicLoopZ-menu-aberto.jpg";      h = 1240 },
  @{ n = "instancia";  f = "ToxicLoopZ-instancia.jpg";        h = 1181 },
  @{ n = "conteudo";   f = "ToxicLoopZ-editor-conteudo.jpg";  h = 1240 }
)
foreach ($t in $telas) {
  $png = Join-Path $tmp "$($t.n).png"
  Remove-Item $png -ErrorAction SilentlyContinue
  $url = ([Uri](Join-Path $Prototipo "$($t.n).html")).AbsoluteUri
  Start-Process -FilePath $Chrome -Wait -WindowStyle Hidden -ArgumentList @(
    "--headless=new", "--disable-gpu", "--hide-scrollbars", "--no-first-run",
    "--user-data-dir=$tmp\perfil", "--window-size=1440,1240", "--virtual-time-budget=8000",
    "--screenshot=$png", $url)
  $img = New-Object System.Drawing.Bitmap $png
  $crop = $img.Clone((New-Object System.Drawing.Rectangle 0, 0, 1440, $t.h), $img.PixelFormat)
  $crop.Save((Join-Path $Prototipo $t.f), $codec, $ep)
  $crop.Dispose(); $img.Dispose()
  "{0}: 1440x{1}" -f $t.f, $t.h
}
