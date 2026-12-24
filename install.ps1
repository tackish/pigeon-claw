# Installs pigeon-claw on Windows: the newest release into
# %LOCALAPPDATA%\pigeon-claw, put on your PATH.
#
#   irm https://raw.githubusercontent.com/tackish/pigeon-claw/main/install.ps1 | iex

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$url = "https://github.com/tackish/pigeon-claw/releases/latest/download/pigeon-claw-windows-$arch.zip"
$dir = Join-Path $env:LOCALAPPDATA 'pigeon-claw'
$exe = Join-Path $dir 'pigeon-claw.exe'

New-Item -ItemType Directory -Force $dir | Out-Null

# A running bot keeps its .exe in use: stop it, and start it again after.
$wasRunning = $false
if (Test-Path $exe) {
    $status = & $exe status 2>$null
    if ("$status" -match 'running \(PID') {
        $wasRunning = $true
        Write-Host 'Stopping the running pigeon-claw...'
        & $exe stop
    }
}

$zip = Join-Path $env:TEMP "pigeon-claw-windows-$arch.zip"
Write-Host "Downloading $url"
Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
Expand-Archive -Path $zip -DestinationPath $dir -Force
Remove-Item $zip

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
    [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ";$dir").TrimStart(';'), 'User')
    Write-Host "Added $dir to your PATH (new terminals pick it up)."
}
$env:Path = "$env:Path;$dir"

& $exe version
if ($wasRunning) {
    & $exe start
} else {
    Write-Host ''
    Write-Host 'Next:'
    Write-Host '  pigeon-claw init     # set the Discord bot token and channel'
    Write-Host '  pigeon-claw start    # run in the background, and at every sign-in'
}
