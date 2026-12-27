package pi

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned pi for unisolated agents,
// under the user's home: user-level, never root. The binary needs the
// files its archive unpacks beside it.
func HostDir(version string) string { return filepath.Join(harness.InstallDir(Name, version), "pi") }

// hostInstall is setup's install of pi for agents with no isolation: the
// pinned build for this OS and architecture, sha-checked, into HostDir as
// the user. A pi the user has already (on the PATH) is used instead only
// when it's on Version's release line (SameLine).
func hostInstall(version string) *harness.HostInstall {
	return &harness.HostInstall{
		Version:   version,
		Script:    hostScript(version),
		WinScript: winScript(version),
		Via:       "the build from pi's GitHub release (checked against its published checksum)",
		WinVia:    "the build from pi's GitHub release (checked against its published checksum)",
		Local:     HostDir(version),
		Link:      "pi",
		SameLine:  true,
		SignIn:    "agents reuse this account's pi login (pi auth login <provider>, once), or set auth: { pi: { api_key: keychain:<service> } }",
		Download:  filepath.Join(harness.InstallDir(Name, version), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, version),
	}
}

// hostScript installs the pinned pi on macOS or Linux (sh, $1 the
// version).
func hostScript(version string) string {
	// The archive unpacks a pi/ folder: HostDir is that folder.
	head := pinned(version).Sh(filepath.ToSlash(harness.InstallDir(Name, version)), `"$d"`, "download.tar.gz")
	return head + `rm -rf "$d/pi"
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/pi/pi"
"$d/pi/pi" --version >/dev/null
`
}

// winScript installs the pinned pi on Windows: PowerShell, a script block
// the version is appended to as its argument. The zip holds pi.exe and the
// files beside it.
func winScript(version string) string {
	return pinned(version).PowerShell(HostDir(version), true) + `$zip = "$d.download.zip"
New-Item -ItemType Directory -Force -Path (Split-Path $d) | Out-Null
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $zip
if ((Get-FileHash -Algorithm $alg $zip).Hash.ToLower() -ne $sha) { Remove-Item $zip; throw 'the pi download does not match its checksum' }
if (Test-Path $d) { Remove-Item -Recurse -Force $d }
Expand-Archive -Path $zip -DestinationPath $d
Remove-Item $zip
Get-ChildItem -Recurse $d | Unblock-File
& (Join-Path $d 'pi.exe') --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "pi $v doesn't run" }
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "pi", Name: "pi", Version: version, Artifact: Build}
}
