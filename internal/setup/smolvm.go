package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Smolvm is smolvm's name where versions are looked after
// (internal/versions).
const Smolvm = "smolvm"

func init() {
	t := versions.Tool{Name: Smolvm, Label: "smolvm", BuiltIn: harness.Release{Version: SmolvmVersion, Sums: map[string]string{}},
		Newest: newestSmolvm, How: "with a microVM made for it", Sure: true, End: smolvmcheck.End}
	for p, a := range smolvmAssets {
		t.BuiltIn.Sums[p] = a.SHA
	}
	if runtime.GOOS == "windows" {
		t.Newest = nil // the check hasn't run on Windows yet
	}
	versions.Keep(t)
}

// smolvmLatest is GitHub's page of smolvm's newest release (never a draft
// or a pre-release).
const smolvmLatest = "https://api.github.com/repos/smol-machines/smolvm/releases/latest"

// smolvmPlatforms are the platforms agentyard uses smolvm on, as its
// releases name them.
var smolvmPlatforms = map[string]string{
	"darwin/arm64": "darwin-arm64", "linux/arm64": "linux-arm64", "linux/amd64": "linux-x86_64", "windows/amd64": "windows-x86_64",
}

var toolVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// newestSmolvm asks GitHub for smolvm's newest release.
func newestSmolvm(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, smolvmLatest)
	if err != nil {
		return harness.Release{}, err
	}
	var page struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name, Digest string }
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return harness.Release{}, fmt.Errorf("smolvm's newest release: %w", err)
	}
	r := harness.Release{Version: strings.TrimPrefix(page.Tag, "v"), Sums: map[string]string{}}
	if !toolVersionRE.MatchString(r.Version) { // it goes into a URL and a folder's name
		return harness.Release{}, fmt.Errorf("%.80q isn't a version of smolvm", r.Version)
	}
	for p := range smolvmPlatforms {
		name := filepath.Base(smolvmURL(r.Version, p))
		for _, a := range page.Assets {
			if sum, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && a.Name == name {
				r.Sums[p] = sum
			}
		}
	}
	return r, r.Check()
}

func smolvmURL(version, platform string) string {
	ext := ".tar.gz"
	if strings.HasPrefix(platform, "windows") {
		ext = ".zip"
	}
	return "https://github.com/smol-machines/smolvm/releases/download/v" + version + "/smolvm-" + version + "-" + smolvmPlatforms[platform] + ext
}

// SmolvmInUse is the version of smolvm that agents use on this machine: the
// newest that passed smolvmcheck here, else the built-in one. A machine that
// runs goes on under the smolvm that started it.
func SmolvmInUse() string { return harness.InUse(Smolvm, SmolvmVersion) }

// smolvmAsset is version's download for this machine.
func (o Options) smolvmAsset(version string) (asset, bool) {
	a, ok := o.SmolvmAssets[o.platform()]
	if version == SmolvmVersion || !ok {
		return a, ok
	}
	// About the same size: the download says its own.
	sum := harness.SumOf(Smolvm, nil, version, o.platform())
	return asset{URL: smolvmURL(version, o.platform()), SHA: sum, Size: a.Size}, sum != ""
}

// InstallSmolvm gets version into the home beside the smolvm in use, checks
// it and returns its program. No agent uses it until it's the one in use.
func InstallSmolvm(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, Smolvm)
	if err != nil {
		return "", err
	}
	defer done()
	a, ok := o.smolvmAsset(version)
	if !ok {
		return "", fmt.Errorf("smolvm %s has no build for %s", version, o.platform())
	}
	return installSmolvm(ctx, o, rep, version, a)
}

// RemoveSmolvm removes agentyard's own copies of smolvm that aren't one of
// keep, nor linked, nor what a machine still runs under.
func RemoveSmolvm(ctx context.Context, o Options, keep []string) {
	removeTool(ctx, o, Smolvm, keep)
}

// removeTool removes agentyard's own copies of the tool name that aren't one
// of keep, nor linked, nor running.
func removeTool(ctx context.Context, o Options, name string, keep []string) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, name)
	if err != nil {
		return
	}
	defer done()
	linked := linkedTarget(o.GOOS, o.Home, name)
	dirs, _ := filepath.Glob(filepath.Join(Dir(o.Home), name+"-*"))
	for _, dir := range dirs {
		v := strings.TrimPrefix(filepath.Base(dir), name+"-")
		if !toolVersionRE.MatchString(v) || slices.Contains(keep, v) || strings.Contains(linked, string(filepath.Separator)+name+"-"+v+string(filepath.Separator)) {
			continue
		}
		if used, err := sys.Running(ctx, dir); err != nil || used {
			continue
		}
		_ = os.RemoveAll(dir)
	}
}

func smolvmDir(o Options, version string) string {
	return filepath.Join(Dir(o.Home), "smolvm-"+version)
}

// smolvmSays is the version the smolvm at path reports ("": it doesn't run).
func smolvmSays(ctx context.Context, o Options, path string) string {
	out, err := o.Run(ctx, path, "--version")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(firstLine(string(out))), "smolvm ")
}

// installSmolvm downloads a, version's build, into its own folder, unless
// it's there, and returns its program.
func installSmolvm(ctx context.Context, o Options, rep *progress.Reporter, version string, a asset) (string, error) {
	dir := smolvmDir(o, version)
	bin := filepath.Join(dir, exe(o.GOOS, "smolvm"))
	if _, err := os.Stat(bin); err == nil && smolvmSays(ctx, o, bin) == version {
		return bin, nil
	}
	rep.Start(StepSmolvm, fmt.Sprintf("downloading smolvm %s (%s)", version, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepSmolvm, "downloading smolvm "+version, a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	unpack := untarGz
	if strings.HasSuffix(a.URL, ".zip") {
		unpack = unzip
	}
	if err := unpack(file, dir, 1); err != nil {
		return "", fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
	}
	if o.GOOS == "darwin" {
		if err := checkSigned(ctx, o, filepath.Join(dir, "smolvm-bin"), ""); err != nil {
			return "", err
		}
	}
	if v := smolvmSays(ctx, o, bin); v != version {
		return "", fmt.Errorf("the unpacked smolvm reports %q, not %s", v, version)
	}
	return bin, nil
}
