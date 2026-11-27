$ErrorActionPreference = "Stop"

$env:CGO_ENABLED = "0"
if (-not (Get-Command go -ErrorAction SilentlyContinue) -and (Test-Path "C:\Program Files\Go\bin\go.exe")) {
    $env:PATH = "C:\Program Files\Go\bin;" + $env:PATH
}

Write-Host "==> Building Desktop frontend..." -ForegroundColor Cyan
Push-Location (Join-Path $PSScriptRoot "..\src\client\desktop\frontend")
bun run build
Pop-Location

$root = Resolve-Path (Join-Path $PSScriptRoot "..")
$binDir = Join-Path $root "bin"
New-Item -ItemType Directory -Force $binDir | Out-Null

Push-Location $root
Write-Host "==> Building vrm-server.exe (CLI headless)..." -ForegroundColor Cyan
go build -o (Join-Path $binDir "vrm-server.exe") ./src/server/cmd/headless

Write-Host "==> Building vrm-server-ui.exe (MyGo Native UI, no console window)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui" -o (Join-Path $binDir "vrm-server-ui.exe") ./src/server/cmd/desktop

Write-Host "==> Building vrm-client-desktop.exe (MyGo WebUI, no console window)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui" -o (Join-Path $binDir "vrm-client-desktop.exe") ./src/client/desktop

Write-Host "==> Building vrm-bot.exe (Headless AI/Load-test client)..." -ForegroundColor Cyan
go build -o (Join-Path $binDir "vrm-bot.exe") ./src/client/headless
Pop-Location

Write-Host "==> Build complete:" -ForegroundColor Green
Get-ChildItem (Join-Path $binDir "*.exe")
