# test.ps1 -Old A.msix -New B.msix -Agent DIR: the Microsoft Store's package on
# a real Windows. It installs A, starts the app, the command and an agent
# without isolation, installs the browser and has the agent open a page in it,
# updates to B, which has a higher version, uninstalls it, and does it again with
# agentyard's data deleted. DIR has the claude.exe of standin/, which stands in
# for Claude Code.
#
# Only on a computer that's thrown away, as GitHub's: it trusts a certificate
# made here (which takes an administrator), and uses the user's own home,
# since Windows gives an app it opens none of this script's environment. It
# refuses to run where there is an agentyard.
# -Pictures DIR keeps what was on the screen.
param([Parameter(Mandatory)][string]$Old, [Parameter(Mandatory)][string]$New, [Parameter(Mandatory)][string]$Agent, [string]$Pictures)
$ErrorActionPreference = 'Stop'
$Agent = (Resolve-Path $Agent).Path
$yard = "$env:USERPROFILE\.agentyard"
$copy = "$yard\app\agentyard.exe"
$alias = "$env:LOCALAPPDATA\Microsoft\WindowsApps\agentyard.exe"
[xml]$m = Get-Content "$PSScriptRoot\AppxManifest.xml"
$name = $m.Package.Identity.Name
$publisher = $m.Package.Identity.Publisher
foreach ($p in $yard, $alias, "$env:LOCALAPPDATA\Programs\agentyard") {
  if (Test-Path $p) { throw "$p exists: this PC has an agentyard. Run this on one without." }
}
if (Get-AppxPackage $name) { throw "$name is installed already" }
$tmp = Join-Path $env:TEMP "agentyard-store-test-$PID"
New-Item -ItemType Directory $tmp | Out-Null
$noted = "$env:APPDATA\agentyard-store-test"
$script:failed = 0
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Windows.Forms, System.Drawing
if (-not $Pictures) { $Pictures = $tmp }
New-Item -ItemType Directory -Force $Pictures | Out-Null
$Pictures = (Resolve-Path $Pictures).Path

