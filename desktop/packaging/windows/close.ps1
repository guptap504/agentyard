# close.ps1 <the app's folder>: before the installer replaces the app.
# It quits the app alone. The daemon and what runs for agents (agentyard.exe)
# go on: Windows won't replace a program that runs, but lets it be moved, so
# their file goes aside under the name that the app deletes when it can
# (MyGo's cleanUpdateLeftovers), and the new app replaces the daemon.
# Then the old version's files go, so that none is left of the Wails app.
# Exit code 1: something is still in use.
param([string]$dir)
$ErrorActionPreference = 'SilentlyContinue'
$dir = $dir.TrimEnd('\')
$gui = "$dir\agentyard-gui.exe"
function App { @(Get-CimInstance Win32_Process -Filter "Name='agentyard-gui.exe'" | Where-Object { $_.ExecutablePath -eq $gui } | ForEach-Object { Get-Process -Id $_.ProcessId }) }
$app = App
foreach ($p in $app) { [void]$p.CloseMainWindow() }
$end = (Get-Date).AddSeconds(10)
while ((App).Count -and (Get-Date) -lt $end) { Start-Sleep -Milliseconds 200 }
App | Stop-Process -Force
$end = (Get-Date).AddSeconds(10)
while ((App).Count -and (Get-Date) -lt $end) { Start-Sleep -Milliseconds 200 }
if ((App).Count) { exit 1 }
$n = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
# Not a folder that isn't the app's.
if (-not (Test-Path -LiteralPath $gui) -and -not (Test-Path -LiteralPath "$dir\agentyard.exe")) { exit 0 }
foreach ($e in Get-ChildItem -LiteralPath $dir -Force) {
  # The command first aside, at once: an agent may be starting it.
  if ($e.Name -eq 'agentyard.exe') { Rename-Item -LiteralPath $e.FullName ".agentyard.exe.old-$n" }
  else { Remove-Item -LiteralPath $e.FullName -Recurse -Force }
  if (Test-Path -LiteralPath $e.FullName) {
    if ($e.Name -like '.*') { continue } # an earlier version's, still in use
    Rename-Item -LiteralPath $e.FullName ".$($e.Name).old-$n"
    if (Test-Path -LiteralPath $e.FullName) { exit 1 }
  }
}
Remove-Item -LiteralPath "$dir\.agentyard.exe.old-$n" -Force
exit 0
