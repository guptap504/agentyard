package cli

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"path"
	"strings"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/link"
)

// remoteOS is how host add does each step on the other machine, through
// whatever shell sshd starts there: sh and its kin on Linux and macOS;
// cmd.exe (or PowerShell, if that's its default shell) on Windows, where
// every step is a PowerShell script, encoded, so no shell quotes it.
type remoteOS interface {
	// bin is where agentyard goes there, and guest where its Linux build
	// for agents' VMs goes ("" when bin is that build already).
	bin() string
	guest() string
	// sum prints path's SHA-256 (hex first), or fails when it's not there.
	sum(path string) string
	// write puts stdin, whose SHA-256 is sum, at path (making its folder; a
	// running program there is moved aside) and prints its SHA-256. With scp (Windows),
	// stdin is nothing: the file is already at upload(path), and write
	// moves it into place.
	write(path, sum string) string
	// upload is where scp puts a file for path, relative to the home
	// folder there; "" means write takes it on stdin.
	upload(path string) string
	// mkdir makes the folder path will be in.
	mkdir(path string) string
	// cat prints a file in agentyard's home there (a path under it).
	cat(rel string) string
	// exists fails unless the file at ~/rel is there.
	exists(rel string) string
	// agentyard runs agentyard there with args (plain words).
	agentyard(args ...string) string
}

// unixRemote is a Linux or macOS machine: ~/.agentyard/bin/agentyard. A
// Linux one's is its agents' guest build too; a Mac's daemon needs that
// beside it (linux-<arch>/agentyard) and doesn't start without.
type unixRemote struct{ mac string } // a Mac's GOARCH

func (unixRemote) bin() string { return remoteBin }
func (u unixRemote) guest() string {
	if u.mac == "" {
		return ""
	}
	return "~/.agentyard/bin/linux-" + u.mac + "/agentyard"
}
func (unixRemote) sum(p string) string {
	return "sha256sum " + p + " 2>/dev/null || shasum -a 256 " + p + " 2>/dev/null"
}
func (unixRemote) write(p, sum string) string {
	// A file of this copy's own: one that a cut connection left hanging may
	// still have its open, and a program that's open can't be run. It goes
	// into place only whole: cat takes a cut connection for the end.
	r := make([]byte, 6)
	_, _ = rand.Read(r)
	dir, t := path.Dir(p), p+".new-"+hex.EncodeToString(r)
	return "mkdir -p " + dir + " && find " + dir + " -name '" + path.Base(p) + ".new*' -mmin +60 -exec rm -f {} + ; cat > " + t + " && chmod 755 " + t +
		" && { sha256sum " + t + " 2>/dev/null || shasum -a 256 " + t + "; } | grep '^" + sum + "' && mv -f " + t + " " + p +
		" || { rm -f " + t + "; echo 'it arrived incomplete' >&2; false; }"
}
func (unixRemote) upload(string) string     { return "" }
func (unixRemote) mkdir(string) string      { return "true" }
func (unixRemote) cat(rel string) string    { return "cat ~/.agentyard/" + rel }
func (unixRemote) exists(rel string) string { return "test -f ~/" + rel }
func (unixRemote) agentyard(args ...string) string {
	return remoteBin + " " + strings.Join(args, " ")
}

// winRemote is a Windows machine whose home folder is home (C:\Users\me):
// %USERPROFILE%\.agentyard\bin\agentyard.exe, with the Linux build its
// agents' VMs run beside it (linux-<arch>\agentyard, where the daemon
// looks).
type winRemote struct{ home, arch string }

func (w winRemote) bin() string { return w.home + `\.agentyard\bin\agentyard.exe` }
func (w winRemote) guest() string {
	return w.home + `\.agentyard\bin\linux-` + w.arch + `\agentyard`
}
func (winRemote) sum(p string) string {
	return powershell(`$ErrorActionPreference='Stop'; (Get-FileHash -Algorithm SHA256 -LiteralPath ` + psString(p) + `).Hash.ToLower()`)
}
func (w winRemote) upload(p string) string {
	rel := strings.TrimPrefix(p, w.home+`\`)
	return strings.ReplaceAll(rel, `\`, "/") + ".new"
}
func (winRemote) mkdir(p string) string {
	return powershell(`$ErrorActionPreference='Stop'; New-Item -ItemType Directory -Force -Path (Split-Path ` + psString(p) + `) | Out-Null`)
}
func (winRemote) write(p, _ string) string {
	// scp put it at <p>.new. A running agentyard.exe can't be replaced,
	// but it can be renamed: the old one moves aside (and goes once
	// nothing runs it).
	return powershell(`$ErrorActionPreference='Stop'
$p = ` + psString(p) + `
Get-ChildItem -LiteralPath (Split-Path $p) -Filter ((Split-Path $p -Leaf) + '.old-*') -ErrorAction SilentlyContinue | Remove-Item -ErrorAction SilentlyContinue
if (Test-Path -LiteralPath $p) { Rename-Item -LiteralPath $p -NewName ((Split-Path $p -Leaf) + '.old-' + [DateTime]::UtcNow.Ticks) }
Rename-Item -LiteralPath "$p.new" -NewName (Split-Path $p -Leaf)
(Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLower()`)
}
func (w winRemote) cat(rel string) string {
	return powershell(`$ErrorActionPreference='Stop'; Get-Content -Raw -LiteralPath ` + psString(w.home+`\.agentyard\`+strings.ReplaceAll(rel, "/", `\`)))
}
func (w winRemote) exists(rel string) string {
	return powershell(`if (-not (Test-Path -LiteralPath ` + psString(w.home+`\`+strings.ReplaceAll(rel, "/", `\`)) + `)) { exit 1 }`)
}
func (w winRemote) agentyard(args ...string) string {
	return link.WindowsWord(w.bin()) + " " + strings.Join(args, " ")
}

// probeWindows asks a machine where uname failed whether it's Windows:
// it prints its OS, CPU and home folder, one a line.
var probeWindows = powershell(`[Environment]::OSVersion.Platform; $env:PROCESSOR_ARCHITECTURE; $HOME`)

// windowsOf reads probeWindows' answer.
func windowsOf(out string) (arch, home string, ok bool) {
	f := strings.Fields(strings.ReplaceAll(out, "\r", ""))
	if len(f) < 3 || f[0] != "Win32NT" {
		return "", "", false
	}
	// The home folder may hold spaces: it's the rest of the answer.
	home = strings.TrimSpace(out[strings.Index(out, f[2]):])
	switch f[1] {
	case "AMD64":
		return "amd64", home, true
	case "ARM64":
		return "arm64", home, true
	}
	return "", "", false
}

// powershell is a command line that runs script in Windows PowerShell,
// from cmd.exe or PowerShell alike: encoded, so neither quotes it.
func powershell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}

// psString is s as a PowerShell string literal.
func psString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
