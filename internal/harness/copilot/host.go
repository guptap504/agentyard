package copilot

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned Copilot for unisolated
// agents, under the user's home: user-level, never root. Its package is
// unpacked into HostCache beside it (never the user's own cache).
var (
	HostDir   = filepath.Join(".local", "share", "agentyard", "copilot-"+Version)
	HostCache = filepath.Join(HostDir, "cache")
)

// hostInstall is setup's install of Copilot for agents with no isolation:
// the pinned build for this OS and architecture, sha-checked, into HostDir
// as the user, its package unpacked once. A copilot the user has already
// (on the PATH) is used instead only when it's on Version's release line
// (SameLine).
func hostInstall() *harness.HostInstall {
	return &harness.HostInstall{
		Version:   Version,
		Script:    hostScript(),
		WinScript: winScript(),
		Via:       "the pinned build from GitHub's releases (sha256-checked)",
		WinVia:    "the pinned build from GitHub's releases (sha256-checked)",
		Local:     HostDir,
		Link:      "copilot",
		SameLine:  true,
		SignIn:    "agents reuse this machine's Copilot login (copilot's /login, or gh auth login, once), or set auth: { copilot: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir, "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, Version),
	}
}

// hostScript installs the pinned Copilot on macOS or Linux (sh, $1 the
// version).
func hostScript() string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins the Copilot CLI %s, not $1\" >&2; exit 1; }\n", Version, Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := Build(Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	b.WriteString("*) echo \"agentyard has no pinned Copilot CLI $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", filepath.ToSlash(HostDir))
	b.WriteString(`mkdir -p "$d/cache"
t="$d/download.tar.gz"
curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/copilot"
`)
	// Unpacks its package once (381 MB), into agentyard's cache.
	b.WriteString(`COPILOT_AUTO_UPDATE=false COPILOT_CACHE_HOME="$d/cache" COPILOT_HOME="$d/.probe" "$d/copilot" --version | grep -F "$1" >/dev/null
rm -rf "$d/.probe"
`)
	return b.String()
}

// winScript installs the pinned Copilot on Windows: PowerShell, a script
// block the version is appended to as its argument.
func winScript() string {
	amd, _ := Build(Version, "windows/amd64")
	arm, _ := Build(Version, "windows/arm64")
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "agentyard pins the Copilot CLI %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' } 'ARM64' { $u = '%s'; $sha = '%s' } default { throw "agentyard has no pinned Copilot CLI for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
New-Item -ItemType Directory -Force -Path (Join-Path $d 'cache') | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm SHA256 $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the Copilot CLI download does not match its pinned sha256' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
Unblock-File (Join-Path $d 'copilot.exe')
$env:COPILOT_AUTO_UPDATE = 'false'; $env:COPILOT_CACHE_HOME = (Join-Path $d 'cache'); $env:COPILOT_HOME = (Join-Path $d '.probe')
$out = & (Join-Path $d 'copilot.exe') --version
if ($LASTEXITCODE -ne 0 -or "$out" -notmatch [regex]::Escape($v)) { throw "the Copilot CLI $v didn't run" }
Remove-Item -Recurse -Force (Join-Path $d '.probe') -ErrorAction SilentlyContinue
} `, Version, Version, amd.URL, amd.SHA256, arm.URL, arm.SHA256, HostDir)
}
