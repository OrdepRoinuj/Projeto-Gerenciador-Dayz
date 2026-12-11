<#
.SYNOPSIS
  Compila localmente os binarios do ToxicLoopZ (ordd.exe e ord.exe) com -ldflags
  de versao e commit injetados automaticamente via Git (ADR-01 / ADR-03).

.DESCRIPTION
  Script exclusivamente de build local:
  - Compila a SPA em web/dist antes de embutir em ordd.exe (exceto com -SkipWebBuild).
  - Injeta -s -w -X main.version=... -X main.commit=... com CGO_ENABLED=0 e -trimpath.
  - Verifica --version e exibe resumo com tamanho e SHA256 de cada binario gerado.
  - NUNCA copia binarios para C:\Program Files\ToxicLoopZ\ nem interfere em
    ToxicLoopZDaemon ou DayZServer_x64.exe.

.PARAMETER Version
  Sobrescreve a deteccao automatica de versao via Git (sem espacos).

.PARAMETER OutDir
  Diretorio de saida para os binarios gerados. Padrao: raiz do repositorio.

.PARAMETER SkipWebBuild
  Pula 'npm --prefix web run build'. Exige que web/dist ja exista quando ordd.exe for compilado.

.PARAMETER OnlyOrdd
  Compila apenas ordd.exe (mutuamente exclusivo com -OnlyOrd).

.PARAMETER OnlyOrd
  Compila apenas ord.exe (mutuamente exclusivo com -OnlyOrdd).
