# test.ps1: agentyard's setup and its updates on a real Windows PC, with an
# agentyard.exe that runs all along, as the daemon and unisolated agents do.
#
#   powershell -ExecutionPolicy Bypass -File test.ps1 -Setup setup.exe
#     [-Old agentyard-windows-amd64-setup.exe]   0.8.5's: install over it
#     [-Updates .]    the folder of test-build.sh: 9.0.1 and 9.0.2 in turn.
#                     Needs a desktop (not an ssh session): a window opens.
#
# It installs and uninstalls agentyard for this user, so it refuses to run
# where one is installed or has a home. Everything it runs has a home in a
# temporary folder. It stops what it started, and nothing else.
param([Parameter(Mandatory)][string]$Setup, [string]$Old, [string]$Updates)
$ErrorActionPreference = 'Stop'
$Setup = (Resolve-Path $Setup).Path
if ($Old) { $Old = (Resolve-Path $Old).Path }
if ($Updates) { $Updates = (Resolve-Path $Updates).Path }
$root = "$env:LOCALAPPDATA\Programs\agentyard"
$app = "$root\app"
$uninst = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall'
$web = "$env:APPDATA\agentyard-gui.exe"
foreach ($p in $root, "$env:USERPROFILE\.agentyard", $web, "$uninst\agentyard", "$uninst\dev.agentyard.app") {
  if (Test-Path $p) { throw "$p exists: this PC has an agentyard. Run this on one without." }
}
$tmp = Join-Path $env:TEMP "agentyard-test-$PID"
New-Item -ItemType Directory "$tmp\app" | Out-Null
$env:AGENTYARD_HOME = "$tmp\home"
$env:AGENTYARD_APP_DIR = "$tmp\app"
$env:SMOLVM_DATA_DIR = "$tmp\smolvm"
$started = @()
$script:failed = 0

