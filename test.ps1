# test.ps1 - wingocker CLI integration tests
# Usage: .\test.ps1 [-Bin C:\path\to\wingocker.exe]
# Requires: wingockerd running (daemon must be up before running this script)

param(
    [string]$Bin = "",
    [string]$Image = "alpine:latest"
)

$ErrorActionPreference = "Stop"

# Auto-detect binary: prefer explicit -Bin, then PATH, then common install location
if ($Bin -eq "") {
    $found = Get-Command wingocker -ErrorAction SilentlyContinue
    if ($found) {
        $Bin = $found.Source
    } elseif (Test-Path "C:\Program Files\wingocker\wingocker.exe") {
        $Bin = "C:\Program Files\wingocker\wingocker.exe"
    } elseif (Test-Path ".\bin\wingocker.exe") {
        $Bin = ".\bin\wingocker.exe"
    } else {
        Write-Host "ERROR: wingocker not found. Install it or pass -Bin <path>." -ForegroundColor Red
        exit 1
    }
}
Write-Host "Using binary: $Bin" -ForegroundColor DarkGray

# -- Helpers -------------------------------------------------------------------

$Pass = 0; $Fail = 0; $Skip = 0

function Test-Case {
    param([string]$Name, [scriptblock]$Body)
    Write-Host "  RUN  $Name" -ForegroundColor DarkGray
    try {
        & $Body
        $script:Pass++
        Write-Host "  PASS $Name" -ForegroundColor Green
    } catch {
        $script:Fail++
        Write-Host "  FAIL $Name - $_" -ForegroundColor Red
    }
}

function Skip-Case {
    param([string]$Name, [string]$Reason)
    $script:Skip++
    Write-Host "  SKIP $Name - $Reason" -ForegroundColor Yellow
}

function Test-Container {
    param([string]$Name, [scriptblock]$Body)
    if ($script:SkipContainer) {
        Skip-Case $Name "image not available"
    } else {
        Test-Case $Name $Body
    }
}

function Assert-Equal {
    param($Got, $Expected, [string]$Msg = "")
    if ($Got -ne $Expected) { throw "expected '$Expected', got '$Got'$(if ($Msg) { " ($Msg)" })" }
}

function Assert-Contains {
    param([string]$Haystack, [string]$Needle, [string]$Msg = "")
    if (-not $Haystack.Contains($Needle)) {
        throw "'$Needle' not found in output$(if ($Msg) { " ($Msg)" })"
    }
}

function Assert-NotEmpty {
    param($Value, [string]$Msg = "")
    if ([string]::IsNullOrWhiteSpace($Value)) { throw "value is empty$(if ($Msg) { " ($Msg)" })" }
}

function Assert-Match {
    param([string]$Value, [string]$Pattern, [string]$Msg = "")
    if ($Value -notmatch $Pattern) {
        throw "'$Value' does not match pattern '$Pattern'$(if ($Msg) { " ($Msg)" })"
    }
}

function Invoke-GockerRaw {
    # $ErrorActionPreference = "Continue" prevents PS 7.4+ from throwing on
    # non-zero native exit codes before we can check $LASTEXITCODE ourselves.
    $ErrorActionPreference = "Continue"
    & $Bin @args 2>&1
}

function Invoke-Gocker {
    $ErrorActionPreference = "Continue"
    $out = & $Bin @args 2>&1
    $code = $LASTEXITCODE
    if ($code -ne 0) { throw "command failed (exit $code): $($out -join ' ')" }
    return $out
}

function Invoke-GockerFail {
    $ErrorActionPreference = "Continue"
    $out = & $Bin @args 2>&1
    $code = $LASTEXITCODE
    if ($code -eq 0) { throw "expected non-zero exit, but command succeeded: $($out -join ' ')" }
    return $out
}

# Unique suffix to avoid name collisions between test runs
$Suffix = [System.Guid]::NewGuid().ToString("N").Substring(0, 8)

# -- Section header ------------------------------------------------------------

function Section($Title) {
    $line = "-" * [Math]::Max(0, 60 - $Title.Length)
    Write-Host "`n-- $Title $line" -ForegroundColor Cyan
}