#>
[CmdletBinding()]
param(
  [string]$Version = "",
  [string]$OutDir = ".",
  [switch]$SkipWebBuild,
  [switch]$OnlyOrdd,
  [switch]$OnlyOrd
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ($OnlyOrdd -and $OnlyOrd) {
  throw "Parametros -OnlyOrdd e -OnlyOrd sao mutuamente exclusivos."
}

$repoRoot = (Resolve-Path (Split-Path -Parent $PSScriptRoot)).Path

if (-not $PSBoundParameters.ContainsKey("OutDir")) {
  $resolvedOutDir = $repoRoot
} elseif ([System.IO.Path]::IsPathRooted($OutDir)) {
  $resolvedOutDir = [System.IO.Path]::GetFullPath($OutDir)
} else {
  $resolvedOutDir = [System.IO.Path]::GetFullPath((Join-Path (Get-Location).Path $OutDir))
}

if (-not (Test-Path -LiteralPath $resolvedOutDir)) {
  New-Item -ItemType Directory -Force -Path $resolvedOutDir | Out-Null
}

function Invoke-GitCapture {
  param(
    [Parameter(Mandatory = $true)]
    [string[]]$GitArgs
  )
  $prevEap = $ErrorActionPreference
  try {
    $ErrorActionPreference = "Continue"
    $output = & git -C $repoRoot @GitArgs 2>$null
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $prevEap
  }
  return [PSCustomObject]@{
    ExitCode = $code
    Output   = (($output | Out-String).Trim())
  }
}

# 1. Detectar commit e estado da arvore Git
$commitRes = Invoke-GitCapture -GitArgs @("rev-parse", "--short", "HEAD")
$shortCommit = if ($commitRes.ExitCode -eq 0 -and -not [string]::IsNullOrWhiteSpace($commitRes.Output)) {
  $commitRes.Output
} else {
  "none"
}

$porcelainRes = Invoke-GitCapture -GitArgs @("status", "--porcelain")
$isDirty = ($porcelainRes.ExitCode -eq 0 -and -not [string]::IsNullOrWhiteSpace($porcelainRes.Output))
$commitValue = if ($isDirty) { "$shortCommit-dirty" } else { $shortCommit }

# 2. Detectar ou validar versao
if (-not [string]::IsNullOrWhiteSpace($Version)) {
  $resolvedVersion = $Version.Trim()
  if ($resolvedVersion -match "\s") {
    throw "Parametro -Version invalido ('$Version'): nao pode conter espacos."
  }
  $versionSource = "override (-Version)"
} else {
  $exactTagRes = Invoke-GitCapture -GitArgs @("describe", "--tags", "--exact-match", "HEAD")
  if ($exactTagRes.ExitCode -eq 0 -and -not [string]::IsNullOrWhiteSpace($exactTagRes.Output)) {
    $resolvedVersion = $exactTagRes.Output
    $versionSource = "tag exata no HEAD"
  } else {
    $lastTagRes = Invoke-GitCapture -GitArgs @("describe", "--tags", "--abbrev=0")
    if ($lastTagRes.ExitCode -eq 0 -and -not [string]::IsNullOrWhiteSpace($lastTagRes.Output)) {
      $resolvedVersion = "$($lastTagRes.Output)-dev+$shortCommit"
      $versionSource = "fallback ultima tag ($($lastTagRes.Output))"
    } else {
      $resolvedVersion = "v1.0.0-alpha"
      $versionSource = "fallback padrao (sem tags no repositorio)"
    }
  }
}

$buildOrdd = -not $OnlyOrd
$buildOrd  = -not $OnlyOrdd

Write-Host "=== ToxicLoopZ Build Local (CGO_ENABLED=0) ===" -ForegroundColor Cyan
Write-Host "Repositorio : $repoRoot"
Write-Host "Saida       : $resolvedOutDir"
Write-Host "Versao      : $resolvedVersion [$versionSource]"
Write-Host "Commit      : $commitValue"
if ($isDirty) {
  Write-Warning "Arvore Git possui alteracoes nao commitadas; commit embutido marcado como '$commitValue'."
}

# 3. ADR-01: garantir web/dist atualizado antes de compilar ordd.exe
if ($buildOrdd) {
  $webDir = Join-Path $repoRoot "web"
  $webDistIndex = Join-Path $webDir "dist\index.html"
  if ($SkipWebBuild) {
    if (-not (Test-Path -LiteralPath $webDistIndex)) {
      throw "ADR-01: -SkipWebBuild informado, mas '$webDistIndex' nao existe. Execute sem -SkipWebBuild."
    }
    Write-Host "[1/3] Pulando build da UI (-SkipWebBuild); web/dist validado." -ForegroundColor Yellow
  } else {
    Write-Host "[1/3] Compilando UI (npm --prefix web run build)..." -ForegroundColor Cyan
    & npm --prefix $webDir run build
    if ($LASTEXITCODE -ne 0) {
      throw "Falha em 'npm --prefix web run build' (exit code $LASTEXITCODE)."
    }
  }
}

# 4. Compilar binarios Go puros (CGO_ENABLED=0) com -ldflags
$ldflags = "-s -w -X main.version=$resolvedVersion -X main.commit=$commitValue"
$hadCgo = Test-Path Env:CGO_ENABLED
$prevCgo = if ($hadCgo) { $env:CGO_ENABLED } else { $null }
$built = New-Object System.Collections.Generic.List[object]

Push-Location $repoRoot
try {
  $env:CGO_ENABLED = "0"

  if ($buildOrdd) {
    $orddOut = Join-Path $resolvedOutDir "ordd.exe"
    Write-Host "[2/3] Compilando ordd.exe..." -ForegroundColor Cyan
    & go build -trimpath -ldflags $ldflags -o $orddOut ./cmd/ordd
    if ($LASTEXITCODE -ne 0) {
      throw "Falha ao compilar ordd.exe (exit code $LASTEXITCODE)."
    }
    $verOut = ((& $orddOut --version) | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) {
      throw "Falha ao validar '$orddOut --version' (exit code $LASTEXITCODE)."
    }
    $fi = Get-Item -LiteralPath $orddOut
    $hash = (Get-FileHash -LiteralPath $orddOut -Algorithm SHA256).Hash
    $built.Add([PSCustomObject]@{
      Binario      = "ordd.exe"
      VersionOut   = $verOut
      TamanhoBytes = $fi.Length
      SHA256       = $hash
      Caminho      = $fi.FullName
    })
  }

  if ($buildOrd) {
    $ordOut = Join-Path $resolvedOutDir "ord.exe"
    Write-Host "[3/3] Compilando ord.exe..." -ForegroundColor Cyan
    & go build -trimpath -ldflags $ldflags -o $ordOut ./cmd/ord
    if ($LASTEXITCODE -ne 0) {
      throw "Falha ao compilar ord.exe (exit code $LASTEXITCODE)."
    }
    $verOut = ((& $ordOut --version) | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) {
      throw "Falha ao validar '$ordOut --version' (exit code $LASTEXITCODE)."
    }
    $fi = Get-Item -LiteralPath $ordOut
    $hash = (Get-FileHash -LiteralPath $ordOut -Algorithm SHA256).Hash
    $built.Add([PSCustomObject]@{
      Binario      = "ord.exe"
      VersionOut   = $verOut
      TamanhoBytes = $fi.Length
      SHA256       = $hash
      Caminho      = $fi.FullName
    })
  }
} finally {
  Pop-Location
  if ($hadCgo) {
    $env:CGO_ENABLED = $prevCgo
  } else {
    Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
  }
}

Write-Host ""
Write-Host "=== Verificacao Pos-Build ===" -ForegroundColor Green
foreach ($item in $built) {
  Write-Host "  $($item.Binario) --version => $($item.VersionOut)"
}
Write-Host ""
$built | Select-Object Binario, TamanhoBytes, SHA256, Caminho | Format-Table -AutoSize
