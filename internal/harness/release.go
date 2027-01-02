package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Release is a version its publisher has out, with the checksum they
// publish of each platform's build ("os/arch"): SHA-256 or SHA-512, in hex.
type Release struct {
	Version string            `json:"version"`
	Sums    map[string]string `json:"sums,omitempty"`
	// Commit is in its builds' addresses, for a publisher that has it there.
	Commit string `json:"commit,omitempty"`
	// Build is what else its builds' names have after the version, for a
	// publisher that has it there.
	Build string `json:"build,omitempty"`
	// From is the repository of a plugin that isn't from agentyard's own. Its
	// number says nothing beside one of another.
	From string `json:"from,omitempty"`
}

// ArtifactsOf are an adapter's pinned builds, for its Info.
func ArtifactsOf(pins map[string]map[string]string, build func(version, platform string) (Artifact, bool)) map[string]map[string]Artifact {
	out := map[string]map[string]Artifact{}
	for v, sums := range pins {
		out[v] = map[string]Artifact{}
		for p := range sums {
			out[v][p], _ = build(v, p)
		}
	}
	return out
}

// BuiltIn is the release that's built into agentyard.
func BuiltIn(in Info) Release {
	r := Release{Version: in.Version, Sums: map[string]string{}}
	for p, a := range in.Artifacts[in.Version] {
		r.Sums[p] = a.Sum
	}
	return r
}

// Fetch gets a small public page (a list of releases, a manifest).
type Fetch func(ctx context.Context, url string) ([]byte, error)

// The versions this machine knows of beside those built in, and the one its
// agents use, by harness: this home's record (internal/versions), which each
// agentyard program reads at its start. The built-in version is what's used
// until there's one.
var known struct {
	sync.RWMutex
	sums  map[string]map[string]Release
	inUse map[string]string
	avoid map[string]string
	kept  map[string]bool
}

// Know adds a release of harness name to those that can be installed.
func Know(name string, r Release) {
	known.Lock()
	defer known.Unlock()
	if known.sums == nil {
		known.sums = map[string]map[string]Release{}
	}
	if known.sums[name] == nil {
		known.sums[name] = map[string]Release{}
	}
	known.sums[name][r.Version] = r
}

// Use has agents use version of harness name ("": the built-in one).
func Use(name, version string) {
	known.Lock()
	defer known.Unlock()
	if known.inUse == nil {
		known.inUse = map[string]string{}
	}
	known.inUse[name] = version
}

// Avoid keeps agents off version of harness name, which didn't work here
// ("": off none), the user's own copy of it too.
func Avoid(name, version string) {
	known.Lock()
	defer known.Unlock()
	if known.avoid == nil {
		known.avoid = map[string]string{}
	}
	known.avoid[name] = version
}

// Keep has agents use the version of harness name that Use says and no
// other, the user's own newer copy neither: the user chose it.
func Keep(name string, on bool) {
	known.Lock()
	defer known.Unlock()
	if known.kept == nil {
		known.kept = map[string]bool{}
	}
	known.kept[name] = on
}

// Kept reports whether the user chose the version of harness name.
func Kept(name string) bool {
	known.RLock()
	defer known.RUnlock()
	return known.kept[name]
}

// Plain is a version as its program says it: without the number of its
// build.
func Plain(v string) string { v, _, _ = strings.Cut(v, "-"); return v }

// Avoided reports whether version of harness name didn't work here: v is
// what the program says of itself, which may lack the build's number.
func Avoided(name, v string) bool {
	known.RLock()
	defer known.RUnlock()
	bad := known.avoid[name]
	return bad != "" && Plain(v) == Plain(bad)
}

// InUse is the version agents use of harness name, or pin, the built-in one.
func InUse(name, pin string) string {
	known.RLock()
	defer known.RUnlock()
	if v := known.inUse[name]; v != "" {
		return v
	}
	return pin
}

// InstallDir is the folder a version of harness name is installed in for
// unisolated agents, under the folder of agentyard's own installs: all of
// it, so removing it removes that version.
func InstallDir(name, version string) string { return name + "-" + version }

// VersionOf is the version agents use of a.
func VersionOf(a Adapter) string { return InUse(a.Info().Name, a.Info().Version) }

