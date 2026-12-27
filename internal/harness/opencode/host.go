package opencode

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned OpenCode for unisolated
// agents, under the user's home: user-level, never root.
func HostDir(version string) string { return harness.InstallDir(Name, version) }

// hostInstall is setup's install of OpenCode for agents with no isolation:
// the pinned build for this OS and architecture, sha-checked, into HostDir
// as the user. An OpenCode the user has already (on the PATH) is used
// instead only when it's on Version's release line, a patch release at or
// above it (SameLine: its plugin API is still experimental); it runs with
// the agent's own
// config and data dirs either way, never the user's.
func hostInstall(version string) *harness.HostInstall {
	return &harness.HostInstall{
		Version:   version,
		Script:    hostScript(version),
		WinScript: winScript(version),
		Via:       "the build from OpenCode's GitHub release (checked against its published checksum)",
		WinVia:    "the build from OpenCode's GitHub release (checked against its published checksum)",
		Local:     HostDir(version),
		Link:      "opencode",
		SameLine:  true,
		SignIn:    "agents reuse the login your own OpenCode has for their model's provider, an API key or a sign-in (add one once with opencode auth login), or set auth: { opencode: { api_key: keychain:<service> } }; providers agentyard doesn't know sign in inside the agent (/connect)",
		Download:  filepath.Join(HostDir(version), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, version),
	}
}

// hostScript installs the pinned OpenCode on macOS or Linux (sh, $1 the
// version): a tarball on Linux, a zip on macOS.
func hostScript(version string) string {
	head := pinned(version).Sh(filepath.ToSlash(HostDir(version)), `"$d"`, "download")
	return head + `case "$u" in
*.zip) unzip -oq "$t" -d "$d" ;;
*) tar -xzf "$t" -C "$d" ;;
esac
rm -f "$t"
chmod 755 "$d/opencode"
"$d/opencode" --version >/dev/null
`
}

// winScript installs the pinned OpenCode on Windows: PowerShell, a script
// block the version is appended to as its argument.
func winScript(version string) string {
	return pinned(version).PowerShell(HostDir(version), false) + `New-Item -ItemType Directory -Force -Path $d | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm $alg $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the OpenCode download does not match its checksum' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
$f = Join-Path $d 'opencode.exe'
Unblock-File $f
& $f --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "OpenCode $v doesn't run" }
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "OpenCode", Name: "OpenCode", Version: version, Artifact: Build}
}