function Check([string]$what, $ok) {
  if ($ok) { "ok    $what" } else { "FAIL  $what"; $script:failed++ }
}
function Wait-For([scriptblock]$ok, [int]$seconds) {
  for ($i = 0; $i -lt $seconds; $i++) { if (& $ok) { return $true }; Start-Sleep 1 }
  return [bool](& $ok)
}
function Pids([string]$exe, [string]$under, [string]$line) {
  @(Get-CimInstance Win32_Process -Filter "Name='$exe'" | Where-Object { $_.ExecutablePath -like "$under\*" -and $_.CommandLine -match $line } | ForEach-Object { $_.ProcessId }) -join ' '
}
function Agents { Pids 'claude.exe' $Agent '' }
function Daemon { Pids 'agentyard.exe' $yard ' daemon\s*$' }
function App { Pids 'agentyard-gui.exe' "$env:ProgramFiles\WindowsApps" '' }
function Version([string]$exe) { try { "$(& $exe version)" -replace '^agentyard\s+', '' } catch { '' } }
function Open-App { Start-Process "shell:AppsFolder\$((Get-AppxPackage $name).PackageFamilyName)!App" }
Add-Type -Namespace Store -Name Win -MemberDefinition '[DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindow(string cls, string title);'
# The app is used as a screen reader does: by what its things are called.
function Named([string]$what) {
  $of = [Windows.Automation.AutomationElement]
  $mine = New-Object Windows.Automation.PropertyCondition($of::ProcessIdProperty, [int](App))
  $in = @($of::RootElement.FindAll('Children', $mine))
  $menu = [Store.Win]::FindWindow('#32768', [NullString]::Value) # an open menu is a window that isn't among them
  if ($menu -ne [IntPtr]::Zero) { $in += $of::FromHandle($menu) }
  foreach ($w in $in) {
    foreach ($x in $w.FindAll('Descendants', [Windows.Automation.Condition]::TrueCondition)) {
      if ($x.Current.Name -like $what) { $x }
    }
  }
}
function Press([string]$what, [int]$seconds = 20) {
  for ($i = 0; $i -lt $seconds; $i++) {
    foreach ($x in @(try { Named $what } catch { })) {
      foreach ($how in [Windows.Automation.InvokePattern]::Pattern, [Windows.Automation.ExpandCollapsePattern]::Pattern, [Windows.Automation.SelectionItemPattern]::Pattern) {
        $p = $null
        if (-not $x.TryGetCurrentPattern($how, [ref]$p)) { continue }
        # On its own: what opens a menu ends with the menu.
        $script:presses += , [powershell]::Create().AddScript('param($p) if ($p.Invoke) { $p.Invoke() } elseif ($p.Expand) { $p.Expand() } else { $p.Select() }').AddArgument($p)
        $null = $script:presses[-1].BeginInvoke()
        Start-Sleep 1
        return $true
      }
    }
    Start-Sleep 1
  }
  "      nothing to press is called '$what'. There are: $(@(try { Named '?*' } catch { "$_" }).ForEach({ $_.Current.Name }) -join ' | ')" | Out-Host
  return $false
}
$script:presses = @()
# A picture of the screen, and whether much of it is the colour of the agent's page.
function Shows-Page([string]$name) {
  $r = [Windows.Forms.Screen]::PrimaryScreen.Bounds
  $b = New-Object Drawing.Bitmap $r.Width, $r.Height
  $g = [Drawing.Graphics]::FromImage($b)
  $g.CopyFromScreen($r.Location, [Drawing.Point]::Empty, $r.Size)
  $b.Save("$Pictures\$name.png")
  $in = 0; $of = 0
  for ($x = 0; $x -lt $r.Width; $x += 8) { for ($y = 0; $y -lt $r.Height; $y += 8) {
    $c = $b.GetPixel($x, $y); $of++
    if ([Math]::Abs($c.R - 255) -lt 16 -and $c.G -lt 16 -and [Math]::Abs($c.B - 170) -lt 16) { $in++ }
  } }
  $g.Dispose(); $b.Dispose()
  return $in -gt $of / 10
}
# What the agent reads on a page that it opens in the app's browser.
function Browse {
  Remove-Item "$noted\page" -ErrorAction SilentlyContinue
  Set-Content "$noted\open" 'x'
  if (Wait-For { Test-Path "$noted\page" } 150) { Get-Content -Raw "$noted\page" } else { 'no answer' }
}
function Start-Agent {
  New-Item -ItemType Directory -Force "$tmp\proj", $yard | Out-Null
  Set-Content "$yard\mesh.yaml" "version: 1`nprojects:`n  proj:`n    path: '$tmp\proj'`n    isolation: none`n    auth: {claude: {api_key: 'env:AGENTYARD_TEST_KEY'}}"
  # The first start sets the machine up, which downloads.
  Start-Process $alias -ArgumentList 'up', 'proj' -WindowStyle Hidden
  if (-not (Wait-For { Agents } 600)) {
    Get-Content "$yard\agentyardd.log" -Tail 60 -ErrorAction SilentlyContinue
    throw 'the agent did not start'
  }
  Start-Sleep 5
}

