# Installs the latest Kaddio DICOM forwarder release (Windows).
# Usage (PowerShell): irm https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.ps1 | iex
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$baseUrl = if ($env:KADDIO_FORWARDER_BASE_URL) { $env:KADDIO_FORWARDER_BASE_URL } else { 'https://github.com/kaddio/dicom-forwarder/releases/latest/download' }
$installDir = if ($env:KADDIO_INSTALL_DIR) { $env:KADDIO_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'KaddioDicomForwarder' }

$processorArchitecture = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$arch = if ($processorArchitecture -eq 'ARM64') { 'arm64' } else { 'amd64' }
$asset = "kaddio-dicom-forwarder-windows-$arch.exe"

$workDir = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $workDir | Out-Null
try {
    Write-Host "Downloading $asset ..."
    $downloaded = Join-Path $workDir $asset
    $sums = Join-Path $workDir 'SHA256SUMS'
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/$asset" -OutFile $downloaded
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/SHA256SUMS" -OutFile $sums

    $line = Get-Content $sums | Where-Object { $_ -match "\s\*?$([regex]::Escape($asset))$" } | Select-Object -First 1
    if (-not $line) { throw "No checksum found for $asset" }
    $expected = ($line -split '\s+')[0].ToLower()
    $actual = (Get-FileHash -Algorithm SHA256 -Path $downloaded).Hash.ToLower()
    if ($expected -ne $actual) { throw 'Checksum mismatch, aborting.' }

    New-Item -ItemType Directory -Force -Path $installDir | Out-Null
    $target = Join-Path $installDir 'kaddio-dicom-forwarder.exe'
    Move-Item -Force -Path $downloaded -Destination $target
}
finally {
    Remove-Item -Recurse -Force $workDir -ErrorAction SilentlyContinue
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $installDir) {
    [Environment]::SetEnvironmentVariable('Path', "$userPath;$installDir", 'User')
    Write-Host "Added $installDir to your PATH. Open a new terminal to use it."
}
Write-Host "Installed $target"
if ($env:KADDIO_NO_START) {
    Write-Host 'Next: run kaddio-dicom-forwarder and open the web address it prints to finish the setup.'
    return
}
Write-Host 'Starting it and setting it to start when you log in.'
& $target install-autostart
if ($LASTEXITCODE -eq 0) { return }
Write-Host 'Could not set up start at login, running it in this window instead. Press Ctrl-C to stop it.'
& $target
