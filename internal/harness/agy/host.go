package agy

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned agy for unisolated agents,
// under the user's home: user-level, never root.
var HostDir = filepath.Join(".local", "share", "agentyard", "agy-"+Version)

// probeArgs check an agy takes --gemini_dir (a hidden flag agentyard
// needs); it must come before any subcommand.
var probeArgs = []string{"--gemini_dir=" + filepath.Join(".", ".agentyard-agy-probe"), "--version"}

// hostInstall is setup's install of agy for agents with no isolation: the
// pinned build for this OS and architecture, sha-checked (and on Windows
// Authenticode-checked: Google LLC), into HostDir as the user. An agy the
// user has already (on the PATH) is used instead when it's at least
// MinVersion and takes --gemini_dir.
func hostInstall() *harness.HostInstall {
	return &harness.HostInstall{
		Version:   Version,
		Script:    hostScript(),
		WinScript: winScript(),
		Via:       "the pinned build from Google's download bucket (sha256-checked)",
		WinVia:    "the pinned build from Google's download bucket (sha256 and its Google LLC signature checked)",
		Local:     HostDir,
		Link:      "agy",
		Probe:     probeArgs,
		SignIn:    "agents use this account's agy login (read from the OS keyring) when there is one, else agy asks you to sign in once in an agent's window; or set auth: { agy: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir, "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, Version),
	}
}

// hostScript installs the pinned agy on macOS or Linux (sh, $1 the
// version).
func hostScript() string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "[ \"$1\" = %s ] || { echo \"agentyard pins agy %s, not $1\" >&2; exit 1; }\n", Version, Version)
	b.WriteString("case \"$(uname -s)/$(uname -m)\" in\n")
	for _, c := range []struct{ match, platform string }{
		{"Linux/x86_64|Linux/amd64", "linux/amd64"}, {"Linux/aarch64|Linux/arm64", "linux/arm64"},
		{"Darwin/arm64", "darwin/arm64"}, {"Darwin/x86_64", "darwin/amd64"},
	} {
		if art, ok := Build(Version, c.platform); ok {
			fmt.Fprintf(&b, "%s) u=%s sha=%s ;;\n", c.match, art.URL, art.SHA256)
		}
	}
	b.WriteString("*) echo \"agentyard has no pinned agy $1 for $(uname -s)/$(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "d=\"$HOME/%s\"\n", filepath.ToSlash(HostDir))
	b.WriteString(`mkdir -p "$d"
t="$d/download.tar.gz"
curl -fsSL -o "$t" "$u"
if command -v sha256sum >/dev/null 2>&1; then echo "$sha  $t" | sha256sum -c - >/dev/null; else echo "$sha  $t" | shasum -a 256 -c - >/dev/null; fi
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/antigravity"
ln -sf antigravity "$d/agy"
cd "$d" && ./agy --gemini_dir=./.agentyard-agy-probe --version >/dev/null 2>&1 || { echo "agy $1 doesn't take --gemini_dir, which agentyard needs" >&2; exit 1; }
`)
	return b.String()
}

// winScript installs the pinned agy on Windows: PowerShell, a script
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
if ($v -ne '%s') { throw "agentyard pins agy %s, not $v" }
switch ($env:PROCESSOR_ARCHITECTURE) { 'AMD64' { $u = '%s'; $sha = '%s' }%s default { throw "agentyard has no pinned agy for $env:PROCESSOR_ARCHITECTURE" } }
$d = Join-Path $env:USERPROFILE '%s'
New-Item -ItemType Directory -Force -Path $d | Out-Null
$f = Join-Path $d 'agy.exe'
$tmp = "$f.download"
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $tmp
if ((Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLower() -ne $sha) { Remove-Item $tmp; throw 'the agy download does not match its pinned sha256' }
$sig = Get-AuthenticodeSignature $tmp
if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=Google LLC') { Remove-Item $tmp; throw "the agy download is not signed by Google LLC ($($sig.Status))" }
Unblock-File $tmp
Move-Item -Force $tmp $f
Push-Location $d; & $f --gemini_dir=.\.agentyard-agy-probe --version | Out-Null; $ok = $LASTEXITCODE -eq 0; Pop-Location
if (-not $ok) { throw "agy $v doesn't take --gemini_dir, which agentyard needs" }
} `, Version, Version, amd.URL, amd.SHA256, arms, HostDir)
}
