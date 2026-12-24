# close.ps1 <the app's folder>: before the installer replaces the app.
# It quits the app alone. The daemon and what runs for agents (agentyard.exe)
# go on: Windows won't replace a program that runs, but lets it be moved, so
# their file goes aside under the name that the app deletes when it can
# (MyGo's cleanUpdateLeftovers), and the new app replaces the daemon.
# The rest goes, so that nothing is left of the Wails app.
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
# All of it aside first, the command at once, for an agent may be starting it;
# what can't be moved puts the rest back, so that a setup that can't go on
# leaves the app as it was.
$all = @(Get-ChildItem -LiteralPath $dir -Force | Sort-Object { $_.Name -ne 'agentyard.exe' })
$moved = @()
foreach ($e in $all) {
  if ($e.Name -like '.*') { continue } # an earlier version's, maybe still in use
  $aside = ".$($e.Name).old-$n"
  for ($i = 0; $i -lt 10; $i++) { # a virus scanner lets go of it soon
    Rename-Item -LiteralPath $e.FullName $aside
    if (-not (Test-Path -LiteralPath $e.FullName)) { break }
    Start-Sleep -Milliseconds 300
  }
  if (Test-Path -LiteralPath $e.FullName) {
    foreach ($m in $moved) { Rename-Item -LiteralPath "$dir\.$m.old-$n" $m }
    exit 1
  }
  $moved += $e.Name
}
Get-ChildItem -LiteralPath $dir -Force -Filter '.*' | Remove-Item -Recurse -Force
exit 0