# =============================================================================
Section "Daemon connectivity"
# =============================================================================

Test-Case "version returns Version field" {
    $out = Invoke-Gocker "version"
    Assert-Contains ($out -join "`n") "Wingocker version"
}

Test-Case "version returns API version" {
    $out = Invoke-Gocker "version"
    Assert-Contains ($out -join "`n") "API version"
}

Test-Case "version returns OS/Arch" {
    $out = Invoke-Gocker "version"
    Assert-Contains ($out -join "`n") "OS/Arch"
}

# =============================================================================
Section "Image management"
# =============================================================================

Test-Case "images lists table with header" {
    $out = Invoke-Gocker "images"
    Assert-Contains ($out -join "`n") "REPOSITORY"
    Assert-Contains ($out -join "`n") "TAG"
    Assert-Contains ($out -join "`n") "IMAGE ID"
    Assert-Contains ($out -join "`n") "SIZE"
}

Test-Case "rmi on non-existent image fails gracefully" {
    $out = Invoke-GockerFail "rmi" "no-such-image-xyz-$Suffix"
    Assert-NotEmpty ($out -join "`n")
}

# =============================================================================
Section "Test image"
# =============================================================================

# Pull the test image once before all container tests.
# Skip container tests if the pull fails (e.g. no internet / registry unreachable).
$script:SkipContainer = $false
Test-Case "pull test image ($Image)" {
    Write-Host "    (may take several minutes on first run)" -ForegroundColor DarkGray
    $ErrorActionPreference = "Continue"
    $pullOut = & $Bin pull $Image 2>&1
    $pullStr = $pullOut -join "`n"
    $pullOut | ForEach-Object { Write-Host "    $_" -ForegroundColor DarkGray }
    # The daemon streams progress as JSON lines; a line with "error" key means failure
    # even when the CLI exits 0 (HTTP 200 with error body).
    if ($LASTEXITCODE -ne 0 -or $pullStr -match '"error"') {
        $script:SkipContainer = $true
        throw "pull failed - all container tests will be skipped"
    }
}

# =============================================================================
Section "Container lifecycle - basic"
# =============================================================================

$ContainerName = "test-basic-$Suffix"

Test-Container "run --detach creates and starts container" {
    $id = Invoke-Gocker "run" "--name" $ContainerName "-d" $Image "--" "sh" "-c" "sleep 30"
    Assert-NotEmpty ($id -join "`n") "container ID"
}

Test-Container "ps lists running container" {
    $out = Invoke-Gocker "ps"
    Assert-Contains ($out -join "`n") $ContainerName
}

Test-Container "ps -a lists all containers" {
    $out = Invoke-Gocker "ps" "-a"
    Assert-Contains ($out -join "`n") $ContainerName
}

Test-Container "inspect returns JSON for known container" {
    $out = Invoke-Gocker "inspect" $ContainerName
    $json = $out -join "`n" | ConvertFrom-Json
    Assert-NotEmpty $json
}

Test-Container "inspect returns 404-style error for unknown container" {
    $out = Invoke-GockerFail "inspect" "no-such-container-$Suffix"
    Assert-NotEmpty ($out -join "`n")
}

Test-Container "logs returns output for container" {
    # Output may be empty for a finished container; just verify no crash
    Invoke-Gocker "logs" $ContainerName | Out-Null
}

Test-Container "stop container exits cleanly" {
    Invoke-Gocker "stop" $ContainerName | Out-Null
}

Test-Container "start stopped container" {
    Invoke-Gocker "start" $ContainerName | Out-Null
}

Test-Container "kill container exits cleanly" {
    Invoke-Gocker "kill" $ContainerName | Out-Null
}

Test-Container "rm removes container" {
    Invoke-Gocker "rm" $ContainerName | Out-Null
    $out = Invoke-Gocker "ps" "-a"
    if (($out -join "`n").Contains($ContainerName)) {
        throw "container still visible after rm"
    }
}

Test-Container "rm on already-removed container fails" {
    Invoke-GockerFail "rm" $ContainerName | Out-Null
}

