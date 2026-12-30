# Installs or updates DunneTurnstile on Windows, as a service with a tray icon. Asks for administrator rights.
#   powershell -ExecutionPolicy Bypass -File install.ps1 [-Lan | -NoLan | -From ADDRESSES | -Keep] [-Uninstall]
# -Lan opens the Windows firewall to your local network, -From 192.0.2.10,192.0.2.11 only to those
# addresses. Both also set "listen" in config.json, if needed. Other devices use https, and each needs a code first. Without either the firewall stays
# closed, also after an update; -Keep leaves both as they are. To add a device afterwards, click "Add a device" on the status page.
# In a release it installs the programs beside it. In a source tree it builds them first (needs Go).
# -NoLan also makes the service listen to this computer only again. For setup.exe: -Open shows the status page at
# the end, and -State only says who may ask for turns now: exit code 10 for nobody else, 11 for -Lan, 12 for -From.
param([switch]$Lan, [string[]]$From, [switch]$Keep, [switch]$Uninstall, [switch]$Open, [switch]$State, [switch]$NoLan)
$ErrorActionPreference = "Stop"
$allow = @($From | ForEach-Object { "$_".Split(",") } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
foreach ($a in $allow) { if (-not ($a -as [Net.IPAddress])) { throw "-From needs addresses such as 192.0.2.10, not '$a'" } }
if (($Lan -and $allow) -or ($Keep -and ($Lan -or $allow -or $NoLan)) -or ($NoLan -and ($Lan -or $allow))) { throw "Use only one of -Lan, -NoLan, -From and -Keep" }
if ($Lan) { $allow = @("LocalSubnet") }
if ($Keep -or $State) {
  $rule = Get-NetFirewallRule -Name "DunneTurnstile" -ErrorAction SilentlyContinue
  if ($rule) { $allow = @(($rule | Get-NetFirewallAddressFilter).RemoteAddress) }
  $Lan = $allow -contains "LocalSubnet"
  if ($State) { if ($Lan) { exit 11 } elseif ($allow) { exit 12 } else { exit 10 } }
}
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
  $a = "-NoProfile -ExecutionPolicy Bypass -NoExit -File `"$PSCommandPath`""
  if ($Keep) { $a += " -Keep" }
  elseif ($NoLan) { $a += " -NoLan" }
  elseif ($Lan) { $a += " -Lan" }
  elseif ($allow) { $a += " -From " + ($allow -join ",") }
  if ($Uninstall) { $a += " -Uninstall" }
  Start-Process powershell -Verb RunAs -ArgumentList $a
  exit
}
$name = "DunneTurnstile"
$target = Join-Path $env:ProgramFiles $name
$data = Join-Path $env:ProgramData $name
$run = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run"
# Puts the folder of the command in a PATH, or takes it out. The other entries stay exactly as they are written, such as
# %SystemRoot%\system32: [Environment]::SetEnvironmentVariable would write them out in full.
function SetOnPath([Microsoft.Win32.RegistryKey]$key, [string]$folder, [bool]$wanted) {
  $was = [string]$key.GetValue("Path", "", "DoNotExpandEnvironmentNames")
  if (-not $was) { throw "PATH could not be read" }
  $same = { [Environment]::ExpandEnvironmentVariables($_).Trim().Trim('"').TrimEnd("\") -eq $folder }
  $entries = $was.Split(";")
  $there = @($entries | Where-Object $same).Count -gt 0
  if ($there -eq $wanted) { return $false }
  if ($wanted) { $new = $was.TrimEnd(";") + ";" + $folder } else { $new = @($entries | Where-Object { -not (& $same) }) -join ";" }
  $key.SetValue("Path", $new, $key.GetValueKind("Path"))
  return $true
}
# Without PATH everything works by its full path, so a failure here is told but stops nothing.
function UpdatePath([bool]$wanted) {
  try {
    $key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey("SYSTEM\CurrentControlSet\Control\Session Manager\Environment", $true)
    try { $changed = SetOnPath $key $target $wanted } finally { $key.Close() }
    # Removing a variable that doesn't exist changes nothing, but tells Explorer to read PATH again for new terminals.
    if ($changed) { [Environment]::SetEnvironmentVariable("DUNNETURNSTILE_PATH_CHANGED", $null, "User") }
    if ($changed -and $wanted) { Write-Host "Terminals that you open from now on know the command dunneturnstile." }
  } catch { Write-Host "PATH was not changed: $_. The command works by its full path: $target\dunneturnstile.exe" -ForegroundColor Yellow }
}
function Check($what) { if ($LASTEXITCODE) { throw "$what failed ($LASTEXITCODE)" } }

# Build before anything is stopped, so a failed build changes nothing.
$source = $PSScriptRoot
if (-not $Uninstall -and (Test-Path "$PSScriptRoot\go.mod")) {
  $source = Join-Path $PSScriptRoot "dist\windows"
  New-Item -ItemType Directory -Force $source | Out-Null
  Push-Location $PSScriptRoot
  try {
    go build -trimpath -ldflags "-s -w" -o "$source\dunneturnstile.exe" .; Check "go build"
    go build -trimpath -ldflags "-s -w -H=windowsgui -X main.mode=tray" -o "$source\dunneturnstile-tray.exe" .; Check "go build"
  } finally { Pop-Location }
}

# Windows never overwrites a program that is running, and a job started with "dunneturnstile run" keeps it running. It
# can be renamed, though: the job goes on with the old file, which a later install clears away.
$aside = @()
function Put($file) {
  $to = Join-Path $target $file
  if (Test-Path $to) {
    $old = "$to.old-" + [guid]::NewGuid().ToString("N").Substring(0, 8)
    Move-Item $to $old
    $script:aside += , @($old, $to)
  }
  Copy-Item (Join-Path $source $file) $to
}
function ClearOld { Get-ChildItem $target -Filter "*.old-*" -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue }

$svc = Get-Service $name -ErrorAction SilentlyContinue
$wasRunning = $svc -and $svc.Status -ne "Stopped"
if ($svc -and $svc.Status -ne "Stopped") { Stop-Service $name; $svc.WaitForStatus("Stopped", "00:00:20") }
Get-Process dunneturnstile-tray -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$target\*" } | Stop-Process -Force
Start-Sleep -Milliseconds 500

if ($Uninstall) {
  if ($svc) { sc.exe delete $name | Out-Null; Check "Removing the service" }
  Remove-NetFirewallRule -Name $name -ErrorAction SilentlyContinue
  Remove-ItemProperty $run -Name $name -ErrorAction SilentlyContinue
  UpdatePath $false
  if (Test-Path $target) { Remove-Item $target -Recurse -Force }
  Write-Host "Removed. Your settings and the log are still in $data."
  exit
}

try {
New-Item -ItemType Directory -Force $target, $data | Out-Null
ClearOld
Put "dunneturnstile.exe"
Put "dunneturnstile-tray.exe"
$exe = Join-Path $target "dunneturnstile.exe"
& $exe prepare --data $data; Check "Making the settings, the certificate and the key"
if (-not $svc) {
  New-Service -Name $name -BinaryPathName "`"$exe`" serve" -DisplayName "DunneTurnstile" `
    -Description "Lets AI coding sessions take turns with this computer's cores, RAM and GPU." -StartupType Automatic | Out-Null
}
# LocalService is an account with few rights. It may write only its own folder; others may read there,
# but the settings, which can hold tokens, are for administrators alone.
sc.exe config $name obj= "NT AUTHORITY\LocalService" | Out-Null; Check "Setting the service account"
sc.exe failure $name reset= 86400 actions= restart/5000/restart/5000/restart/60000 | Out-Null
sc.exe failureflag $name 1 | Out-Null
icacls $data /inheritance:r /grant "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" "*S-1-5-19:(OI)(CI)M" | Out-Null; Check "Protecting $data"
# The key for your controls: beside the above, only the person at this desktop may read it, for the tray icon and
# the dunneturnstile command. Everything else in the folder stays closed to them.
$person = $null
try { $person = (Get-CimInstance Win32_Process -Filter "Name='explorer.exe'" | Select-Object -First 1 | Invoke-CimMethod -MethodName GetOwnerSid).Sid } catch { }
if (-not $person) { $person = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value }
icacls (Join-Path $data "owner.key") /inheritance:r /grant "*S-1-5-18:F" "*S-1-5-32-544:F" "*S-1-5-19:R" "*${person}:R" | Out-Null; Check "Protecting the key"
# The certificate is no secret. They need it to be sure that it is this service they hand the key to.
icacls (Join-Path $data "tls.crt") /grant "*${person}:R" | Out-Null; Check "Opening the certificate"

