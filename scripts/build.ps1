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
$binServerDir = Join-Path $root "bin\server"
$binClientDir = Join-Path $root "bin\client"
New-Item -ItemType Directory -Force $binServerDir | Out-Null
New-Item -ItemType Directory -Force $binClientDir | Out-Null

Push-Location $root
Write-Host "==> Building bin/server/vrm-server.exe (CLI headless)..." -ForegroundColor Cyan
go build -o (Join-Path $binServerDir "vrm-server.exe") ./src/server/cmd/headless

Write-Host "==> Building bin/server/vrm-server-ui.exe (MyGo Native UI, no console window)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui" -o (Join-Path $binServerDir "vrm-server-ui.exe") ./src/server/cmd/desktop

Write-Host "==> Building bin/client/vrm-client-desktop.exe (MyGo WebUI, no console window)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui" -o (Join-Path $binClientDir "vrm-client-desktop.exe") ./src/client/cmd/desktop

Write-Host "==> Building bin/client/vrm-bot.exe (Standalone AI Bot WebUI, no console window)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui" -o (Join-Path $binClientDir "vrm-bot.exe") ./src/client/cmd/bot
Pop-Location

$toolkitSrc = Join-Path $root "tools\world-toolkit"
$toolkitDst = Join-Path $binServerDir "world-toolkit"
if (Test-Path $toolkitSrc) {
    Write-Host "==> Bundling world-toolkit into $toolkitDst..." -ForegroundColor Cyan
    if (Test-Path $toolkitDst) {
        Remove-Item -Recurse -Force $toolkitDst
    }
    New-Item -ItemType Directory -Force $toolkitDst | Out-Null
    Get-ChildItem -Path $toolkitSrc -Recurse -Force | Where-Object {
        $_.FullName -notmatch '\\(\.venv|__pycache__|\.pytest_cache)(\\|$)' -and $_.Extension -notin @('.pyc', '.pyo')
    } | ForEach-Object {
        $rel = $_.FullName.Substring($toolkitSrc.Length).TrimStart('\', '/')
        $target = Join-Path $toolkitDst $rel
        if ($_.PSIsContainer) {
            New-Item -ItemType Directory -Force $target | Out-Null
        } else {
            New-Item -ItemType Directory -Force (Split-Path $target -Parent) | Out-Null
            Copy-Item -Force $_.FullName $target
        }
    }
}

Write-Host "==> Build complete:" -ForegroundColor Green
Get-ChildItem -Path $binServerDir, $binClientDir -Filter "*.exe" | Select-Object DirectoryName, Name, Length, LastWriteTime
