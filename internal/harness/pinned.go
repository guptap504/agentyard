package harness

import (
	"fmt"
	"strings"
)

// Pinned is the build of a harness that setup installs for agents with no
// isolation: one version, downloaded for the machine and checked against
// its publisher's checksum. Its two methods are the start every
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
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"this installs %s %s, not $1\" >&2; exit 1; }\n", p.Version, p.Pins, p.Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		art, ok := p.Artifact(p.Version, c.platform)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "%s) u=%s sha=%s", c.match, art.URL, art.Sum)
		if m, ok := p.Artifact(p.Version, c.platform+"/musl"); ok { // a system with musl instead of glibc (Alpine)
			fmt.Fprintf(&b, "\nif ls /lib/libc.musl-* >/dev/null 2>&1 || ldd /bin/ls 2>&1 | grep -q musl; then u=%s sha=%s; fi", m.URL, m.Sum)
		}
		b.WriteString(" ;;\n")
	}
	fmt.Fprintf(&b, "*) echo \"there is no build of %s $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n", p.Name)
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", dir)
	fmt.Fprintf(&b, "mkdir -p %s\nt=\"$d/%s\"\n", mkdir, download)
	b.WriteString(`curl -fsSL -o "$t" "$u"
n=256; [ ${#sha} -ne 128 ] || n=512
if command -v sha${n}sum >/dev/null 2>&1; then echo "$sha  $t" | sha${n}sum -c - >/dev/null; else echo "$sha  $t" | shasum -a $n -c - >/dev/null; fi
`)
	return b.String()
}

// PowerShell starts the script for Windows (a script block the version is
// appended to as its argument, which the adapter's part closes): it leaves
// the download's address in $u, its checksum in $sha (and its kind in
// $alg) and the folder (dir
// under the user's profile) in $d. arm says to name the ARM64 build even
// when there is none pinned.
func (p Pinned) PowerShell(dir string, arm bool) string {
	amd, _ := p.Artifact(p.Version, "windows/amd64")
	arms := ""
	if a, ok := p.Artifact(p.Version, "windows/arm64"); ok || arm {
		arms = fmt.Sprintf(" 'ARM64' { $u = '%s'; $sha = '%s' }", a.URL, a.Sum)
	}
	return fmt.Sprintf(`& { param($v)
$ErrorActionPreference = 'Stop'
if ($v -ne '%s') { throw "this installs %s %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' }%s default { throw "there is no build of %s for $env:PROCESSOR_ARCHITECTURE" } }
$alg = if ($sha.Length -eq 128) { 'SHA512' } else { 'SHA256' }
$d = Join-Path $env:USERPROFILE '%s'
`, p.Version, p.Pins, p.Version, amd.URL, amd.Sum, arms, p.Name, dir)
}

// Linux is the Linux build of a harness that goes into sandboxes: a tool
// layer of its own, so another version costs its download, not another
// template or another sandbox.
type Linux struct {
	Title    string // "OpenCode"
	Binary   string // what agents run
	Artifact func(version, platform string) (Artifact, bool)
	// Program is the build's program, under the layer's app folder, where
	// the archive is unpacked; Env is set for it, over the sandbox's own ($L
	// is the layer), and Before is sh run ahead of it.
	Program string
	Exclude string   // a folder of the archive that's left out
	Hosts   []string // where Artifact's are downloaded from (nil: GitHub's releases)
	Env     []string
	Before  string
	// Says is what --version prints of a version (nil: the version).
	Says func(version string) string
	// Check is sh run at the end of the install, with the program at
	// "$L/bin/<Binary>" ("": nothing more).
	Check string
}

// Layer is the build as a tool layer, of every version whose checksum is
// known.
func (l Linux) Layer() *Layer {
	hosts := l.Hosts
	if hosts == nil {
		hosts = []string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}
	}
	return &Layer{
		Title: l.Title, Version: versionRE.String(), Bin: []string{"bin"},
		Known: func(v string) bool {
			for _, arch := range []string{"amd64", "arm64"} {
				if _, ok := l.Artifact(v, "linux/"+arch); ok {
					return true
				}
			}
			return false
		},
		Fill: l.fill, Hosts: hosts,
	}
}

func (l Linux) fill(version, arch string) string {
	art, ok := l.Artifact(version, "linux/"+arch)
	if !ok {
		return fmt.Sprintf("echo \"there is no build of %s %s for linux/%s\" >&2; exit 1", l.Title, version, arch)
	}
	says := version
	if l.Says != nil {
		says = l.Says(version)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "curl -fsSL -o /tmp/build %s\necho \"%s  /tmp/build\" | %s -c -\n", ShellQuote(art.URL), art.Sum, art.Sha())
	b.WriteString("mkdir -p \"$L/app\" \"$L/bin\"\ntar -xzf /tmp/build -C \"$L/app\"")
	if l.Exclude != "" {
		b.WriteString(" --exclude=" + ShellQuote(l.Exclude))
	}
	b.WriteString("\nrm -f /tmp/build\n")
	fmt.Fprintf(&b, "chmod 755 \"$L/app/%s\"\n", l.Program)
	fmt.Fprintf(&b, "cat > \"$L/bin/%s\" <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: this layer is this version, so it never updates itself.\nL=$(dirname \"$(dirname \"$(readlink -f \"$0\")\")\")\n", l.Binary)
	b.WriteString(l.Before)
	for _, e := range l.Env {
		k, v, _ := strings.Cut(e, "=")
		fmt.Fprintf(&b, "export %s=\"%s\"\n", k, v)
	}
	fmt.Fprintf(&b, "exec \"$L/app/%s\" \"$@\"\nAGENTYARD_EOF\nchmod 755 \"$L/bin/%s\"\n", l.Program, l.Binary)
	b.WriteString("export HOME=/tmp/agentyard-probe\nmkdir -p \"$HOME\"\n")
	fmt.Fprintf(&b, "\"$L/bin/%s\" --version | grep -F %s", l.Binary, ShellQuote(says))
	if l.Check != "" {
		b.WriteString("\n" + l.Check)
	}
	return b.String()
}
