<#
.SYNOPSIS
  Builds Termiyou on Windows. The Linux and macOS equivalent is scripts/build.sh
  and takes the same targets.

.DESCRIPTION
  Targets (default: desktop):
    web      server binary (browser UI) for linux, macos, windows on amd64 and arm64
    desktop  Windows desktop app (same as windows)
    windows  Windows desktop app
    android  Android debug APK (needs JDK 17, Android SDK and NDK)
    all      web, windows and android
  linux, macos and ios must be built on their own OS with scripts/build.sh.
  Output goes to dist\<target>\.

.EXAMPLE
  .\scripts\build.ps1                          # Windows desktop app
  .\scripts\build.ps1 windows -Sign -Trust     # build, sign with a self-signed certificate, trust it on this PC
  .\scripts\build.ps1 web, android -Version v0.1.0
  .\scripts\build.ps1 android -AndroidSdk D:\Android\Sdk
#>
param(
  [Parameter(Position = 0)]
  [ValidateSet("web", "desktop", "windows", "linux", "macos", "android", "ios", "all")]
  [string[]]$Target = @("desktop"),
  [string]$Version = "dev",
  [switch]$Sign,                 # sign the Windows exe with scripts\sign-selfsigned.ps1
  [switch]$Trust,                # with -Sign: also trust the certificate on this PC
  [string]$AndroidSdk = $(if ($env:ANDROID_HOME) { $env:ANDROID_HOME } elseif ($env:ANDROID_SDK_ROOT) { $env:ANDROID_SDK_ROOT } else { Join-Path $env:LOCALAPPDATA "Android\Sdk" })
)
$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
$dist = Join-Path $root "dist"
$ldflags = "-s -w -X main.version=$Version"

