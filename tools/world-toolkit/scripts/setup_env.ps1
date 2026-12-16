<#
.SYNOPSIS
    Install Python conversion environment and (optionally) official PICO CLI & Spatial Editor on Windows.
.DESCRIPTION
    1. Creates an isolated Python virtual environment at world-toolkit/.venv and installs usd-core, numpy, Pillow.
    2. With -WithPico, follows the official PICO CLI installation guide:
       - Verifies Node.js >= 20 and Git
       - Runs: npm install -g @picoxr/pico-cli
       - With -InstallEditor, runs: pico-cli editor install -y
.EXAMPLE
    powershell -ExecutionPolicy Bypass -File scripts\setup_env.ps1
    powershell -ExecutionPolicy Bypass -File scripts\setup_env.ps1 -WithPico -InstallEditor
#>
param(
    [switch]$WithPico,
    [switch]$InstallEditor,
    [switch]$SkipPython
)

$ErrorActionPreference = "Stop"
$toolkitRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$venvDir = Join-Path $toolkitRoot ".venv"
$reqFile = Join-Path $toolkitRoot "requirements.txt"

Write-Host "=== GoXRealm World Toolkit Setup (Windows) ===" -ForegroundColor Cyan
Write-Host "Toolkit root: $toolkitRoot"

if (-not $SkipPython) {
    $uv = Get-Command uv -ErrorAction SilentlyContinue
    $py = Get-Command python -ErrorAction SilentlyContinue
    if (-not $py) { $py = Get-Command py -ErrorAction SilentlyContinue }

    if ($uv) {
        Write-Host "`n[1/2] Creating/updating isolated Python venv with uv..." -ForegroundColor Cyan
        if (-not (Test-Path (Join-Path $venvDir "Scripts\python.exe"))) {
            uv venv $venvDir
        }
        uv pip install --python (Join-Path $venvDir "Scripts\python.exe") -r $reqFile
    } elseif ($py) {
        Write-Host "`n[1/2] Creating/updating isolated Python venv with python -m venv..." -ForegroundColor Cyan
        $pyExe = $py.Source
        $pyArgs = @()
        if ($py.Name -ieq "py.exe") { $pyArgs = @("-3") }
        if (-not (Test-Path (Join-Path $venvDir "Scripts\python.exe"))) {
            & $pyExe @pyArgs -m venv $venvDir
        }
        $venvPy = Join-Path $venvDir "Scripts\python.exe"
        & $venvPy -m pip install --upgrade pip
        & $venvPy -m pip install -r $reqFile
    } else {
        Write-Error "未检测到 Python 或 uv。请先安装 Python 3.10~3.12（https://www.python.org/downloads/）或 uv，然后重新执行本脚本。"
    }
    Write-Host "Python USD->GLB 依赖已安装至 $venvDir" -ForegroundColor Green
}

if ($WithPico -or $InstallEditor) {
    Write-Host "`n[2/2] Installing official PICO CLI (@picoxr/pico-cli)..." -ForegroundColor Cyan
    $node = Get-Command node -ErrorAction SilentlyContinue
    $npm = Get-Command npm -ErrorAction SilentlyContinue
    $git = Get-Command git -ErrorAction SilentlyContinue

    if (-not $node -or -not $npm) {
        Write-Error "官方 PICO CLI 需要 Node.js >= 20（含 npm）。请先安装 Node.js 20+（https://nodejs.org/）后重试。"
    }
    $nodeVer = (& node --version).Trim()
    if ($nodeVer -match '^v(\d+)\.') {
        $major = [int]$Matches[1]
        if ($major -lt 20) {
            Write-Error "当前 Node.js 版本为 $nodeVer，官方 PICO CLI 要求 Node.js >= 20。"
        }
    }
    if (-not $git) {
        Write-Warning "未检测到 Git，官方 PICO CLI 建议安装 Git（https://git-scm.com/）。"
    }

    npm install -g @picoxr/pico-cli
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "Verifying pico-cli version:" -ForegroundColor Cyan
    pico-cli --version

    if ($InstallEditor) {
        Write-Host "`nInstalling PICO Spatial Editor (includes spatialbundle)..." -ForegroundColor Cyan
        pico-cli editor install -y
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        pico-cli editor doctor --format plain
    } else {
        Write-Host "`n提示：如需编译 PICO .bundle，请继续运行：" -ForegroundColor Yellow
        Write-Host "  pico-cli setup" -ForegroundColor Yellow
        Write-Host "  pico-cli editor install -y" -ForegroundColor Yellow
    }
}

Write-Host "`n=== Running check_env.py ===" -ForegroundColor Cyan
$checkPy = Join-Path $venvDir "Scripts\python.exe"
if (-not (Test-Path $checkPy)) { $checkPy = "python" }
& $checkPy (Join-Path $PSScriptRoot "check_env.py")
