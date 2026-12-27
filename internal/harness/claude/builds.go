package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// releases is where Anthropic's own installer gets Claude Code's builds and
// their checksums, by "<version>/".
const releases = "https://downloads.claude.ai/claude-code-releases/"

// builds are each platform's build under a version there.
var builds = map[string]string{
	"linux/amd64":      "linux-x64/claude",
	"linux/arm64":      "linux-arm64/claude",
	"linux/amd64/musl": "linux-x64-musl/claude",
	"linux/arm64/musl": "linux-arm64-musl/claude",
	"darwin/arm64":     "darwin-arm64/claude",
	"darwin/amd64":     "darwin-x64/claude",
	"windows/amd64":    "win32-x64/claude.exe",
	"windows/arm64":    "win32-arm64/claude.exe",
}

// Pins are the SHA-256 of each build of the version agentyard has built in,
// by version, then "os/arch" (and "/musl"): the release's manifest.json.
var Pins = map[string]map[string]string{
	"2.1.358": {
		"linux/amd64":      "b4867406bbf4053e627d466a46dde08b509962e4f0cd240deefc08ed440617d5",
		"linux/arm64":      "8e28298e689f84b8fbe66f09ecf9acade601a50383a2bf4631bb33dd1c21c401",
		"linux/amd64/musl": "ef4c574a90b1cfe128cd39f4a607567fad10312e130db64057e9a60ed3c4c3ac",
		"linux/arm64/musl": "a2230d0f55f27861ab333ed08f6ca78b995e67e7834e4de0f19c07c3f909ae96",
		"darwin/arm64":     "82c0947e258f28cc8531d6d37fb367f06f2731c9bc06368a54038250c34b8d89",
		"darwin/amd64":     "eecc86ad5372e942031159798bd6a37d2652a57fc750fabde95469ee72310870",
		"windows/amd64":    "3aa9da6362ba934b2fd096415918aab8281aa8c9d0fd03341477de9fbfaf5454",
		"windows/arm64":    "bc9602da2682680a21fdd6452c4abf99551d1cb2b119401a739c87b6fb370c1e",
	},
}

// Build is Claude Code's download of version for platform.
func Build(version, platform string) (harness.Artifact, bool) {
	sum := harness.SumOf(Name, Pins, version, platform)
	if sum == "" || builds[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: releases + version + "/" + builds[platform], Name: path.Base(builds[platform]), Sum: sum}, true
}

// newest is the newest Claude Code out.
func newest(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, releases+"latest")
	if err != nil {
		return harness.Release{}, err
	}
	r := harness.Release{Version: strings.TrimSpace(string(b)), Sums: map[string]string{}}
	if err := harness.CheckVersion(r.Version); err != nil {
		return harness.Release{}, err
	}
	if b, err = get(ctx, releases+r.Version+"/manifest.json"); err != nil {
		return harness.Release{}, err
	}
	var m struct {
		Platforms map[string]struct{ Checksum string }
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return harness.Release{}, fmt.Errorf("Claude Code %s's manifest: %w", r.Version, err)
	}
	for platform, file := range builds {
		if s := m.Platforms[path.Dir(file)].Checksum; s != "" {
			r.Sums[platform] = s
		}
	}
	return r, r.Check()
}

// hostScript installs version on macOS or Linux (sh, $1 the version).
func hostScript(version string) string {
	return pinned(version).Sh(harness.InstallDir(Name, version), `"$d"`, "download") + `chmod 755 "$t"
mv -f "$t" "$d/claude"
"$d/claude" --version >/dev/null
`
}

// winScript installs it on Windows: PowerShell, a script block the version
// is appended to as its argument.
func winScript(version string) string {
	return pinned(version).PowerShell(harness.InstallDir(Name, version), false) + `New-Item -ItemType Directory -Force -Path $d | Out-Null
$t = Join-Path $d 'claude.download'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t
if ((Get-FileHash -Algorithm $alg $t).Hash.ToLower() -ne $sha) { Remove-Item $t; throw 'the Claude Code download does not match its checksum' }
Unblock-File $t
$f = Join-Path $d 'claude.exe'
Move-Item -Force $t $f
& $f --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Claude Code $v doesn't run" }
} `
}

// pinned is the build these scripts install.
func pinned(version string) harness.Pinned {
	return harness.Pinned{Pins: "Claude Code", Name: "Claude Code", Version: version, Artifact: Build}
}
