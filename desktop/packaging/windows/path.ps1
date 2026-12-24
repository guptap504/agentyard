# path.ps1 add|del <dir>: the Windows installer's edit of the user's own
# PATH (HKCU\Environment), as the registry stores it: %VARS% kept, and its
# value kind. del takes <dir> out; add takes it out and puts it at the end.
param([string]$mode, [string]$dir)
$d = $dir.TrimEnd('\')
$k = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
$has = $k.GetValueNames() -contains 'Path'
$kind = if ($has) { $k.GetValueKind('Path') } else { [Microsoft.Win32.RegistryValueKind]::ExpandString }
$p = [string]$k.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$parts = @($p -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ne $d })
if ($mode -eq 'add') { $parts += $d }
if ($parts.Count) { $k.SetValue('Path', ($parts -join ';'), $kind) } elseif ($has) { $k.DeleteValue('Path') }
