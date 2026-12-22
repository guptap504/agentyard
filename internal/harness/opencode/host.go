package opencode

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned OpenCode for unisolated
// agents, under the user's home: user-level, never root.
var HostDir = filepath.Join(".local", "share", "agentyard", "opencode-"+Version)

// hostInstall is setup's install of OpenCode for agents with no isolation:
// the pinned build for this OS and architecture, sha-checked, into HostDir
// as the user. An OpenCode the user has already (on the PATH) is used
// instead only when it's on Version's release line, a patch release at or
// above it (SameLine: its plugin API is still experimental); it runs with
// the agent's own
// config and data dirs either way, never the user's.
func hostInstall() *harness.HostInstall {
	return &harness.HostInstall{
		Version:   Version,
		Script:    hostScript(),
		WinScript: winScript(),
		Via:       "the pinned build from OpenCode's GitHub release (sha256-checked)",
		WinVia:    "the pinned build from OpenCode's GitHub release (sha256-checked)",
		Local:     HostDir,
		Link:      "opencode",
		SameLine:  true,
		SignIn:    "agents reuse the login your own OpenCode has for their model's provider, an API key or a sign-in (add one once with opencode auth login), or set auth: { opencode: { api_key: keychain:<service> } }; providers agentyard doesn't know sign in inside the agent (/connect)",
		Download:  filepath.Join(HostDir, "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, Version),
	}
}

// hostScript installs the pinned OpenCode on macOS or Linux (sh, $1 the
// version): a tarball on Linux, a zip on macOS.
func hostScript() string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins OpenCode %s, not $1\" >&2; exit 1; }\n", Version, Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := Build(Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	b.WriteString("*) echo \"agentyard has no pinned OpenCode $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", filepath.ToSlash(HostDir))
	b.WriteString(`mkdir -p "$d"
t="$d/download"
curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
case "$u" in
*.zip) unzip -oq "$t" -d "$d" ;;
*) tar -xzf "$t" -C "$d" ;;
esac
rm -f "$t"
chmod 755 "$d/opencode"
"$d/opencode" --version >/dev/null
`)
	return b.String()
}

// winScript installs the pinned OpenCode on Windows: PowerShell, a script
// block the version is appended to as its argument.
func winScript() string {
	amd, _ := Build(Version, "windows/amd64")
	arm, okArm := Build(Version, "windows/arm64")
	arms := ""
	if okArm {
		arms = fmt.Sprintf(" 'ARM64' { $u = '%s'; $sha = '%s' }", arm.URL, arm.SHA256)
	}
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "agentyard pins OpenCode %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' }%s default { throw "agentyard has no pinned OpenCode for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
New-Item -ItemType Directory -Force -Path $d | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm SHA256 $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the OpenCode download does not match its pinned sha256' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
$f = Join-Path $d 'opencode.exe'
Unblock-File $f
& $f --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "OpenCode $v doesn't run" }
} `, Version, Version, amd.URL, amd.SHA256, arms, HostDir)
}
