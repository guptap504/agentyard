package codex

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup unpacks the pinned Codex package for unisolated
// agents, under the user's home: user-level, never root. The binary is
// HostDir/bin/codex.
func HostDir(version string) string { return harness.InstallDir(Name, version) }

// hostInstall is setup's install of Codex for agents with no isolation:
// the pinned package for this OS and architecture, sha-checked, unpacked
// into HostDir as the user. A codex the user has already (on the PATH) is
// used instead only when it's on Version's release line (SameLine): the
// hooks' trust hashes and config keys were checked on it, and a newer
// minor version may differ.
func hostInstall(version string) *harness.HostInstall {
	return &harness.HostInstall{
		Version:   version,
		Script:    hostScript(version),
		WinScript: winScript(version),
		Via:       "the package from OpenAI's GitHub releases (checked against its published checksum)",
		WinVia:    "the package from OpenAI's GitHub releases (checked against its published checksum)",
		Local:     filepath.Join(HostDir(version), "bin"),
		Link:      "codex",
		SameLine:  true,
		SignIn:    "agents reuse this account's Codex login (sign in with codex once, if you haven't), or set auth: { codex: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir(version), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Package, version),
	}
}

// hostScript installs the pinned Codex on macOS or Linux (sh, $1 the
// version).
func hostScript(version string) string {
	head := pinned(version).Sh(filepath.ToSlash(HostDir(version)), `"$d"`, "download.tar.gz")
	return head + `tar -xzf "$t" -C "$d" --exclude=codex-resources/voice
rm -f "$t"
"$d/bin/codex" --version >/dev/null
`
}

// winScript installs the pinned Codex on Windows: PowerShell, a script
// block the version is appended to as its argument. The package is a
// tar.gz, which Windows' own tar unpacks.
func winScript(version string) string {
	return pinned(version).PowerShell(HostDir(version), false) + `New-Item -ItemType Directory -Force -Path $d | Out-Null
$t = Join-Path $d 'download.tar.gz'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t
if ((Get-FileHash -Algorithm $alg $t).Hash.ToLower() -ne $sha) { Remove-Item $t; throw 'the Codex download does not match its checksum' }
& tar.exe -xzf $t -C $d --exclude=codex-resources/voice
if ($LASTEXITCODE -ne 0) { throw 'unpacking Codex failed' }
Remove-Item $t
Get-ChildItem -Recurse $d | Unblock-File
& (Join-Path $d 'bin\codex.exe') --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Codex $v doesn't run" }
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "Codex", Name: "Codex", Version: version, Artifact: Package}
}