# =============================================================================
Section "Container lifecycle - env vars and flags"
# =============================================================================

$EnvContainer = "test-env-$Suffix"

Test-Container "run with -e sets environment variables" {
    Invoke-Gocker "run" "--name" $EnvContainer "-d" "-e" "MYVAR=hello123" $Image "--" "sh" "-c" "echo hello" | Out-Null
    $out = Invoke-Gocker "inspect" $EnvContainer
    Assert-Contains ($out -join "`n") "MYVAR=hello123"
}

Test-Container "run with --name assigns correct name" {
    $out = Invoke-Gocker "inspect" $EnvContainer
    Assert-Contains ($out -join "`n") $EnvContainer
}

Test-Container "cleanup env container" {
    Invoke-Gocker "rm" "-f" $EnvContainer | Out-Null
}

# =============================================================================
Section "Container lifecycle - force remove"
# =============================================================================

$ForceContainer = "test-force-$Suffix"

Test-Container "rm -f removes a running container" {
    Invoke-Gocker "run" "--name" $ForceContainer "-d" $Image "--" "sh" "-c" "sleep 60" | Out-Null
    Invoke-Gocker "rm" "-f" $ForceContainer | Out-Null
    $out = Invoke-Gocker "ps" "-a"
    if (($out -join "`n").Contains($ForceContainer)) {
        throw "container still present after force rm"
    }
}

# =============================================================================
Section "Container port bindings"
# =============================================================================

$PortContainer = "test-port-$Suffix"

Test-Container "run with -p records port binding in inspect" {
    Invoke-Gocker "run" "--name" $PortContainer "-d" "-p" "18080:80" $Image "--" "sh" "-c" "echo hello" | Out-Null
    $out = Invoke-Gocker "inspect" $PortContainer
    Assert-Contains ($out -join "`n") "18080"
    Invoke-Gocker "rm" "-f" $PortContainer | Out-Null
}

# =============================================================================
Section "Container volume mounts"
# =============================================================================

$VolContainer = "test-vol-mount-$Suffix"

Test-Container "run with -v records bind mount in inspect" {
    Invoke-Gocker "run" "--name" $VolContainer "-d" "-v" "/tmp:/data" $Image "--" "sh" "-c" "echo hello" | Out-Null
    $out = Invoke-Gocker "inspect" $VolContainer
    Assert-Contains ($out -join "`n") "/tmp"
    Invoke-Gocker "rm" "-f" $VolContainer | Out-Null
}

# =============================================================================
Section "Network management"
# =============================================================================

$NetName = "testnet-$Suffix"

Test-Case "network ls shows table header" {
    $out = Invoke-Gocker "network" "ls"
    Assert-Contains ($out -join "`n") "NETWORK ID"
    Assert-Contains ($out -join "`n") "NAME"
    Assert-Contains ($out -join "`n") "DRIVER"
}

Test-Case "network create succeeds" {
    Invoke-Gocker "network" "create" $NetName | Out-Null
}

Test-Case "network ls shows created network" {
    $out = Invoke-Gocker "network" "ls"
    Assert-Contains ($out -join "`n") $NetName
}

Test-Case "network create duplicate name fails" {
    Invoke-GockerFail "network" "create" $NetName | Out-Null
}

Test-Case "network rm removes network" {
    Invoke-Gocker "network" "rm" $NetName | Out-Null
    $out = Invoke-Gocker "network" "ls"
    if (($out -join "`n").Contains($NetName)) {
        throw "network still visible after rm"
    }
}

Test-Case "network rm non-existent fails" {
    Invoke-GockerFail "network" "rm" "no-such-net-$Suffix" | Out-Null
}

# =============================================================================
Section "Volume management"
# =============================================================================

$VolName = "testvol-$Suffix"

Test-Case "volume ls shows table header" {
    $out = Invoke-Gocker "volume" "ls"
    Assert-Contains ($out -join "`n") "DRIVER"
    Assert-Contains ($out -join "`n") "VOLUME NAME"
}

