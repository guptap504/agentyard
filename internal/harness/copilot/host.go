package copilot

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned Copilot for unisolated
// agents, under the user's home: user-level, never root. Its package is
// unpacked into HostCache beside it (never the user's own cache).
func HostDir(version string) string { return harness.InstallDir(Name, version) }

// HostCache is where version's package is unpacked.
func HostCache(version string) string { return filepath.Join(HostDir(version), "cache") }

// hostInstall is setup's install of Copilot for agents with no isolation:
// the pinned build for this OS and architecture, sha-checked, into HostDir
// as the user, its package unpacked once. A copilot the user has already
// (on the PATH) is used instead only when it's on Version's release line
// (SameLine).
func hostInstall(version string) *harness.HostInstall {
	return &harness.HostInstall{
		Version:   version,
		Script:    hostScript(version),
		WinScript: winScript(version),
		Via:       "the build from GitHub's releases (checked against its published checksum)",
		WinVia:    "the build from GitHub's releases (checked against its published checksum)",
		Local:     HostDir(version),
		Link:      "copilot",
		SameLine:  true,
		SignIn:    "agents reuse this machine's Copilot login (copilot's /login, or gh auth login, once), or set auth: { copilot: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir(version), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, version),
	}
}

// hostScript installs the pinned Copilot on macOS or Linux (sh, $1 the
// version).
func hostScript(version string) string {
	head := pinned(version).Sh(filepath.ToSlash(HostDir(version)), `"$d/cache"`, "download.tar.gz")
	rest := `tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/copilot"
`
	// Unpacks its package once (381 MB), into agentyard's cache.
	return head + rest + `COPILOT_AUTO_UPDATE=false COPILOT_CACHE_HOME="$d/cache" COPILOT_HOME="$d/.probe" "$d/copilot" --version | grep -F "$1" >/dev/null
rm -rf "$d/.probe"
`
}

// winScript installs the pinned Copilot on Windows: PowerShell, a script
// block the version is appended to as its argument.
func winScript(version string) string {
	return pinned(version).PowerShell(HostDir(version), true) + `New-Item -ItemType Directory -Force -Path (Join-Path $d 'cache') | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm $alg $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the Copilot CLI download does not match its checksum' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
Unblock-File (Join-Path $d 'copilot.exe')
$env:COPILOT_AUTO_UPDATE = 'false'; $env:COPILOT_CACHE_HOME = (Join-Path $d 'cache'); $env:COPILOT_HOME = (Join-Path $d '.probe')
$out = & (Join-Path $d 'copilot.exe') --version
if ($LASTEXITCODE -ne 0 -or "$out" -notmatch [regex]::Escape($v)) { throw "the Copilot CLI $v didn't run" }
Remove-Item -Recurse -Force (Join-Path $d '.probe') -ErrorAction SilentlyContinue
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "the Copilot CLI", Name: "Copilot CLI", Version: version, Artifact: Build}
}
