package harness

import (
	"fmt"
	"strings"
)

// Pinned is the build of a harness that setup installs for agents with no
// isolation: the version agentyard pins, downloaded for the machine and
// checked against its pinned SHA-256. Its two methods are the start every
// adapter's install script shares; what unpacks the download and tries the
// program differs by harness, and follows in the adapter.
type Pinned struct {
	Pins     string // how it's named where another version is refused: "the X CLI"
	Name     string // how it's named where there's none for the machine: "X CLI"
	Version  string
	Artifact func(version, platform string) (Artifact, bool)
}

// Sh starts the script for macOS and Linux (sh, $1 the version): it leaves
// the download, checked, in $t, a file named download in the folder $d
// (dir under the home, with slashes), having made mkdir (`"$d"`, or a
// folder under it).
func (p Pinned) Sh(dir, mkdir, download string) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins %s %s, not $1\" >&2; exit 1; }\n", p.Version, p.Pins, p.Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := p.Artifact(p.Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	fmt.Fprintf(&b, "*) echo \"agentyard has no pinned %s $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n", p.Name)
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", dir)
	fmt.Fprintf(&b, "mkdir -p %s\nt=\"$d/%s\"\n", mkdir, download)
	b.WriteString(`curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
`)
	return b.String()
}

// PowerShell starts the script for Windows (a script block the version is
// appended to as its argument, which the adapter's part closes): it leaves
// the download's address in $u, its SHA-256 in $sha and the folder (dir
// under the user's profile) in $d. arm says to name the ARM64 build even
// when there is none pinned.
func (p Pinned) PowerShell(dir string, arm bool) string {
	amd, _ := p.Artifact(p.Version, "windows/amd64")
	arms := ""
	if a, ok := p.Artifact(p.Version, "windows/arm64"); ok || arm {
		arms = fmt.Sprintf(" 'ARM64' { $u = '%s'; $sha = '%s' }", a.URL, a.SHA256)
	}
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "agentyard pins %s %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' }%s default { throw "agentyard has no pinned %s for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
`, p.Version, p.Pins, p.Version, amd.URL, amd.SHA256, arms, p.Name, dir)
}
