param(
    [string]$OutAar = "",
    [string]$CopyTo = "",
    [int]$AndroidApi = 26,
    [switch]$Quest,
    [switch]$TestBridge,
    [string]$JavaHome
)

$ErrorActionPreference = "Stop"

# Keep the two gomobile runtimes in separate AARs. Each APK loads only one.
if ($TestBridge -and -not $Quest) { throw "-TestBridge requires -Quest." }
if ($Quest) {
    $package = "./src/client/questbridge"
    $bindFlags = @("-tags=headless_bridge")
    if (-not $OutAar) { $OutAar = "./bin/android/questbridge.aar" }
} else {
    $package = "./src/client/mobile"
    $bindFlags = @()
    if (-not $OutAar) { $OutAar = "./bin/android/vrmclient.aar" }
}

# Ensure Go and GOPATH/bin are on PATH
if (-not (Get-Command go -ErrorAction SilentlyContinue) -and (Test-Path "C:\Program Files\Go\bin\go.exe")) {
    $env:PATH = "C:\Program Files\Go\bin;" + $env:PATH
}
$gopath = (go env GOPATH).Trim()
if ($gopath) {
    $goBin = Join-Path $gopath "bin"
    if ((Test-Path $goBin) -and -not ($env:PATH -split ';' | Where-Object { $_ -eq $goBin })) {
        $env:PATH = "$goBin;" + $env:PATH
    }
}

if (-not (Get-Command gomobile -ErrorAction SilentlyContinue)) {
    throw "gomobile not found in PATH. Run: go install golang.org/x/mobile/cmd/gomobile@latest"
}
if (-not (Get-Command gobind -ErrorAction SilentlyContinue)) {
    throw "gobind not found in PATH. Run: go install golang.org/x/mobile/cmd/gobind@latest"
}

# Prefer JDK 21 or 17 if available because javac -source/-target 1.8 in gomobile fails on newer JDKs (e.g. JDK 25)
$jdkCandidates = @(
    "C:\Program Files\Microsoft\jdk-21*",
    "C:\Program Files\Eclipse Adoptium\jdk-21*",
    "C:\Program Files\Java\jdk-21*",
    "C:\Program Files\Microsoft\jdk-17*",
    "C:\Program Files\Eclipse Adoptium\jdk-17*",
    "C:\Program Files\Java\jdk-17*"
)
if ($JavaHome) {
    if (-not (Test-Path -LiteralPath (Join-Path $JavaHome "bin\javac.exe"))) {
        throw "JDK not found in $JavaHome."
    }
    $jdkCandidates = @($JavaHome)
}
foreach ($pattern in $jdkCandidates) {
    $found = Get-Item -Path $pattern -ErrorAction SilentlyContinue | Sort-Object Name -Descending | Select-Object -First 1
    if ($found -and (Test-Path (Join-Path $found.FullName "bin\javac.exe"))) {
        $env:JAVA_HOME = $found.FullName
        $env:PATH = (Join-Path $found.FullName "bin") + ";" + $env:PATH
        break
    }
}

# Auto-detect ANDROID_HOME and ANDROID_NDK_HOME if unset
if (-not $env:ANDROID_HOME -or -not (Test-Path $env:ANDROID_HOME)) {
    foreach ($candidate in @($env:ANDROID_SDK_ROOT, "E:\AndroidSDK", (Join-Path $env:LOCALAPPDATA "Android\Sdk"))) {
        if ($candidate -and (Test-Path $candidate)) {
            $env:ANDROID_HOME = $candidate
            break
        }
    }
}
if (-not $env:ANDROID_HOME -or -not (Test-Path $env:ANDROID_HOME)) {
    throw "ANDROID_HOME not found. Set ANDROID_HOME to your Android SDK directory."
}

if (-not $env:ANDROID_NDK_HOME -or -not (Test-Path $env:ANDROID_NDK_HOME)) {
    $ndkRoot = Join-Path $env:ANDROID_HOME "ndk"
    if (Test-Path $ndkRoot) {
        $latestNdk = Get-ChildItem -Path $ndkRoot -Directory | Sort-Object Name -Descending | Select-Object -First 1
        if ($latestNdk) {
            $env:ANDROID_NDK_HOME = $latestNdk.FullName
        }
    }
}
if (-not $env:ANDROID_NDK_HOME -or -not (Test-Path $env:ANDROID_NDK_HOME)) {
    throw "ANDROID_NDK_HOME not found under $env:ANDROID_HOME\ndk."
}

$root = Resolve-Path (Join-Path $PSScriptRoot "..")
Push-Location $root
try {
    $resolvedOut = if ([System.IO.Path]::IsPathRooted($OutAar)) { $OutAar } else { Join-Path $root $OutAar }
    $outDir = Split-Path -Parent $resolvedOut
    New-Item -ItemType Directory -Force $outDir | Out-Null

    if ($TestBridge) {
        go test -count=1 -tags=headless_bridge -v $package
        if ($LASTEXITCODE -ne 0) { throw "Quest bridge integration test failed." }
    }

    Write-Host "==> JAVA_HOME: $env:JAVA_HOME" -ForegroundColor DarkGray
    Write-Host "==> ANDROID_HOME: $env:ANDROID_HOME" -ForegroundColor DarkGray
    Write-Host "==> ANDROID_NDK_HOME: $env:ANDROID_NDK_HOME" -ForegroundColor DarkGray
    Write-Host "==> Building Android AAR ($resolvedOut)..." -ForegroundColor Cyan

    gomobile bind `
        -target=android/arm64 `
        -androidapi $AndroidApi `
        -ldflags="-s -w" `
        -o $resolvedOut `
        @bindFlags $package

    if ($LASTEXITCODE -ne 0) {
        throw "gomobile bind failed with exit code $LASTEXITCODE"
    }

    if ($CopyTo) {
        $copyDir = Split-Path -Parent $CopyTo
        if ($copyDir) {
            New-Item -ItemType Directory -Force $copyDir | Out-Null
        }
        Copy-Item -Force $resolvedOut $CopyTo
        Write-Host "==> Copied AAR to: $CopyTo" -ForegroundColor Green
    }

    Get-Item $resolvedOut | Select-Object FullName, Length, LastWriteTime
}
finally {
    Pop-Location
}