$cert = $null
try {
  # As the Store would, but trusted here alone.
  $cert = New-SelfSignedCertificate -Type Custom -Subject $publisher -KeyUsage DigitalSignature -FriendlyName 'agentyard test' `
    -CertStoreLocation 'Cert:\CurrentUser\My' -TextExtension '2.5.29.37={text}1.3.6.1.5.5.7.3.3', '2.5.29.19={text}'
  Export-Certificate -Cert $cert -FilePath "$tmp\test.cer" | Out-Null
  Import-Certificate -FilePath "$tmp\test.cer" -CertStoreLocation 'Cert:\LocalMachine\TrustedPeople' | Out-Null
  $signtool = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\10.*\x64\signtool.exe" | Sort-Object { [version]$_.Directory.Parent.Name } | Select-Object -Last 1
  Copy-Item $Old "$tmp\old.msix"; Copy-Item $New "$tmp\new.msix"
  foreach ($f in "$tmp\old.msix", "$tmp\new.msix") {
    & $signtool.FullName sign /fd SHA256 /sha1 $cert.Thumbprint $f
    if ($LASTEXITCODE) { throw "signtool ended with $LASTEXITCODE" }
  }
  $env:AGENTYARD_TEST_KEY = 'sk-fake-not-a-key'
  $env:PATH = "$Agent;$env:PATH"

  Add-AppxPackage "$tmp\old.msix"
  $first = Get-AppxPackage $name
  Check "installed: $($first.Version)" $first
  Check 'the command is on the PATH' ((Test-Path $alias) -and (Get-Command agentyard.exe).Source -eq $alias)
  $v1 = Version $alias
  Check "which runs: $v1" ($v1 -and (Test-Path $copy) -and (Version $copy) -eq $v1)
  Check "the browser's program is with it" (Test-Path "$yard\app\agentyard-browser.dll")
  & $alias no-such-command | Out-Null
  Check 'and gives its exit code' ($LASTEXITCODE -ne 0)

  Start-Agent
  $agentPid = Agents; $daemonPid = Daemon
  Check 'an agent runs, and one daemon, from the copy' ($agentPid -and $daemonPid -match '^\d+$')
  # A packaged program's would be in the package's own folder instead.
  Check "what it writes to AppData is where the user's programs see it" (Test-Path "$noted\ran")
  Open-App
  Check 'the app starts' (Wait-For { App } 60)
  Start-Sleep 20
  Check 'and stays' (App)
  Check 'with the daemon that ran' ((Daemon) -eq $daemonPid)

  # The browser: the app's own button installs it, and an agent's page shows.
  $menu = (Press 'Open proj') -and (Press 'Agent actions')
  if (-not (Press 'Open browser' 5)) { [Windows.Forms.SendKeys]::SendWait('{DOWN}{DOWN}{DOWN}{ENTER}') } # below the canvas and the editor
  Check 'the agent has a browser to open' ($menu -and (Wait-For { Named 'Browser' } 20))
  $null = Shows-Page 'install'
  Check 'which offers to install Chromium' (Press 'Install')
  Check 'and does' (Wait-For { Test-Path "$yard\runtime\browser\*\passed" } 400)
  $null = Shows-Page 'installed'
  & "$Agent\claude.exe" browser # if the button didn't
  Check "the daemon says it's installed" ($LASTEXITCODE -eq 0)
  $page = Browse
  Check 'and the app opens a page in it' ($page -match 'six times seven is 42')
  if ($page -notmatch 'six times seven is 42') { $page }
  Check "it's in the list of tabs" ((Press 'Browser') -and (Press 'Store test*'))
  Check 'and shows in the window' (Wait-For { Shows-Page 'page' } 30)

  Add-AppxPackage "$tmp\new.msix" -ForceApplicationShutdown
  $second = Get-AppxPackage $name
  Check "updated: $($second.Version)" ([version]$second.Version -gt [version]$first.Version)
  Check 'the app is closed' (Wait-For { -not (App) } 30)
  Check 'the agent and its daemon run on' ((Agents) -eq $agentPid -and (Daemon) -eq $daemonPid)
  Check 'and their program is there' ((Version $copy) -eq $v1)
  Open-App
  Check 'the new version puts its daemon in place' (Wait-For { (Daemon) -match '^\d+$' -and (Daemon) -ne $daemonPid } 120)
  $v2 = Version $copy
  Check "at the same path: $v2" ($v2 -and $v2 -ne $v1 -and (Version $alias) -eq $v2)
  Check 'the agent runs on' ((Agents) -eq $agentPid)
  $page = Browse
  Check 'the browser opens a page in the new version' ($page -match 'six times seven is 42')
  if ($page -notmatch 'six times seven is 42') { $page }

  Remove-AppxPackage $second.PackageFullName
  Check 'uninstalled: the app is closed, the command gone' ((Wait-For { -not (App) } 30) -and -not (Test-Path $alias))
  Check 'the agent and the daemon stop by themselves' (Wait-For { -not ((Agents) -or (Daemon)) } 420)
  Check "agentyard's data stays" (Test-Path "$yard\mesh.yaml")

  # What the app's "Delete agentyard's data" does, without its window.
  Add-AppxPackage "$tmp\new.msix"
  Check 'installed again, the command works' ((Version $alias) -eq $v2)
  Start-Agent
  & $alias guest uninstall --purge
  Check 'deleted: the data, with the agent and the daemon' (-not ((Agents) -or (Daemon) -or (Test-Path $yard)))
} finally {
  if ($script:failed) { Get-Content "$yard\agentyardd.log" -Tail 60 -ErrorAction SilentlyContinue }
  Get-AppxPackage $name | Remove-AppxPackage -ErrorAction SilentlyContinue
  foreach ($p in "$(Agents) $(Daemon)".Split(' ', [StringSplitOptions]::RemoveEmptyEntries)) { Stop-Process -Id $p -Force -ErrorAction SilentlyContinue }
  if ($cert) {
    Remove-Item "Cert:\CurrentUser\My\$($cert.Thumbprint)", "Cert:\LocalMachine\TrustedPeople\$($cert.Thumbprint)" -ErrorAction SilentlyContinue
  }
  Start-Sleep 1
  Remove-Item -Recurse -Force $tmp, $yard, $noted -ErrorAction SilentlyContinue # none was there before
}
if ($script:failed) { "$script:failed failed"; exit 1 }
'all ok'
