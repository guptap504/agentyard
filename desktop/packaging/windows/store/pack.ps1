# pack.ps1 -From DIR -To FILE.msix: the Microsoft Store's package of a folder
# that `packaging store` made, with the Windows SDK's tools. It isn't signed:
# the Store does that, and test.ps1 signs a copy for itself.
param([Parameter(Mandatory)][string]$From, [Parameter(Mandatory)][string]$To)
$ErrorActionPreference = 'Stop'
$From = (Resolve-Path $From).Path
$To = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($To)
$makeappx = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\10.*\x64\makeappx.exe" | Sort-Object { [version]$_.Directory.Parent.Name } | Select-Object -Last 1
if (-not $makeappx) { throw 'no Windows SDK here (makeappx.exe)' }
$makepri = Join-Path $makeappx.DirectoryName 'makepri.exe'
Remove-Item "$From\resources.pri" -ErrorAction SilentlyContinue
& $makepri new /pr $From /cf "$PSScriptRoot\priconfig.xml" /mn "$From\AppxManifest.xml" /of "$From\resources.pri" /o
if ($LASTEXITCODE) { throw "makepri ended with $LASTEXITCODE" }
& $makeappx pack /o /h SHA256 /d $From /p $To
if ($LASTEXITCODE) { throw "makeappx ended with $LASTEXITCODE" }