function Step($msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Need($cmd, $hint) {
  if (-not (Get-Command $cmd -ErrorAction SilentlyContinue)) { throw "'$cmd' not found. $hint" }
}
function Run {
  # Runs a native command and stops on a non-zero exit code.
  param([string]$Exe, [string[]]$Arguments)
  & $Exe @Arguments
  if ($LASTEXITCODE -ne 0) { throw "$Exe $($Arguments -join ' ') failed with exit code $LASTEXITCODE" }
}
function With-Env([hashtable]$vars, [scriptblock]$body) {
  # Sets environment variables for one block and restores them afterwards.
  $old = @{}
  foreach ($k in $vars.Keys) { $old[$k] = [Environment]::GetEnvironmentVariable($k); [Environment]::SetEnvironmentVariable($k, $vars[$k]) }
  try { & $body } finally { foreach ($k in $old.Keys) { [Environment]::SetEnvironmentVariable($k, $old[$k]) } }
}

function Build-Web {
  Need go "Install Go (version in go.mod) from https://go.dev/dl/"
  Step "Web server binaries"
  $out = Join-Path $dist "web"
  New-Item -ItemType Directory -Force $out | Out-Null
  foreach ($p in "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64") {
    $os, $arch = $p.Split("/")
    $ext = if ($os -eq "windows") { ".exe" } else { "" }
    $file = Join-Path $out "termiyou_${os}_${arch}$ext"
    With-Env @{ GOOS = $os; GOARCH = $arch; CGO_ENABLED = "0" } {
      Run go @("build", "-trimpath", "-ldflags", $ldflags, "-o", $file, ".")
    }
    Write-Host "built $file"
  }
}

function Build-Windows {
  Need go "Install Go (version in go.mod) from https://go.dev/dl/"
  Step "Windows desktop app"
  if (-not (Test-Path "cmd\termiyou-desktop\rsrc_windows_amd64.syso")) {
    Run go @("run", "./tools/genwinres", "-dir", "cmd/termiyou-desktop")
  }
  $outDir = Join-Path $dist "windows"
  New-Item -ItemType Directory -Force $outDir | Out-Null
  $out = Join-Path $outDir "termiyou-desktop.exe"
  With-Env @{ GOOS = "windows"; GOARCH = "amd64"; CGO_ENABLED = "0" } {
    Run go @("build", "-trimpath", "-ldflags", "$ldflags -H windowsgui", "-o", $out, "./cmd/termiyou-desktop")
  }
  Write-Host ("built {0} ({1:N1} MB)" -f $out, ((Get-Item $out).Length / 1MB))
  if ($Sign) {
    Step "Windows: sign (self-signed)"
    $signer = Join-Path $PSScriptRoot "sign-selfsigned.ps1"
    if ($Trust) { & $signer -File $out -CerOut (Join-Path $outDir "termiyou-selfsigned.cer") -Trust }
    else { & $signer -File $out -CerOut (Join-Path $outDir "termiyou-selfsigned.cer") }
  }
}

function Build-Android {
  Need go "Install Go (version in go.mod) from https://go.dev/dl/"
  Need java "Install JDK 17 and put it on PATH (or set JAVA_HOME)."
  if (-not (Test-Path $AndroidSdk)) { throw "Android SDK not found at $AndroidSdk. Use -AndroidSdk <path> or set ANDROID_HOME." }
  $env:ANDROID_HOME = $AndroidSdk
  $env:ANDROID_SDK_ROOT = $AndroidSdk
  $ndkRoot = Join-Path $AndroidSdk "ndk"
  $ndk = if (Test-Path $ndkRoot) { Get-ChildItem $ndkRoot -Directory | Sort-Object { [version]($_.Name -replace '[^0-9.].*$', '') } | Select-Object -Last 1 }
  if (-not $ndk) { throw "No NDK in $ndkRoot. Install one: sdkmanager `"ndk;26.1.10909125`"" }
  $env:ANDROID_NDK_HOME = $ndk.FullName
  Write-Host "SDK: $AndroidSdk`nNDK: $($ndk.FullName)"

  Step "Android: gomobile"
  # Append, not prepend: GOPATH\bin may hold an older go binary, which must
  # not shadow the Go version this build was started with.
  $env:PATH = $env:PATH + ";" + (Join-Path (& go env GOPATH) "bin")
  if (-not (Get-Command gomobile -ErrorAction SilentlyContinue)) {
    Run go @("install", "golang.org/x/mobile/cmd/gomobile@latest")
  }
  Run go @("get", "golang.org/x/mobile/bind")
  Run gomobile @("init")

  Step "Android: Go library (.aar)"
  New-Item -ItemType Directory -Force "android\app\libs" | Out-Null
  Run gomobile @("bind", "-target=android", "-androidapi", "24", "-ldflags=-s -w -X termiyou/embedded.Version=$Version", "-o", "android\app\libs\termiyou.aar", "./mobile")

  Step "Android: APK"
  # Gradle reads the SDK location from local.properties (git-ignored).
  "sdk.dir=" + ($AndroidSdk -replace '\\', '\\' -replace ':', '\:') | Set-Content (Join-Path $root "android\local.properties") -Encoding ASCII
  Push-Location "android"
  try {
    if (-not (Test-Path "gradlew.bat")) {
      Need gradle "Install Gradle 8.9+ once so the wrapper can be generated, or open android\ in Android Studio."
      Run gradle @("wrapper", "--gradle-version", "8.9")
    }
    Run .\gradlew.bat @("assembleDebug", "-PtermiyouVersion=$Version")
  } finally { Pop-Location }
  $outDir = Join-Path $dist "android"
  New-Item -ItemType Directory -Force $outDir | Out-Null
  Copy-Item (Join-Path $root "android\app\build\outputs\apk\debug\app-debug.apk") (Join-Path $outDir "termiyou-debug.apk") -Force
  Write-Host "built $(Join-Path $outDir 'termiyou-debug.apk')"
}

New-Item -ItemType Directory -Force $dist | Out-Null
foreach ($t in $Target) {
  switch ($t) {
    "web"     { Build-Web }
    "desktop" { Build-Windows }
    "windows" { Build-Windows }
    "android" { Build-Android }
    "all"     { Build-Web; Build-Windows; Build-Android }
    default   { throw "The $t target must be built on its own OS: run scripts/build.sh $t there." }
  }
}
Step "Done. Output in $dist"
