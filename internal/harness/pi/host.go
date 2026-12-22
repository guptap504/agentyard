package pi

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned pi for unisolated agents,
// under the user's home: user-level, never root. The binary needs the
// files its archive unpacks beside it.
var HostDir = filepath.Join(".local", "share", "agentyard", "pi-"+Version, "pi")

// hostInstall is setup's install of pi for agents with no isolation: the
// pinned build for this OS and architecture, sha-checked, into HostDir as
// the user. A pi the user has already (on the PATH) is used instead only
// when it's on Version's release line (SameLine).
func hostInstall() *harness.HostInstall {
	return &harness.HostInstall{
		Version:   Version,
		Script:    hostScript(),
		WinScript: winScript(),
		Via:       "the pinned build from pi's GitHub release (sha256-checked)",
		WinVia:    "the pinned build from pi's GitHub release (sha256-checked)",
		Local:     HostDir,
		Link:      "pi",
		SameLine:  true,
		SignIn:    "agents reuse this account's pi login (pi auth login <provider>, once), or set auth: { pi: { api_key: keychain:<service> } }",
		Download:  filepath.Join(filepath.Dir(HostDir), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, Version),
	}
}

// hostScript installs the pinned pi on macOS or Linux (sh, $1 the
// version).
func hostScript() string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins pi %s, not $1\" >&2; exit 1; }\n", Version, Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := Build(Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	b.WriteString("*) echo \"agentyard has no pinned pi $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n")
	// The archive unpacks a pi/ folder: HostDir is that folder.
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", filepath.ToSlash(filepath.Dir(HostDir)))
	b.WriteString(`mkdir -p "$d"
t="$d/download.tar.gz"
curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
rm -rf "$d/pi"
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/pi/pi"
`)
	return b.String()
}

// winScript installs the pinned pi on Windows: PowerShell, a script block
// the version is appended to as its argument. The zip holds pi.exe and the
// files beside it.
func winScript() string {
	amd, _ := Build(Version, "windows/amd64")
	arm, _ := Build(Version, "windows/arm64")
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "agentyard pins pi %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' } 'ARM64' { $u = '%s'; $sha = '%s' } default { throw "agentyard has no pinned pi for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
$zip = "$d.download.zip"
New-Item -ItemType Directory -Force -Path (Split-Path $d) | Out-Null
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $zip
if ((Get-FileHash -Algorithm SHA256 $zip).Hash.ToLower() -ne $sha) { Remove-Item $zip; throw 'the pi download does not match its pinned sha256' }
if (Test-Path $d) { Remove-Item -Recurse -Force $d }
Expand-Archive -Path $zip -DestinationPath $d
Remove-Item $zip
Get-ChildItem -Recurse $d | Unblock-File
} `, Version, Version, amd.URL, amd.SHA256, arm.URL, arm.SHA256, HostDir)
}