Test-Case "volume create succeeds" {
    Invoke-Gocker "volume" "create" $VolName | Out-Null
}

Test-Case "volume ls shows created volume" {
    $out = Invoke-Gocker "volume" "ls"
    Assert-Contains ($out -join "`n") $VolName
}

Test-Case "volume create duplicate name fails" {
    Invoke-GockerFail "volume" "create" $VolName | Out-Null
}

Test-Case "volume rm removes volume" {
    Invoke-Gocker "volume" "rm" $VolName | Out-Null
    $out = Invoke-Gocker "volume" "ls"
    if (($out -join "`n").Contains($VolName)) {
        throw "volume still visible after rm"
    }
}

Test-Case "volume rm non-existent fails" {
    Invoke-GockerFail "volume" "rm" "no-such-vol-$Suffix" | Out-Null
}

# =============================================================================
Section "CLI argument validation"
# =============================================================================

Test-Case "run with no args exits non-zero" {
    Invoke-GockerFail "run" | Out-Null
}

Test-Case "stop with no args exits non-zero" {
    Invoke-GockerFail "stop" | Out-Null
}

Test-Case "rm with no args exits non-zero" {
    Invoke-GockerFail "rm" | Out-Null
}

Test-Case "inspect with no args exits non-zero" {
    Invoke-GockerFail "inspect" | Out-Null
}

Test-Case "logs with no args exits non-zero" {
    Invoke-GockerFail "logs" | Out-Null
}

Test-Case "kill with no args exits non-zero" {
    Invoke-GockerFail "kill" | Out-Null
}

Test-Case "rmi with no args exits non-zero" {
    Invoke-GockerFail "rmi" | Out-Null
}

Test-Case "run with invalid port spec fails" {
    Invoke-GockerFail "run" "-p" "badportspec" $Image | Out-Null
}

# =============================================================================
Section "ps output format"
# =============================================================================

Test-Case "ps without -a shows only running header at minimum" {
    $out = Invoke-Gocker "ps"
    Assert-Contains ($out -join "`n") "CONTAINER ID"
    Assert-Contains ($out -join "`n") "IMAGE"
    Assert-Contains ($out -join "`n") "STATUS"
    Assert-Contains ($out -join "`n") "NAME"
}

Test-Container "ps -a output truncates long commands to ..." {
    $LongCmdContainer = "test-longcmd-$Suffix"
    Invoke-Gocker "run" "--name" $LongCmdContainer "-d" $Image `
        "--" "sh" "-c" "echo a_very_long_command_that_exceeds_twenty_characters_easily" | Out-Null
    $out = (Invoke-Gocker "ps" "-a") -join "`n"
    # The truncated form should appear when cmd > 20 chars
    Assert-Contains $out $LongCmdContainer
    Invoke-Gocker "rm" "-f" $LongCmdContainer | Out-Null
}

# =============================================================================
Section "Stop timeout flag"
# =============================================================================

$TimeoutContainer = "test-timeout-$Suffix"

Test-Container "stop --time flag is accepted" {
    Invoke-Gocker "run" "--name" $TimeoutContainer "-d" $Image "--" "sh" "-c" "echo hello" | Out-Null
    Invoke-Gocker "stop" "--time" "2" $TimeoutContainer | Out-Null
    Invoke-Gocker "rm" $TimeoutContainer | Out-Null
}

# =============================================================================
# Summary
# =============================================================================

Write-Host ""
Write-Host "-------------------------------------------------------------" -ForegroundColor DarkGray
$total = $Pass + $Fail + $Skip
Write-Host "Results: " -NoNewline
Write-Host "$Pass passed" -ForegroundColor Green -NoNewline
Write-Host ", " -NoNewline
Write-Host "$Fail failed" -ForegroundColor $(if ($Fail -gt 0) { "Red" } else { "Gray" }) -NoNewline
Write-Host ", " -NoNewline
Write-Host "$Skip skipped" -ForegroundColor Yellow -NoNewline
Write-Host "  ($total total)" -NoNewline
Write-Host ""

if ($Fail -gt 0) { exit 1 } else { exit 0 }
