package codex

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup unpacks the pinned Codex package for unisolated
// agents, under the user's home: user-level, never root. The binary is
// HostDir/bin/codex.
var HostDir = filepath.Join(".local", "share", "agentyard", "codex-"+Version)

// hostInstall is setup's install of Codex for agents with no isolation:
// the pinned package for this OS and architecture, sha-checked, unpacked
// into HostDir as the user. A codex the user has already (on the PATH) is
// used instead only when it's on Version's release line (SameLine): the
// hooks' trust hashes and config keys were checked on it, and a newer
// minor version may differ.
func hostInstall() *harness.HostInstall {
	return &harness.HostInstall{
		Version:   Version,
		Script:    hostScript(),
		WinScript: winScript(),
		Via:       "the pinned package from OpenAI's GitHub releases (sha256-checked)",
		WinVia:    "the pinned package from OpenAI's GitHub releases (sha256-checked)",
		Local:     filepath.Join(HostDir, "bin"),
		Link:      "codex",
		SameLine:  true,
		SignIn:    "agents reuse this account's Codex login (sign in with codex once, if you haven't), or set auth: { codex: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir, "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Package, Version),
	}
}

// hostScript installs the pinned Codex on macOS or Linux (sh, $1 the
// version).
func hostScript() string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins Codex %s, not $1\" >&2; exit 1; }\n", Version, Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := Package(Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	b.WriteString("*) echo \"agentyard has no pinned Codex $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", filepath.ToSlash(HostDir))
	b.WriteString(`mkdir -p "$d"
t="$d/download.tar.gz"
curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
tar -xzf "$t" -C "$d" --exclude=codex-resources/voice
rm -f "$t"
"$d/bin/codex" --version >/dev/null
`)
	return b.String()
}

// winScript installs the pinned Codex on Windows: PowerShell, a script
// block the version is appended to as its argument. The package is a
// tar.gz, which Windows' own tar unpacks.
func winScript() string {
	amd, _ := Package(Version, "windows/amd64")
	arm, okArm := Package(Version, "windows/arm64")
	arms := ""
	if okArm {
		arms = fmt.Sprintf(" 'ARM64' { $u = '%s'; $sha = '%s' }", arm.URL, arm.SHA256)
	}
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "agentyard pins Codex %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' }%s default { throw "agentyard has no pinned Codex for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
New-Item -ItemType Directory -Force -Path $d | Out-Null
$t = Join-Path $d 'download.tar.gz'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t
if ((Get-FileHash -Algorithm SHA256 $t).Hash.ToLower() -ne $sha) { Remove-Item $t; throw 'the Codex download does not match its pinned sha256' }
& tar.exe -xzf $t -C $d --exclude=codex-resources/voice
if ($LASTEXITCODE -ne 0) { throw 'unpacking Codex failed' }
Remove-Item $t
Get-ChildItem -Recurse $d | Unblock-File
& (Join-Path $d 'bin\codex.exe') --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Codex $v doesn't run" }
} `, Version, Version, amd.URL, amd.SHA256, arms, HostDir)
}
