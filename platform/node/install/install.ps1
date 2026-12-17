# Installs the FullStacked CLI on Windows, no Node.js needed:
#
#   irm https://files.fullstacked.org/install.ps1 | iex
#
# Options, as variables before the same command or as parameters of the script:
#
#   $env:FULLSTACKED_BETA = 1             the latest beta (default: the latest stable release)
#   $env:FULLSTACKED_VERSION = "1.0.2-1950"   a given version
#   $env:FULLSTACKED_NO_MODIFY_PATH = 1   don't add the CLI to the user's PATH (CI, agents)
#   & ([scriptblock]::Create((irm https://files.fullstacked.org/install.ps1))) -Beta
#
# FULLSTACKED_INSTALL moves the folder (default %LOCALAPPDATA%\fullstacked). Each version is kept
# in <folder>\versions\<V>, <folder>\bin\fullstacked.cmd runs the last one installed. Running
# this again updates. To uninstall, delete the folder and its bin from the user's PATH.
#
# The CLI's node.exe carries the Node.js project's signature; the FullStacked core and its
# binding (fullstacked.dll, binding.node) are not signed yet.

param(
    [switch]$Beta,
    [string]$Version = $env:FULLSTACKED_VERSION,
    [switch]$NoModifyPath
)

$ErrorActionPreference = "Stop"
# Windows PowerShell's progress bar slows downloads down many times
$ProgressPreference = "SilentlyContinue"

$download = if ($env:FULLSTACKED_DOWNLOAD) { $env:FULLSTACKED_DOWNLOAD } else { "https://files.fullstacked.org" }
$dir = if ($env:FULLSTACKED_INSTALL) { $env:FULLSTACKED_INSTALL } else { Join-Path $env:LOCALAPPDATA "fullstacked" }
if ($env:FULLSTACKED_BETA) { $Beta = $true }
if ($env:FULLSTACKED_NO_MODIFY_PATH) { $NoModifyPath = $true }

# 1. The platform: the OS's, not this PowerShell's (an x64 PowerShell runs emulated on arm64)
$osArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
try {
    $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
} catch {}
$arch = switch ($osArch) {
    { $_ -in "X64", "AMD64" } { "x64" }
    "Arm64" { "arm64" }
    default { throw "$osArch isn't supported: x64 and arm64 only" }
}
$target = "win32-$arch"

# 2. The version
if (-not $Version) {
    $channel = if ($Beta) { "beta" } else { "release" }
    $Version = (Invoke-RestMethod -UseBasicParsing "$download/releases/$channel.txt").Trim()
    # the CLI ships from 1.0.2 on: a stable release before it has no archive
    if ($channel -eq "release") {
        try {
            Invoke-WebRequest -UseBasicParsing -Method Head "$download/releases/$Version/fullstacked-cli-$Version-$target.zip.sha256" | Out-Null
        } catch {
            Write-Host "FullStacked $Version has no CLI archive: installing the latest beta"
            $Version = (Invoke-RestMethod -UseBasicParsing "$download/releases/beta.txt").Trim()
        }
    }
}
if ($Version -notmatch '^[0-9A-Za-z.-]+$') { throw "invalid version '$Version'" }

# 3. Download and check
$name = "fullstacked-cli-$Version-$target"
$url = "$download/releases/$Version/$name.zip"
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("fullstacked-" + [System.Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    Write-Host "Installing FullStacked CLI $Version ($target)"
    $zip = Join-Path $tmp "$name.zip"
    Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $zip
    $expected = ((Invoke-RestMethod -UseBasicParsing "$url.sha256").Trim() -split '\s+')[0]
    $actual = (Get-FileHash -Algorithm SHA256 $zip).Hash.ToLower()
    if ($actual -ne $expected) {
        throw "$name.zip doesn't match its checksum (expected $expected, got $actual)"
    }

    # 4. Unpack into versions\<V>, then point bin\fullstacked.cmd at it
    Expand-Archive -Path $zip -DestinationPath $tmp
    $versions = Join-Path $dir "versions"
    $bin = Join-Path $dir "bin"
    New-Item -ItemType Directory -Force -Path $versions, $bin | Out-Null
    $installed = Join-Path $versions $Version
    if (Test-Path $installed) { Remove-Item -Recurse -Force $installed }
    Move-Item (Join-Path $tmp $name) $installed
    Set-Content -Encoding Ascii -Path (Join-Path $bin "fullstacked.cmd") -Value @(
        "@echo off",
        "`"%~dp0..\versions\$Version\lib\node\node.exe`" `"%~dp0..\versions\$Version\lib\fullstacked\index.js`" %*"
    )
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

# 5. The PATH
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
$entries = if ($userPath) { $userPath -split ';' } else { @() }
if (-not $NoModifyPath -and $entries -notcontains $bin) {
    [Environment]::SetEnvironmentVariable("Path", (@($bin) + $entries | Where-Object { $_ }) -join ';', "User")
    Write-Host "Added $bin to your PATH: open a new terminal to use fullstacked"
}
if (($env:Path -split ';') -notcontains $bin) { $env:Path = "$bin;$env:Path" }

# 6. Check
& (Join-Path $bin "fullstacked.cmd") --version
