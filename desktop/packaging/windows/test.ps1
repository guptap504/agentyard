# test.ps1: agentyard's setup and its updates on a real Windows PC, with an
# agentyard.exe that runs all along, as the daemon and unisolated agents do.
#
#   powershell -ExecutionPolicy Bypass -File test.ps1 -Setup setup.exe
#     [-Old agentyard-windows-amd64-setup.exe]   0.8.5's: install over it
#     [-Updates .]    the folder of test-build.sh: 9.0.1 and 9.0.2 in turn,
#                     one that was tampered with, and 9.0.3, which doesn't
#                     start and is undone. Needs a desktop (not an ssh
#                     session): a window opens.
#     [-Agent DIR]    a folder with a claude.exe that stands in for Claude
#                     Code and runs until it's stopped: the daemon and an
#                     agent of it without isolation run all along
#
# It installs and uninstalls agentyard for this user, so it refuses to run
# where one is installed or has a home. Everything it runs has a home in a
# temporary folder. It stops what it started, and nothing else.
param([Parameter(Mandatory)][string]$Setup, [string]$Old, [string]$Updates, [string]$Agent)
$ErrorActionPreference = 'Stop'
# Windows PowerShell begins the input of a program it starts with a byte
# order mark where the console's encoding is UTF-8, as on GitHub's runners,
# and the helper below reads JSON. The same encoding, without the mark.
if ([Console]::InputEncoding.GetPreamble().Length) { try { [Console]::InputEncoding = New-Object Text.UTF8Encoding $false } catch { } }
$Setup = (Resolve-Path $Setup).Path
if ($Old) { $Old = (Resolve-Path $Old).Path }
if ($Updates) { $Updates = (Resolve-Path $Updates).Path }
if ($Agent) { $Agent = (Resolve-Path $Agent).Path }
$root = "$env:LOCALAPPDATA\Programs\agentyard"
$app = "$root\app"
$uninst = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall'
$web = "$env:APPDATA\agentyard-gui.exe"
$own = "$env:APPDATA\agentyard" # the app's state, where AGENTYARD_APP_DIR doesn't say another
$ownWeb = "$env:LOCALAPPDATA\agentyard"
foreach ($p in $root, "$env:USERPROFILE\.agentyard", $web, $own, $ownWeb, "$uninst\agentyard", "$uninst\dev.agentyard.app") {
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
  # No byte order mark (see the top), said here too where this .NET takes it.
  if ($i.PSObject.Properties['StandardInputEncoding']) { $i.StandardInputEncoding = New-Object Text.UTF8Encoding $false }
  $p = [Diagnostics.Process]::Start($i)
  Start-Sleep 2
  if ($p.HasExited) { throw "the helper ended by itself: $($p.ExitCode)" }
  $p
}
# The agent's program and its daemon.
function Agents { @(Get-CimInstance Win32_Process -Filter "Name='claude.exe'" | Where-Object { $_.ExecutablePath -eq "$Agent\claude.exe" } | ForEach-Object { $_.ProcessId }) -join ' ' }
function Daemon { @(Get-CimInstance Win32_Process -Filter "Name='agentyard.exe'" | Where-Object { $_.ExecutablePath -like "$root\*" -and $_.CommandLine -match ' daemon\s*$' } | ForEach-Object { $_.ProcessId }) -join ' ' }
function Start-Agent {
  New-Item -ItemType Directory -Force "$tmp\proj", "$tmp\home" | Out-Null
  $env:AGENTYARD_TEST_KEY = 'sk-fake-not-a-key'
  $env:PATH = "$Agent;$env:PATH"
  Set-Content "$tmp\home\mesh.yaml" "version: 1`nprojects:`n  proj:`n    path: '$tmp\proj'`n    isolation: none`n    auth: {claude: {api_key: 'env:AGENTYARD_TEST_KEY'}}"
  # Its output isn't read: the daemon it starts would hold the pipe.
  Start-Process "$app\agentyard.exe" -ArgumentList 'up', 'proj' -WindowStyle Hidden
  if (-not (Wait-For { Agents } 60)) { throw 'the agent did not start' }
  Start-Sleep 5
  $script:agentPid = Agents
}
function Check-Agent([string]$when) { if ($Agent) { Check "the agent runs on $when" ($agentPid -and (Agents) -eq $agentPid) } }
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
  New-Item -ItemType Directory -Force "$own\logs", "$ownWeb\WebView2" | Out-Null
  Set-Content "$own\window-state.json", "$own\logs\crash.log", "$ownWeb\WebView2\x" 'x'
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
  if ($Agent) { Start-Agent }
  # A file that can't be replaced: the setup gives up, and changes nothing.
  # What still runs of the version before is aside, and may go.
  $files = { (Get-ChildItem $app -Recurse -File | Where-Object { $_.FullName -notmatch '\\\.[^\\]*\.old-' } | ForEach-Object { "$($_.FullName) $($_.Length)" }) -join '|' }
  $was = & $files
  $f = [IO.File]::Open("$app\ghostty-vt.dll", 'Open', 'Read', 'None')
  $p = Start-Process $Setup -ArgumentList '/S' -Wait -PassThru
  $f.Close()
  Check 'a setup that cannot replace a file leaves the app whole' ($p.ExitCode -ne 0 -and (Version) -eq $first -and (& $files) -eq $was)
  # Over itself, as someone who runs the setup again.
  Run-Setup $Setup
  Check 'installed again over itself, with it running' ((Version) -eq $first -and -not $helper.HasExited -and (Path-Count) -eq 1)
  Check-Agent 'after that'

  if ($Updates) {
    New-Item -ItemType Directory "$tmp\feed" | Out-Null
    $server = Start-Job -ArgumentList "$tmp\feed" -ScriptBlock {
      param($dir)
      $l = New-Object Net.HttpListener
      $l.Prefixes.Add('http://127.0.0.1:8765/')
      $l.Start()
      while ($true) {
        $c = $l.GetContext()
        if ($c.Request.Url.LocalPath -eq '/stop') { $c.Response.Close(); return }
        $f = Join-Path $dir ([IO.Path]::GetFileName($c.Request.Url.LocalPath))
        Add-Content "$dir.log" ([IO.Path]::GetFileName($f))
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
    function Offer([string]$v) {
      Set-Content "$tmp\app\updater.json" '{"automaticDownloads":true}'
      Remove-Item "$tmp\feed\*", "$tmp\feed.log" -ErrorAction SilentlyContinue
      Copy-Item "$Updates\$v\*" "$tmp\feed"
    }
    function Refused([string]$what, [string]$is) {
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru
      $script:started += $gui
      $asked = Wait-For { Test-Path "$tmp\feed.log" } 60
      Start-Sleep 30
      Check "$what isn't installed" ($asked -and (Version) -eq $is -and -not (Test-Path "$app\.mygo-previous") -and -not $gui.HasExited)
      Stop-Process $gui; $gui.WaitForExit()
    }
    foreach ($v in '9.0.1', '9.0.2') {
      if ($v -eq '9.0.2') {
        # One byte of it changed on the way.
        Offer $v
        foreach ($f in Get-ChildItem "$tmp\feed\*.tar.gz") {
          $s = [IO.File]::Open($f.FullName, 'Open', 'ReadWrite')
          [void]$s.Seek([long]($s.Length / 2), 'Begin'); $b = $s.ReadByte(); [void]$s.Seek(-1, 'Current'); $s.WriteByte($b -bxor 1); $s.Close()
        }
        Refused 'a changed update' '9.0.1'
        Check 'though it was fetched' ((Get-Content "$tmp\feed.log") -like '*.tar.gz')
        # An older one that its feed calls newer.
        Offer '9.0.1'
        $m = [IO.File]::ReadAllText("$tmp\feed\update-windows-amd64.json")
        [IO.File]::WriteAllText("$tmp\feed\update-windows-amd64.json", $m.Replace('"version": "9.0.1",', '"version": "9.0.9",'))
        Refused 'an old update called new' '9.0.1'
      }
      Offer $v
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; $started += $gui
      Check "$v installs itself, with an agentyard.exe running" (Wait-For { (Version) -eq $v } 120)
      Check 'which runs on' (-not $helper.HasExited)
      Check-Agent 'as it does'
      Stop-Process $gui; $gui.WaitForExit()
      # The new version starts well, which ends the one before. It must be
      # able to although a program still runs there, and so must the next.
      Set-Content "$tmp\app\updater.json" '{"automaticChecks":false}'
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; $started += $gui
      Start-Sleep 15
      Check "$v starts" (-not $gui.HasExited)
      Check-Agent "under $v"
      if ($Agent) { Check 'one daemon runs' ((Daemon) -match '^\d+$') }
      Check "$v isn't undone" (-not (Test-Path "$app\.mygo-previous\update"))
      Check "Settings > Apps says $v" ((Get-ItemProperty "$uninst\dev.agentyard.app").DisplayVersion -eq $v)
      Stop-Process $gui; $gui.WaitForExit()
      # Another one of this version, for the next update.
      $helper = Start-Helper; $started += $helper
    }
    # One that ends as it starts: the start after that puts 9.0.2 back.
    Offer '9.0.3'
    $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; $started += $gui
    Check '9.0.3 installs itself' (Wait-For { (Version) -eq '9.0.3' } 120)
    if (-not $gui.HasExited) { Stop-Process $gui; $gui.WaitForExit() }
    for ($i = 0; $i -lt 3 -and (Version) -ne '9.0.2'; $i++) {
      $gui = Start-Process "$app\agentyard-gui.exe" -PassThru; [void]$gui.WaitForExit(15000)
    }
    Check '9.0.3 does not start, and 9.0.2 is put back' ((Version) -eq '9.0.2')
    $is = { @(Get-CimInstance Win32_Process -Filter "Name='agentyard-gui.exe'" | Where-Object { $_.ExecutablePath -eq "$app\agentyard-gui.exe" }) }
    Check 'which opens' (Wait-For { @(& $is).Count -eq 1 } 20)
    Start-Sleep 25 # and it looks for updates again
    Check "9.0.3 isn't tried again" ((Version) -eq '9.0.2' -and @(& $is).Count -eq 1)
    Check-Agent 'through that'
    & $is | ForEach-Object { Stop-Process -Id $_.ProcessId -ErrorAction SilentlyContinue }
    Start-Sleep 1
    "      left beside the app, for a later start: $((Get-ChildItem $app -Force -Filter '.*').Name -join ' ')"
  }

  # With programs of the app still running.
  Start-Process "$app\Uninstall.exe" -ArgumentList '/S' -Wait
  # The uninstaller runs on from a copy of itself.
  Check 'uninstalled: no files' (Wait-For { -not (Test-Path $root) } 90)
  Check 'uninstalled: no entry, no Start menu shortcut, not on the PATH' (-not ((Test-Path "$uninst\dev.agentyard.app") -or (Test-Path ([Environment]::GetFolderPath('Programs') + '\agentyard.lnk')) -or (Path-Count)))
  Check 'uninstalled: nothing of it runs' (-not ($started | Where-Object { -not $_.HasExited }))
  if ($Agent) { Check 'nor the agent, nor its daemon' (-not ((Agents) -or (Daemon))) }
  Check "uninstalled: the app's state is gone" (-not ((Test-Path $own) -or (Test-Path $ownWeb)))
  # Text that wasn't saved when it crashed isn't the uninstaller's to lose.
  Run-Setup $Setup
  New-Item -ItemType Directory -Force "$own\recovery" | Out-Null
  Set-Content "$own\recovery\x.json" '{}'
  Start-Process "$app\Uninstall.exe" -ArgumentList '/S' -Wait
  Check 'uninstalled: unsaved text stays' ((Wait-For { -not (Test-Path $root) } 90) -and (Test-Path "$own\recovery\x.json"))
} finally {
  foreach ($p in $started) { if (-not $p.HasExited) { Stop-Process $p -ErrorAction SilentlyContinue } }
  if ($server) {
    # Stop-Job alone may wait forever for a server that waits for a request.
    try { Invoke-WebRequest 'http://127.0.0.1:8765/stop' -UseBasicParsing -TimeoutSec 5 | Out-Null } catch { }
    [void](Wait-Job $server -Timeout 5); Stop-Job $server; Remove-Job $server -Force
  }
  if ($Agent) { (Agents) -split ' ' -ne '' | ForEach-Object { Stop-Process -Id $_ -ErrorAction SilentlyContinue } }
  Start-Sleep 1
  # None was there before. A daemon notes its home in .agentyard\homes.
  Remove-Item -Recurse -Force $own, $ownWeb -ErrorAction SilentlyContinue
  Remove-Item "$env:USERPROFILE\.agentyard\homes" -ErrorAction SilentlyContinue
  if (-not (Get-ChildItem "$env:USERPROFILE\.agentyard" -Force -ErrorAction SilentlyContinue)) { Remove-Item "$env:USERPROFILE\.agentyard" -ErrorAction SilentlyContinue }
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($script:failed) { "$script:failed failed"; exit 1 }
'all ok'
