package agy

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HostDir is where setup installs the pinned agy for unisolated agents,
// under the user's home: user-level, never root.
func HostDir(version string) string { return harness.InstallDir(Name, version) }

// probeArgs check an agy takes --gemini_dir (a hidden flag agentyard
// needs); it must come before any subcommand.
var probeArgs = []string{"--gemini_dir=" + filepath.Join(".", ".agentyard-agy-probe"), "--version"}

// hostInstall is setup's install of agy for agents with no isolation: the
// pinned build for this OS and architecture, sha-checked (and on Windows
// Authenticode-checked: Google LLC), into HostDir as the user. An agy the
// user has already (on the PATH) is used instead when it's at least
// MinVersion and takes --gemini_dir.
func hostInstall(version string) *harness.HostInstall {
	return &harness.HostInstall{
		Version:   version,
		Script:    hostScript(version),
		WinScript: winScript(version),
		Via:       "the build from Google's download bucket (checked against its published checksum)",
		WinVia:    "the build from Google's download bucket (its published checksum and its Google LLC signature checked)",
		Local:     HostDir(version),
		Link:      "agy",
		Probe:     probeArgs,
		SignIn:    "agents use this account's agy login (read from the OS keyring) when there is one, else agy asks you to sign in once in an agent's window; or set auth: { agy: { api_key: keychain:<service> } }",
		Download:  filepath.Join(HostDir(version), "*download*"), // the scripts download to download*, or <name>.download
		Package:   harness.PackageURL(Build, version),
	}
}

// hostScript installs the pinned agy on macOS or Linux (sh, $1 the
// version).
func hostScript(version string) string {
	head := pinned(version).Sh(filepath.ToSlash(HostDir(version)), `"$d"`, "download.tar.gz")
	return head + `tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/antigravity"
ln -sf antigravity "$d/agy"
cd "$d" && ./agy --gemini_dir=./.agentyard-agy-probe --version >/dev/null 2>&1 || { echo "agy $1 doesn't take --gemini_dir, which agentyard needs" >&2; exit 1; }
`
}

// winScript installs the pinned agy on Windows: PowerShell, a script
// block the version is appended to as its argument.
func winScript(version string) string {
	return pinned(version).PowerShell(HostDir(version), false) + `New-Item -ItemType Directory -Force -Path $d | Out-Null
$f = Join-Path $d 'agy.exe'
$tmp = "$f.download"
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $tmp
if ((Get-FileHash -Algorithm $alg $tmp).Hash.ToLower() -ne $sha) { Remove-Item $tmp; throw 'the agy download does not match its checksum' }
$sig = Get-AuthenticodeSignature $tmp
if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=Google LLC') { Remove-Item $tmp; throw "the agy download is not signed by Google LLC ($($sig.Status))" }
Unblock-File $tmp
Move-Item -Force $tmp $f
Push-Location $d; & $f --gemini_dir=.\.agentyard-agy-probe --version | Out-Null; $ok = $LASTEXITCODE -eq 0; Pop-Location
if (-not $ok) { throw "agy $v doesn't take --gemini_dir, which agentyard needs" }
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "agy", Name: "agy", Version: version, Artifact: Build}
}
