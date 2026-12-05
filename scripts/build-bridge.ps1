$ErrorActionPreference = "Stop"

$env:CGO_ENABLED = "0"
if (-not (Get-Command go -ErrorAction SilentlyContinue) -and (Test-Path "C:\Program Files\Go\bin\go.exe")) {
    $env:PATH = "C:\Program Files\Go\bin;" + $env:PATH
}

$root = Resolve-Path (Join-Path $PSScriptRoot "..")
$binClientDir = Join-Path $root "bin\client"
New-Item -ItemType Directory -Force $binClientDir | Out-Null

$outExe = Join-Path $binClientDir "vrm-bridge.exe"

Push-Location $root
Write-Host "==> Building bin/client/vrm-bridge.exe (headless Sidecar, CGO_ENABLED=0)..." -ForegroundColor Cyan
go build -tags headless_bridge -o $outExe ./src/client/cmd/bridge
Pop-Location

$godotDir = "E:\github\VRMLanGodot"
if (Test-Path $godotDir) {
    $godotBinDir = Join-Path $godotDir "bin"
    New-Item -ItemType Directory -Force $godotBinDir | Out-Null
    Copy-Item -Force $outExe (Join-Path $godotBinDir "vrm-bridge.exe")
    Write-Host "==> Synced vrm-bridge.exe to $godotBinDir" -ForegroundColor Green
}

Get-Item $outExe | Select-Object DirectoryName, Name, Length, LastWriteTime