Remove-NetFirewallRule -Name $name -ErrorAction SilentlyContinue
$config = Join-Path $data "config.json"
if ($allow) { & "$target\dunneturnstile.exe" share --data $data; Check "Setting up sharing" }
if ($NoLan) { & "$target\dunneturnstile.exe" share --off --data $data; Check "Closing sharing" }
$listen = "127.0.0.1:7790"
if (Test-Path $config) { $l = (Get-Content $config -Raw | ConvertFrom-Json).listen; if ($l) { $listen = $l } }
$port = $listen.Split(":")[-1]
if ($allow) {
  New-NetFirewallRule -Name $name -DisplayName "DunneTurnstile ($(if ($Lan) { "local network" } else { "chosen computers" }) only)" -Direction Inbound -Action Allow `
    -Protocol TCP -LocalPort $port -Program $exe -RemoteAddress $allow | Out-Null
}
Set-ItemProperty $run -Name $name -Value "`"$target\dunneturnstile-tray.exe`""
Start-Service $name
$ok = $false
$ErrorActionPreference = "Continue"   # else Windows PowerShell stops at the first "not reachable yet"
foreach ($i in 1..20) {
  & $exe status --url "http://127.0.0.1:$port" 2>$null
  if ($LASTEXITCODE -eq 0) { $ok = $true; break }
  Start-Sleep -Milliseconds 500
}
$ErrorActionPreference = "Stop"
if (-not $ok) { throw "The service did not answer; see $data\dunneturnstile.log" }
} catch {
  # Whatever went wrong, the version from before goes on working.
  $why = $_
  $ErrorActionPreference = "Continue"
  if ($wasRunning) {
    Stop-Service $name -ErrorAction SilentlyContinue
    foreach ($p in $aside) { Remove-Item $p[1] -Force -ErrorAction SilentlyContinue; Move-Item $p[0] $p[1] -Force }
    Start-Service $name
    Write-Host "The version from before is running again."
  }
  Write-Host "Not installed: $why" -ForegroundColor Red
  exit 1
}
ClearOld
UpdatePath $true
if (-not $env:CI) { explorer.exe "$target\dunneturnstile-tray.exe" }   # through Explorer, so the icon runs without administrator rights
if ($Open) { explorer.exe "http://127.0.0.1:$port" }   # for looking; the tray icon opens it with your controls
Write-Host "Installed. Status page: http://127.0.0.1:$port  Settings: $config" -ForegroundColor Green
if ($allow -and $listen -like "127.0.0.1:*") { Write-Host "The firewall is open, but the service still listens to this computer only: set `"listen`" in the settings, then restart the service." }
exit 0