function Check([string]$what, $ok) {
  if ($ok) { "ok    $what" } else { "FAIL  $what"; $script:failed++ }
}
function Wait-For([scriptblock]$ok, [int]$seconds) {
  for ($i = 0; $i -lt $seconds; $i++) { if (& $ok) { return $true }; Start-Sleep 1 }
  return [bool](& $ok)
}
function Version { try { "$(& "$app\agentyard.exe" version)" -replace '^agentyard\s+', '' } catch { '' } }
# A command that runs on and on from the app's folder: attach to nothing
# would end, so it's the MCP server, which waits on its input.
function Start-Helper {
  $i = New-Object Diagnostics.ProcessStartInfo "$app\agentyard.exe", 'mcp'
  $i.UseShellExecute = $false; $i.RedirectStandardInput = $true; $i.RedirectStandardOutput = $true; $i.CreateNoWindow = $true
  $p = [Diagnostics.Process]::Start($i)
  Start-Sleep 2
  if ($p.HasExited) { throw "the helper ended by itself: $($p.ExitCode)" }
  $p
}
function Path-Count { @([Environment]::GetEnvironmentVariable('Path', 'User') -split ';' | Where-Object { $_.TrimEnd('\') -eq $app }).Count }
function Run-Setup([string]$exe) {
  $p = Start-Process $exe -ArgumentList '/S' -Wait -PassThru
  if ($p.ExitCode) { throw "$exe ended with $($p.ExitCode)" }
}

$server = $null
try {
  if ($Old) {
    Run-Setup $Old
    Check 'the old version is installed' (Test-Path "$app\agentyard-gui.exe")
    New-Item -ItemType Directory -Force "$web\EBWebView", "$root\.app.old-1" | Out-Null
    $helper = Start-Helper; $started += $helper
  }
  Run-Setup $Setup
  $first = Version
  Check "installed: $first" ($first -and (Test-Path "$app\agentyard-gui.exe") -and (Test-Path "$app\linux-amd64\agentyard"))
  Check 'its entry in Settings > Apps' ((Get-ItemProperty "$uninst\dev.agentyard.app").InstallLocation -eq $app)
  Check 'on the PATH, once' ((Path-Count) -eq 1)
  if ($Old) {
    Check 'what ran before the setup still runs' (-not $helper.HasExited)
    Check "the old version's entry is gone" (-not (Test-Path "$uninst\agentyard"))
    Check "the old version's uninstaller, WebView2 data and leftovers are gone" (-not ((Test-Path "$root\uninstall.exe") -or (Test-Path $web) -or (Test-Path "$root\.app.old-1")))
  } else {
    $helper = Start-Helper; $started += $helper
  }
  # Over itself, as someone who runs the setup again.
  Run-Setup $Setup
  Check 'installed again over itself, with it running' ((Version) -eq $first -and -not $helper.HasExited -and (Path-Count) -eq 1)

  if ($Updates) {
    New-Item -ItemType Directory "$tmp\feed" | Out-Null
    $server = Start-Job -ArgumentList "$tmp\feed" -ScriptBlock {
      param($dir)
      $l = New-Object Net.HttpListener
      $l.Prefixes.Add('http://127.0.0.1:8765/')
      $l.Start()
      while ($true) {
        $c = $l.GetContext()
        $f = Join-Path $dir ([IO.Path]::GetFileName($c.Request.Url.LocalPath))
        try {
          if (Test-Path $f) {
            $c.Response.ContentLength64 = (Get-Item $f).Length
            $s = [IO.File]::OpenRead($f); $s.CopyTo($c.Response.OutputStream); $s.Dispose()
          } else { $c.Response.StatusCode = 404 }
          $c.Response.Close()
        } catch { }
      }
    }
    # Installs what it finds without asking, soon after it starts.
    foreach ($v in '9.0.1', '9.0.2') {
      Set-Content "$tmp\app\updater.json" '{"automaticDownloads":true}'
      Remove-Item "$tmp\feed\*"
      Copy-Item "$Updates\$v\*" "$tmp\feed"
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; $started += $gui
      Check "$v installs itself, with an agentyard.exe running" (Wait-For { (Version) -eq $v } 120)
      Check 'which runs on' (-not $helper.HasExited)
      Stop-Process $gui; $gui.WaitForExit()
      # The new version starts well, which ends the one before. It must be
      # able to although a program still runs there, and so must the next.
      Set-Content "$tmp\app\updater.json" '{"automaticChecks":false}'
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; $started += $gui
      Start-Sleep 15
      Check "$v starts" (-not $gui.HasExited)
      Check "$v isn't undone" (-not (Test-Path "$app\.mygo-previous\update"))
      Check "Settings > Apps says $v" ((Get-ItemProperty "$uninst\dev.agentyard.app").DisplayVersion -eq $v)
      Stop-Process $gui; $gui.WaitForExit()
      # Another one of this version, for the next update.
      $helper = Start-Helper; $started += $helper
    }
    "      left beside the app, for a later start: $((Get-ChildItem $app -Force -Filter '.*').Name -join ' ')"
  }

  # With programs of the app still running.
  Start-Process "$app\Uninstall.exe" -ArgumentList '/S' -Wait
  # The uninstaller runs on from a copy of itself.
  Check 'uninstalled: no files' (Wait-For { -not (Test-Path $root) } 90)
  Check 'uninstalled: no entry, no Start menu shortcut, not on the PATH' (-not ((Test-Path "$uninst\dev.agentyard.app") -or (Test-Path ([Environment]::GetFolderPath('Programs') + '\agentyard.lnk')) -or (Path-Count)))
  Check 'uninstalled: nothing of it runs' (-not ($started | Where-Object { -not $_.HasExited }))
} finally {
  foreach ($p in $started) { if (-not $p.HasExited) { Stop-Process $p -ErrorAction SilentlyContinue } }
  if ($server) { Stop-Job $server; Remove-Job $server -Force }
  Start-Sleep 1
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($script:failed) { "$script:failed failed"; exit 1 }
'all ok'
