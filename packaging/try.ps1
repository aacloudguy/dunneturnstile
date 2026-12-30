# Installs, updates and removes the finished Windows setup. For throwaway computers such as GitHub's only.
param([string]$Setup, [string]$Version, [int]$Rounds = 2)
$ErrorActionPreference = "Stop"
if (-not $env:CI) { throw "Only for a throwaway computer (set CI=1 there)." }
$exe = "$env:ProgramFiles\DunneTurnstile\dunneturnstile.exe"; $data = "$env:ProgramData\DunneTurnstile"
$entry = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\DunneTurnstile"
function Need($ok, $what) { if (-not $ok) { Get-Content "$env:TEMP\DunneTurnstile-setup.log", "$data\dunneturnstile.log" -ErrorAction SilentlyContinue | Out-Host; throw $what }; Write-Host "* $what" }
function Setup($options) { $p = Start-Process $Setup -ArgumentList (@("/S") + $options) -Wait -PassThru; Need ($p.ExitCode -eq 0) "setup $options" }
function Who { $r = Get-NetFirewallRule -Name DunneTurnstile -ErrorAction SilentlyContinue; if ($r) { (@(($r | Get-NetFirewallAddressFilter).RemoteAddress) | Sort-Object) -join " " } }
function Sharing { & $exe share --show --data $data }
function OnPath { @([Environment]::GetEnvironmentVariable("Path", "Machine").Split(";") | Where-Object { $_ -eq "$env:ProgramFiles\DunneTurnstile" }).Count }
Setup @()
Need ((OnPath) -eq 1) "the command is in PATH"
Need ((& $exe version) -eq "dunneturnstile $Version") "version"
Need ((Sharing) -eq "off" -and -not (Who)) "closed at first"
& $exe claim --key kept --work "survives an update" --minutes 15 --cpu 1 | Out-Null; Need ($LASTEXITCODE -eq 0) "claim"
Setup @("/LAN")
Need ((Sharing) -eq "on" -and (Who) -eq "LocalSubnet") "open to the home network"
Need ((& $exe status | Out-String) -match "kept") "claim survived"
$code = [regex]::Match((& $exe pair | Out-String), "Code (\d{4}) (\d{4}) (\d{4})"); $code = $code.Groups[1].Value + $code.Groups[2].Value + $code.Groups[3].Value
Need ($code.Length -eq 12) "a code"
Need ((& $exe open --print | Out-String) -match "#unlock=") "the owner's page link, over TLS on this computer"
Need (((icacls "$data\owner.key" | Out-String) -notmatch "Everyone|BUILTIN\\Users|Authenticated Users")) "the owner's key is not for everyone"
$env:DUNNETURNSTILE_DATA = "$env:TEMP\dunneturnstile-try-client"
& $exe join https://127.0.0.1:7790 --code $code --name try | Out-Null; Need ($LASTEXITCODE -eq 0) "join"
$env:DUNNETURNSTILE_URL = "https://127.0.0.1:7790"
Need ((& $exe doctor | Out-String) -match "try") "a device takes turns over https"
Remove-Item Env:DUNNETURNSTILE_DATA, Env:DUNNETURNSTILE_URL
& $exe devices remove try | Out-Null; Need ($LASTEXITCODE -eq 0) "the device is removed"
Setup @()
Need ((Sharing) -eq "on" -and (Who) -eq "LocalSubnet") "an update keeps it open"
powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1 -From 192.0.2.10,192.0.2.11 | Out-Null
Setup @()
Need ((Who) -eq "192.0.2.10 192.0.2.11") "an update keeps chosen computers"

# As on a computer in use: a job runs through the program while it is updated.
$job = Start-Process $exe -ArgumentList "run", "--key", "busy", "--work", "check", "--minutes", "3", "--cpu", "1", "--", "ping", "-n", "25", "127.0.0.1" -PassThru -WindowStyle Hidden
$null = $job.Handle # else Windows PowerShell forgets the exit code
Start-Sleep 3
Need (-not $job.HasExited -and (& $exe status | Out-String) -match "busy") "a job is running"
Setup @()
Need (-not $job.HasExited) "an update while a job runs"
Need ((& $exe status | Out-String) -match "busy") "its claim survived"
Need ($job.WaitForExit(60000) -and $job.ExitCode -eq 0) "the job ended well"