// SumOf is the checksum of version's build for platform: pins' (an
// adapter's built-in ones), else a release's this machine knows of; "" for
// none.
func SumOf(name string, pins map[string]map[string]string, version, platform string) string {
	if s := pins[version][platform]; s != "" {
		return s
	}
	known.RLock()
	defer known.RUnlock()
	return known.sums[name][version].Sums[platform]
}

// CommitOf is the Commit of a release this machine knows of.
func CommitOf(name, version string) string {
	known.RLock()
	defer known.RUnlock()
	return known.sums[name][version].Commit
}

// BuildOf is the Build of a release this machine knows of.
func BuildOf(name, version string) string {
	known.RLock()
	defer known.RUnlock()
	return known.sums[name][version].Build
}

// VersionsOf are the versions of name that can be installed, sorted.
func VersionsOf(name string, pins map[string]map[string]string) []string {
	known.RLock()
	defer known.RUnlock()
	out := slices.Collect(maps.Keys(pins))
	for v, r := range known.sums[name] {
		if len(r.Sums) > 0 && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// Sha is the program that checks an artifact's checksum on Linux
// ("sha256sum").
func (a Artifact) Sha() string {
	if len(a.Sum) == 128 {
		return "sha512sum"
	}
	return "sha256sum"
}

// A checksum and a version end up in install scripts: nothing else does.
var (
	sumRE     = regexp.MustCompile(`^([0-9a-f]{64}|[0-9a-f]{128})$`)
	commitRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	buildRE   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,99}$`)
	versionRE = regexp.MustCompile(`^\d+(\.\d+)+(-[0-9A-Za-z.]+)?$`)
)

// CheckVersion says what's wrong with a version that was read off the
// network.
func CheckVersion(v string) error {
	if len(v) > 64 || !versionRE.MatchString(v) {
		return fmt.Errorf("%.80q isn't a version", v)
	}
	return nil
}

// Check says what's wrong with a release that was read off the network.
func (r Release) Check() error {
	if err := CheckVersion(r.Version); err != nil {
		return err
	}
	if len(r.Sums) == 0 {
		return fmt.Errorf("%s has no checksums", r.Version)
	}
	if r.Commit != "" && !commitRE.MatchString(r.Commit) {
		return fmt.Errorf("%s has no commit, but %.80q", r.Version, r.Commit)
	}
	if r.Build != "" && !buildRE.MatchString(r.Build) {
		return fmt.Errorf("%s has no build, but %.80q", r.Version, r.Build)
	}
	for p, s := range r.Sums {
		if !sumRE.MatchString(s) {
			return fmt.Errorf("%s's build for %s has no checksum", r.Version, p)
		}
	}
	return nil
}

// GitHubRelease is the newest release of repo ("owner/name"), or that of
// version, whose tag is prefix and the version. builds are each platform's
// file; a platform whose file the release lacks is left out.
func GitHubRelease(ctx context.Context, get Fetch, repo, prefix, version string, builds map[string]string) (Release, error) {
	at := "latest"
	if version != "" {
		if err := CheckVersion(version); err != nil {
			return Release{}, err
		}
		at = "tags/" + prefix + version
	}
	b, err := get(ctx, "https://api.github.com/repos/"+repo+"/releases/"+at)
	if err != nil {
		return Release{}, err
	}
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name, Digest string }
	}
	if err := json.Unmarshal(b, &rel); err != nil {
		return Release{}, fmt.Errorf("%s's newest release: %w", repo, err)
	}
	v, ok := strings.CutPrefix(rel.Tag, prefix)
	if !ok {
		return Release{}, fmt.Errorf("%s's newest release is %.80q, not %s…", repo, rel.Tag, prefix)
	}
	r := Release{Version: v, Sums: map[string]string{}}
	for platform, file := range builds {
		for _, a := range rel.Assets {
			if sum, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && a.Name == path.Base(file) {
				r.Sums[platform] = sum
			}
		}
	}
	if len(r.Sums) == 0 {
		return Release{}, fmt.Errorf("%s's release %s has none of the builds agentyard installs", repo, v)
	}
	return r, r.Check()
}

// Older reports whether dotted version v is older than min (the parts
// before any "-" compared as numbers; one that doesn't parse is older).
func Older(v, min string) bool {
	num := func(s string) []int {
		s, _, _ = strings.Cut(s, "-")
		var out []int
		for p := range strings.SplitSeq(s, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	a, b := num(v), num(min)
	if a == nil {
		return true
	}
	for i := range max(len(a), len(b)) {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}
