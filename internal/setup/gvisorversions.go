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
	"time"

	"github.com/guptap504/agentyard/internal/gvisorcheck"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

const (
	gvisorReleases = "https://storage.googleapis.com/gvisor/releases/release/"
	gvisorList     = "https://storage.googleapis.com/storage/v1/b/gvisor/o?prefix=releases/release/&delimiter=/&fields=prefixes,nextPageToken"
)

// gvisorArchs are the platforms gVisor runs on, as its releases name them.
var gvisorArchs = map[string]string{"linux/amd64": "x86_64", "linux/arm64": "aarch64"}

func gvisorURL(version, platform string) string {
	return gvisorReleases + version + "/" + gvisorArchs[platform] + "/gvisor.tar.zstd"
}

func init() {
	t := versions.Tool{Name: spec.GVisorTool, Label: "gVisor", BuiltIn: harness.Release{Version: GVisorVersion, Sums: map[string]string{}},
		Newest: newestGVisor, Every: 7 * 24 * time.Hour, // there's one every day, of 65 MB
		How: "with a sandbox made for it", Sure: true, End: gvisorcheck.End}
	for p, a := range gvisorAssets {
		t.BuiltIn.Sums[p] = a.SHA
	}
	if runtime.GOOS != "linux" {
		t.Newest = nil // it runs only there
	}
	versions.Keep(t)
}

// GVisorInUse is the version of gVisor that new sandboxes start with on this
// machine: the newest that passed gvisorcheck here, else the built-in one.
func GVisorInUse() string { return harness.InUse(spec.GVisorTool, GVisorVersion) }

// A release's folder is its day and which of that day's it is: the one
// without the number changes when there's another that day.
var (
	gvisorPrefixRE  = regexp.MustCompile(`^releases/release/([0-9]{8}\.[0-9]+)/$`)
	gvisorVersionRE = regexp.MustCompile(`^[0-9]{8}(\.[0-9]+)?$`)
)

// newestGVisor finds gVisor's newest release among the folders of its
// bucket: "latest" doesn't say which one it is.
func newestGVisor(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	day, _, _ := strings.Cut(GVisorInUse(), ".")
	url, r := gvisorList+"&startOffset=releases/release/"+day, harness.Release{Sums: map[string]string{}}
	for next, pages := "", 0; pages < 20; pages++ {
		u := url
		if next != "" {
			u += "&pageToken=" + next
		}
		b, err := get(ctx, u)
		if err != nil {
			return harness.Release{}, err
		}
		var page struct {
			Prefixes      []string
			NextPageToken string
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return harness.Release{}, fmt.Errorf("gVisor's releases: %w", err)
		}
		for _, p := range page.Prefixes {
			if m := gvisorPrefixRE.FindStringSubmatch(p); m != nil && (r.Version == "" || harness.Older(r.Version, m[1])) {
				r.Version = m[1]
			}
		}
		if next = page.NextPageToken; next == "" || !regexp.MustCompile(`^[\w=-]+$`).MatchString(next) {
			break
		}
	}
	if r.Version == "" {
		return harness.Release{}, fmt.Errorf("gVisor's releases don't have one since %s", day)
	}
	for p := range gvisorArchs {
		b, err := get(ctx, gvisorURL(r.Version, p)+".sha512")
		if err != nil {
			return harness.Release{}, err // it may be on its way up
		}
		sum, _, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
		r.Sums[p] = sum
	}
	return r, r.Check()
}

// gvisorAsset is version's download for this machine.
func (o Options) gvisorAsset(version string) (asset, bool) {
	assets := gvisorAssets
	if o.GVisorAssets != nil {
		assets = o.GVisorAssets
	}
	a, ok := assets[o.platform()]
	if version == GVisorVersion || !ok {
		return a, ok
	}
	// About the same size: the download says its own.
	sum := harness.SumOf(spec.GVisorTool, nil, version, o.platform())
	return asset{URL: gvisorURL(version, o.platform()), SHA: sum, Size: a.Size}, sum != ""
}

// InstallGVisor gets version into the home beside the one in use, and
// returns its runsc. Nothing starts with it until it's the one in use.
func InstallGVisor(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	a, ok := o.gvisorAsset(version)
	if !ok {
		return "", fmt.Errorf("gVisor %s has no build for %s", version, o.platform())
	}
	runsc := filepath.Join(gvisorDir(o.Home, version), "runsc")
	if fileExists(runsc) {
		return runsc, nil
	}
	rep.Begin(StepGVisor)
	return runsc, installGVisor(ctx, o, version, a, rep)
}

// EnsureGVisor gets the version of gVisor in use ready for a new sandbox: the
// user may have chosen one that was removed since. If it can't be had,
// sandboxes start with the last one that ran here (spec.GVisorEnv.Bin).
func EnsureGVisor(ctx context.Context, o Options, rep *progress.Reporter) error {
	version := GVisorInUse()
	_, err := InstallGVisor(ctx, o, rep, version)
	if err != nil && ctx.Err() == nil {
		rep.Warn(StepGVisor, fmt.Sprintf("gVisor %s: %s: agents go on with the last one that ran here", version, err), nil)
		return nil
	}
	return err
}

// versionOfRunsc is the folder that a runsc of the home's is in.
func versionOfRunsc(p string) string { return filepath.Base(filepath.Dir(p)) }

// RemoveGVisor removes the versions of gVisor in the home that aren't one of
// keep, nor setup's, nor the last that ran, nor what a sandbox runs under.
func RemoveGVisor(ctx context.Context, o Options, keep []string) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, spec.GVisorTool)
	if err != nil {
		return
	}
	defer done()
	keep = append(slices.Clone(keep), versionOfRunsc((&spec.GVisorEnv{Root: filepath.Join(Dir(o.Home), "gvisor", "state")}).Last()))
	if m, _ := o.load(); m.GVisor != nil {
		keep = append(keep, versionOfRunsc(m.GVisor.Runsc))
	}
	dirs, _ := filepath.Glob(filepath.Join(Dir(o.Home), "gvisor", "*"))
	for _, dir := range dirs {
		if v := filepath.Base(dir); !gvisorVersionRE.MatchString(v) || slices.Contains(keep, v) {
			continue
		}
		if used, err := sys.Running(ctx, dir); err != nil || used {
			continue
		}
		_ = os.RemoveAll(dir)
	}
}