# A program that can't even be renamed: the setup says so, and what was there goes on.
$lock = [IO.File]::Open($exe, "Open", "Read", "Read")
$p = Start-Process $Setup -ArgumentList "/S" -Wait -PassThru
$lock.Close()
Need ($p.ExitCode -eq 1) "a failed update says so"
Need ((Get-Service DunneTurnstile).Status -eq "Running" -and (& $exe status | Out-String) -match "kept" -and (Who) -eq "192.0.2.10 192.0.2.11") "after it, the version from before goes on"

# The windows, as a person clicks through them. Without CI set, it also starts the tray icon.
Add-Type -Namespace Win -Name Api -MemberDefinition @"
[DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern System.IntPtr FindWindow(string c, string t);
[DllImport("user32.dll")] public static extern System.IntPtr GetDlgItem(System.IntPtr w, int id);
[DllImport("user32.dll")] public static extern bool IsWindowEnabled(System.IntPtr w);
[DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern System.IntPtr SendMessageTimeout(System.IntPtr w, uint m, System.IntPtr a, System.Text.StringBuilder t, uint f, uint ms, out System.IntPtr r);
[DllImport("user32.dll")] public static extern bool PostMessage(System.IntPtr w, uint m, System.IntPtr a, System.IntPtr b);
"@
function Button($window) {
  $b = [Win.Api]::GetDlgItem($window, 1); $t = New-Object Text.StringBuilder 64; $got = [IntPtr]::Zero
  [Win.Api]::SendMessageTimeout($b, 0xD, [IntPtr]64, $t, 2, 2000, [ref]$got) | Out-Null
  if ([Win.Api]::IsWindowEnabled($b)) { $t.ToString().Replace("&", "") } else { "(busy)" }
}
function Click($window) { [Win.Api]::PostMessage([Win.Api]::GetDlgItem($window, 1), 0xF5, [IntPtr]::Zero, [IntPtr]::Zero) | Out-Null }
$ci = $env:CI
foreach ($round in 1..$Rounds) {
  $env:CI = ""; $p = Start-Process $Setup -PassThru; $null = $p.Handle; $env:CI = $ci
  $watch = [Diagnostics.Stopwatch]::StartNew(); $seen = @(); $w = [IntPtr]::Zero
  while (-not $p.HasExited -and $watch.Elapsed.TotalSeconds -lt 90) {
    if ($w -eq [IntPtr]::Zero) { $w = [Win.Api]::FindWindow("#32770", "DunneTurnstile Setup") }
    else {
      $b = Button $w
      if (-not $seen -or $seen[-1] -notlike "$b *") { $seen += "$b $([int]$watch.Elapsed.TotalSeconds)s" }
      if ($b -eq "Install" -or $b -eq "Close") { Click $w }
    }
    Start-Sleep -Milliseconds 500
  }
  Write-Host "  round ${round}: $($seen -join ', '), exited: $($p.HasExited) after $([int]$watch.Elapsed.TotalSeconds)s"
  Need ($p.HasExited -and $p.ExitCode -eq 0 -and ($seen -like "Install *") -and ($seen -like "Close *")) "Install, then Close"
}
Need ((Who) -eq "192.0.2.10 192.0.2.11") "the window suggests what was set"
Need ([bool](Get-Process dunneturnstile-tray -ErrorAction SilentlyContinue)) "the tray icon"

Setup @("/NOLAN")
Need (-not (Get-ChildItem "$env:ProgramFiles\DunneTurnstile" -Filter "*.old-*")) "no old programs left"
Need ((Sharing) -eq "off" -and -not (Who)) "closed again"
Need ((OnPath) -eq 1) "in PATH once, also after updates"
Need ((Get-ItemProperty $entry).DisplayVersion -eq $Version) "listed under Apps"
$p = Start-Process "$env:ProgramFiles\DunneTurnstile\uninstall.exe" -ArgumentList "/S" -Wait -PassThru
Need ($p.ExitCode -eq 0) "uninstall"
Need (-not (Get-Service DunneTurnstile -ErrorAction SilentlyContinue)) "the service is gone"
Need (-not (Test-Path $exe) -and -not (Test-Path $entry)) "the program is gone"
Need ((OnPath) -eq 0) "no longer in PATH"
Need (Test-Path "$data\config.json") "settings kept"
exit 0
