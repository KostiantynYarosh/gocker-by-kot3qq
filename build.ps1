# build.ps1 - wingocker build script for PowerShell
# Usage: .\build.ps1

$ErrorActionPreference = "Stop"
$BinDir   = "bin"
$EmbedDir = "cmd\wingocker-installer\embedded"

function Step($msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Ok($msg)   { Write-Host " OK  $msg" -ForegroundColor Green }
function Fail($msg) { Write-Host "FAIL $msg" -ForegroundColor Red; exit 1 }

# 1. Create necessary directories
New-Item -Force -ItemType Directory $BinDir | Out-Null
New-Item -Force -ItemType Directory $EmbedDir | Out-Null

# 2. Build Daemon (Windows)
# -H windowsgui: no console window - daemon runs silently in the background
Step "Building wingockerd.exe (Windows daemon)..."
go build -ldflags="-s -w -H windowsgui" -o "$BinDir\wingockerd.exe" .\cmd\wingockerd
if ($LASTEXITCODE -ne 0) { Fail "wingockerd.exe build failed" }
Ok "$BinDir\wingockerd.exe"

# 3. Build CLI (Windows)
Step "Building wingocker.exe (CLI)..."
go build -ldflags="-s -w" -o "$BinDir\wingocker.exe" .\cmd\wingocker
if ($LASTEXITCODE -ne 0) { Fail "wingocker.exe build failed" }
Ok "$BinDir\wingocker.exe"

# 4. Cross-compile Agent (Linux/amd64)
Step "Cross-compiling wingocker-agent (Linux/amd64)..."
$env:GOOS = "linux"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
go build -ldflags="-s -w" -o "$BinDir\wingocker-agent" .\cmd\wingocker-agent
$code = $LASTEXITCODE
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
if ($code -ne 0) { Fail "wingocker-agent build failed" }
Ok "$BinDir\wingocker-agent"

# 5. Prepare Embedded Binaries
Step "Copying binaries into embedded directory..."
Copy-Item "$BinDir\wingockerd.exe"   "$EmbedDir\wingockerd.exe"
Copy-Item "$BinDir\wingocker.exe"    "$EmbedDir\wingocker.exe"
Copy-Item "$BinDir\wingocker-agent"  "$EmbedDir\wingocker-agent"
Ok "Binaries embedded."

# 6. Final Installer Build
Step "Building wingocker-installer.exe..."
go build -ldflags="-s -w" -o "$BinDir\wingocker-installer.exe" .\cmd\wingocker-installer
if ($LASTEXITCODE -ne 0) { Fail "wingocker-installer.exe build failed" }
Ok "$BinDir\wingocker-installer.exe"

Write-Host "`nDone! Distribute this single file:" -ForegroundColor Yellow
Write-Host "  $BinDir\wingocker-installer.exe" -ForegroundColor Yellow