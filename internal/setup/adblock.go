package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/adblock"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// AdBlocker is the name of the browser pane's ad blocker, uBlock Origin Lite,
// where versions are looked after (internal/versions). It's an extension that
// Chromium loads from its folder, only on a machine whose user turned it on.
// (uBlock Origin itself is of a kind that Chromium runs no more.) It has a
// licence of its own, the GPL, so it's downloaded and never in agentyard.
const AdBlocker = "ublock"

// AdBlockerVersion is the one built into agentyard, and its SHA-256 as GitHub
// has it. It's the same on every platform.
const (
	AdBlockerVersion = "2026.1228.1533"
	adBlockerSum     = "df2da56b58a3322df722771caad81fdf334a482f44254f9f010956d978a7daf0"
	adBlockerSize    = 9_500_000
	adBlockerRepo    = "uBlockOrigin/uBOL-home"
)

func init() {
	t := versions.Tool{Name: AdBlocker, Label: "Ad blocker (uBlock Origin Lite)", BuiltIn: adBlockerRelease(AdBlockerVersion, adBlockerSum), Newest: newestAdBlocker,
		How: "with a page of its own", Then: "it's used when the browser next starts"}
	if !BrowserSupported() {
		t.Newest = nil
	}
	versions.Keep(t)
}

func adBlockerRelease(version, sum string) harness.Release {
	r := harness.Release{Version: version, Sums: map[string]string{}}
	for p := range browserPlatforms {
		r.Sums[p] = sum
	}
	return r
}

func newestAdBlocker(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, "https://api.github.com/repos/"+adBlockerRepo+"/releases/latest")
	if err != nil {
		return harness.Release{}, err
	}
	var page struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name, Digest string }
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return harness.Release{}, fmt.Errorf("uBlock Origin Lite's newest release: %w", err)
	}
	if !toolVersionRE.MatchString(page.Tag) { // it goes into a URL and a folder's name
		return harness.Release{}, fmt.Errorf("%.80q isn't a version of uBlock Origin Lite", page.Tag)
	}
	for _, a := range page.Assets {
		if sum, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && a.Name == filepath.Base(adBlockerURL(page.Tag)) {
			r := adBlockerRelease(page.Tag, sum)
			return r, r.Check()
		}
	}
	return harness.Release{}, fmt.Errorf("uBlock Origin Lite %s has no build for Chromium with a checksum", page.Tag)
}

func adBlockerURL(version string) string {
	return "https://github.com/" + adBlockerRepo + "/releases/download/" + version + "/uBOLite_" + version + ".chromium.zip"
}

func adBlockerDirs(home string) string         { return filepath.Join(Dir(home), AdBlocker) }
func adBlockerDir(home, version string) string { return filepath.Join(adBlockerDirs(home), version) }

func adBlockerReady(dir string) bool {
	return fileExists(dir+"."+browserPassed) && fileExists(filepath.Join(dir, "manifest.json"))
}

// PassAdBlocker notes that the version in dir passed its check. The note is
// beside the folder, which is Chromium's.
func PassAdBlocker(dir string) error { return os.WriteFile(dir+"."+browserPassed, nil, 0o644) }

// AdBlockerInUse is the version to use: the user's choice, else the newest
// that passed its check here, else the built-in one.
func AdBlockerInUse() string { return harness.InUse(AdBlocker, AdBlockerVersion) }

// AdBlockerInstalled is the version that a browser starts with now, and its
// folder: the one in use, or while that one isn't here the newest that is.
func AdBlockerInstalled(home string) (dir, version string, ok bool) {
	if v := AdBlockerInUse(); adBlockerReady(adBlockerDir(home, v)) {
		return adBlockerDir(home, v), v, true
	}
	all, _ := filepath.Glob(filepath.Join(adBlockerDirs(home), "*", "manifest.json"))
	for _, p := range all {
		d := filepath.Dir(p)
		v := filepath.Base(d)
		if toolVersionRE.MatchString(v) && !harness.Avoided(AdBlocker, v) && adBlockerReady(d) && (version == "" || harness.Older(version, v)) {
			dir, version = d, v
		}
	}
	return dir, version, version != ""
}

// InstallAdBlocker gets version into the home, beside the one in use, and
// returns its folder. No browser starts with it before it passed its check
// (PassAdBlocker).
func InstallAdBlocker(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	if browserPlatforms[o.platform()] == "" {
		return "", ErrNoBrowser
	}
	done, err := oneInstall(ctx, o.Home, AdBlocker)
	if err != nil {
		return "", err
	}
	defer done()
	dir := adBlockerDir(o.Home, version)
	if fileExists(filepath.Join(dir, "manifest.json")) {
		return dir, nil
	}
	sum := sumOf(AdBlocker, adBlockerRelease(AdBlockerVersion, adBlockerSum), version, o.platform())
	if sum == "" || !toolVersionRE.MatchString(version) {
		return "", fmt.Errorf("agentyard knows no ad blocker %.80q", version)
	}
	a := asset{URL: adBlockerURL(version), SHA: sum, Size: adBlockerSize}
	rep.Start(AdBlocker, "downloading uBlock Origin Lite "+version+" ("+mb(a.Size)+")", map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(AdBlocker, "downloading uBlock Origin Lite", a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	if err := unzip(file, dir, 0); err != nil {
		return "", fmt.Errorf("unpacking uBlock Origin Lite: %w", err)
	}
	if err := nameExtension(filepath.Join(dir, "manifest.json")); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("uBlock Origin Lite's download: %w", err)
	}
	return dir, nil
}

// nameExtension gives the extension whose manifest that is the name that Chromium
// knows it by (adblock.ID). One without a key is named by its
// folder: each version would be another, with nothing of what the one before
// it kept.
func nameExtension(manifest string) error {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if m["key"], err = json.Marshal(adblock.Key); err != nil {
		return err
	}
	if b, err = json.MarshalIndent(m, "", "  "); err != nil {
		return err
	}
	return os.WriteFile(manifest, b, 0o644)
}

// DropAdBlocker removes every version, unless a browser runs that has one.
func DropAdBlocker(ctx context.Context, o Options) error {
	done, err := oneInstall(ctx, o.Home, AdBlocker)
	if err != nil {
		return err
	}
	defer done()
	if used, err := sys.Running(ctx, browserDirs(o.Home)); err != nil {
		return err
	} else if used {
		return errors.New("the browser is running: close its pages, and try again a moment later")
	}
	return os.RemoveAll(adBlockerDirs(o.Home))
}

// RemoveAdBlockers removes the versions in the home that aren't one of keep,
// nor what a browser starts with now. While a browser runs, which may have
// any, none is.
func RemoveAdBlockers(ctx context.Context, o Options, keep []string) {
	done, err := oneInstall(ctx, o.Home, AdBlocker)
	if err != nil {
		return
	}
	defer done()
	if used, err := sys.Running(ctx, browserDirs(o.Home)); err != nil || used {
		return
	}
	if _, v, ok := AdBlockerInstalled(o.Home); ok {
		keep = append(slices.Clone(keep), v)
	}
	all, _ := filepath.Glob(filepath.Join(adBlockerDirs(o.Home), "*"))
	for _, p := range all {
		v := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(p), ".new"), "."+browserPassed)
		if toolVersionRE.MatchString(v) && (!slices.Contains(keep, v) || strings.HasSuffix(p, ".new")) {
			_ = os.RemoveAll(p)
		}
	}
}
