package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/progress"
)

// SmolvmRelease is a version of smolvm that its makers have out, with the
// SHA-256 of each platform's build ("os/arch"), as GitHub counted them when
// they were uploaded.
type SmolvmRelease struct {
	Version string            `json:"version"`
	Sums    map[string]string `json:"sums,omitempty"`
}

// smolvmLatest is GitHub's page of smolvm's newest release (never a draft
// or a pre-release).
const smolvmLatest = "https://api.github.com/repos/smol-machines/smolvm/releases/latest"

// smolvmPlatforms are the platforms agentyard uses smolvm on, as its
// releases name them.
var smolvmPlatforms = map[string]string{
	"darwin/arm64": "darwin-arm64", "linux/arm64": "linux-arm64", "linux/amd64": "linux-x86_64", "windows/amd64": "windows-x86_64",
}

var (
	smolvmVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256RE        = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Check reports whether r is one to install: what it says goes into a URL
// and a folder's name.
func (r SmolvmRelease) Check() error {
	if !smolvmVersionRE.MatchString(r.Version) {
		return fmt.Errorf("%q isn't a version of smolvm", r.Version)
	}
	for p, sum := range r.Sums {
		if !sha256RE.MatchString(sum) {
			return fmt.Errorf("smolvm %s's checksum for %s isn't a SHA-256", r.Version, p)
		}
	}
	return nil
}

// NewestSmolvm asks GitHub for smolvm's newest release. fetch gets a page.
func NewestSmolvm(ctx context.Context, fetch func(ctx context.Context, url string) ([]byte, error)) (SmolvmRelease, error) {
	b, err := fetch(ctx, smolvmLatest)
	if err != nil {
		return SmolvmRelease{}, err
	}
	var page struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return SmolvmRelease{}, fmt.Errorf("smolvm's newest release: %w", err)
	}
	r := SmolvmRelease{Version: strings.TrimPrefix(page.Tag, "v"), Sums: map[string]string{}}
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

// smolvmChosen is the release this process uses instead of the built-in one
// (no version: the built-in one).
var smolvmChosen struct {
	sync.RWMutex
	r SmolvmRelease
}

// UseSmolvm has this process, and what setup links from now on, use r: a
// release that passed smolvmcheck on this machine. No version is the
// built-in one again. A machine that runs goes on under the smolvm that
// started it, whose folder has to stay until then.
func UseSmolvm(r SmolvmRelease) error {
	if r.Version != "" {
		if err := r.Check(); err != nil {
			return err
		}
	}
	smolvmChosen.Lock()
	defer smolvmChosen.Unlock()
	smolvmChosen.r = r
	return nil
}

// SmolvmInUse is the version of smolvm this process uses.
func SmolvmInUse() string {
	smolvmChosen.RLock()
	defer smolvmChosen.RUnlock()
	if v := smolvmChosen.r.Version; v != "" {
		return v
	}
	return SmolvmVersion
}

// smolvmAsset is the download of the smolvm in use for this machine.
func (o Options) smolvmAsset() (asset, bool) {
	smolvmChosen.RLock()
	r := smolvmChosen.r
	smolvmChosen.RUnlock()
	if r.Version == "" || r.Version == SmolvmVersion {
		a, ok := o.SmolvmAssets[o.platform()]
		return a, ok
	}
	return o.assetOf(r)
}

func (o Options) assetOf(r SmolvmRelease) (asset, bool) {
	sum := r.Sums[o.platform()]
	size := o.SmolvmAssets[o.platform()].Size // about the same: the download says its own
	return asset{URL: smolvmURL(r.Version, o.platform()), SHA: sum, Size: size}, sum != ""
}

// InstallSmolvm gets r into the home beside the smolvm in use, checks it and
// returns its program. Nothing uses it until UseSmolvm.
func InstallSmolvm(ctx context.Context, o Options, rep *progress.Reporter, r SmolvmRelease) (string, error) {
	o.fill()
	if err := r.Check(); err != nil {
		return "", err
	}
	a, ok := o.assetOf(r)
	if !ok {
		return "", fmt.Errorf("smolvm %s has no build for %s", r.Version, o.platform())
	}
	return installSmolvm(ctx, o, rep, r.Version, a)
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
