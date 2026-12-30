package setup

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Browser is the name of the browser pane's engine, Chromium as the Chromium
// Embedded Framework (CEF) has it, where versions are looked after
// (internal/versions). It's only on a machine whose user installed it.
const Browser = "browser"

// The CEF built into agentyard: its version, the rest of its builds' names,
// and the SHA-256 that each has published beside it.
const (
	BrowserVersion = "156.0.35"
	browserBuild   = "gee5e2fa+chromium-156.0.8078.149"
)

var browserSums = map[string]string{
	"darwin/arm64":  "0e5581353f2afa0dcc514a11e64a69e3b168da04d5e85d92b8c820b69847d6fd",
	"darwin/amd64":  "a07feffbbd3ad136cdb3e088868ee222d852898b7d1c6c8165f4bb432fd0cc35",
	"windows/amd64": "4220c0606d745d0b1e2f0e268dedb98843137e22466efde4e190094d9ea89699",
	"linux/arm64":   "0b846011517d8e712add0ecb2b5642c8bc23e10c0885c45eca78819a58e2a575",
	"linux/amd64":   "97cfc0203daef493db706a177155d45ff086f6f34c6cf7dda9869c11f8cae663",
}

// browserPlatforms are the platforms that the browser pane is on, as CEF's
// builds name them.
var browserPlatforms = map[string]string{"darwin/arm64": "macosarm64", "darwin/amd64": "macosx64", "windows/amd64": "windows64",
	"linux/arm64": "linuxarm64", "linux/amd64": "linux64"}

const browserBuilds = "https://cef-builds.spotifycdn.com/"

// browserSize is about what a build is to download.
var browserSize = map[string]int64{"darwin/arm64": 117_400_000, "darwin/amd64": 117_400_000, "windows/amd64": 142_900_000,
	"linux/arm64": 320_400_000, "linux/amd64": 262_400_000}

// StepBrowser is its step in an install's progress.
const StepBrowser = "browser"

// ErrNoBrowser: there's no engine for this kind of computer.
var ErrNoBrowser = errors.New("the browser isn't on this kind of computer yet")

// BrowserSupported reports whether there's an engine for this computer.
func BrowserSupported() bool { return browserPlatforms[runtime.GOOS+"/"+runtime.GOARCH] != "" }

func init() {
	t := versions.Tool{Name: Browser, Label: "Browser (Chromium)", BuiltIn: browserBuiltIn(), Newest: NewestBrowser,
		How: "with a page of its own", Then: "it's used when the browser next starts"}
	if !BrowserSupported() {
		t.Newest = nil
	}
	versions.Keep(t)
}

func browserBuiltIn() harness.Release {
	return harness.Release{Version: BrowserVersion, Build: browserBuild, Sums: browserSums}
}

// NewestBrowser finds CEF's newest stable build that every platform of ours
// has. Its list isn't in order: older branches get fixes too.
func NewestBrowser(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, browserBuilds+"index.json")
	if err != nil {
		return harness.Release{}, err
	}
	var index map[string]struct {
		Versions []struct {
			Version string `json:"cef_version"`
			Channel string
			Files   []struct{ Type, Name string }
		}
	}
	if err := json.Unmarshal(b, &index); err != nil {
		return harness.Release{}, fmt.Errorf("CEF's builds: %w", err)
	}
	on := map[string]int{} // how many platforms have each
	for p := range browserPlatforms {
		for _, v := range index[browserPlatforms[p]].Versions {
			version, build, _ := strings.Cut(v.Version, "+")
			name := browserFile(version, build, p)
			if v.Channel == "stable" && toolVersionRE.MatchString(version) &&
				slices.ContainsFunc(v.Files, func(f struct{ Type, Name string }) bool { return f.Type == "minimal" && f.Name == name }) {
				on[v.Version]++
			}
		}
	}
	r := harness.Release{Sums: map[string]string{}}
	for v, n := range on {
		version, build, _ := strings.Cut(v, "+")
		if n == len(browserPlatforms) && (r.Version == "" || harness.Older(r.Version, version) || r.Version == version && build > r.Build) {
			r.Version, r.Build = version, build
		}
	}
	if r.Version == "" {
		return harness.Release{}, errors.New("CEF's list has no stable build for this kind of computer")
	}
	for p := range browserPlatforms {
		b, err := get(ctx, browserURL(r.Version, r.Build, p)+".sha256") // the list has SHA-1s
		if err != nil {
			return harness.Release{}, err
		}
		r.Sums[p] = strings.TrimSpace(string(b))
	}
	return r, r.Check()
}

func browserFile(version, build, platform string) string {
	return "cef_binary_" + version + "+" + build + "_" + browserPlatforms[platform] + "_minimal.tar.xz"
}

func browserURL(version, build, platform string) string {
	return browserBuilds + url.QueryEscape(browserFile(version, build, platform)) // a + stays one
}

func browserDirs(home string) string         { return filepath.Join(Dir(home), "browser") }
func browserDir(home, version string) string { return filepath.Join(browserDirs(home), version) }

// browserPassed is a file in the folder of a version that passed its check
// here. Without it no browser starts with it.
const browserPassed = "passed"

// PassBrowser notes that the version in dir passed its check.
func PassBrowser(dir string) error {
	return os.WriteFile(filepath.Join(dir, browserPassed), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

func browserReady(dir string) bool {
	return fileExists(filepath.Join(dir, browserPassed)) && dirExists(filepath.Join(dir, browsercheck.Framework))
}

func dirExists(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// BrowserInUse is the version that the browser is to start with: the user's
// choice, else the newest that passed browsercheck here, else the built-in
// one. It may not be installed (BrowserInstalled).
func BrowserInUse() string { return harness.InUse(Browser, BrowserVersion) }

// BrowserInstalled is the version that a browser starts with now, and its
// folder, which holds browsercheck.Framework: the one in use, or while that
// one isn't here the newest that is. !ok: the user hasn't installed it.
func BrowserInstalled(home string) (dir, version string, ok bool) {
	if v := BrowserInUse(); browserReady(browserDir(home, v)) {
		return browserDir(home, v), v, true
	}
	all, _ := filepath.Glob(filepath.Join(browserDirs(home), "*", browserPassed))
	for _, p := range all {
		d := filepath.Dir(p)
		v := filepath.Base(d)
		if toolVersionRE.MatchString(v) && !harness.Avoided(Browser, v) && browserReady(d) && (version == "" || harness.Older(version, v)) {
			dir, version = d, v
		}
	}
	return dir, version, version != ""
}

// InstallBrowser gets version into the home, beside the one in use, and
// returns its folder. No browser starts with it before it passed its check
// (PassBrowser).
func InstallBrowser(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	if browserPlatforms[o.platform()] == "" {
		return "", ErrNoBrowser
	}
	done, err := oneInstall(ctx, o.Home, Browser)
	if err != nil {
		return "", err
	}
	defer done()
	dir := browserDir(o.Home, version)
	framework := browsercheck.FrameworkOn(o.GOOS)
	if dirExists(filepath.Join(dir, framework)) {
		return dir, nil
	}
	build := harness.BuildOf(Browser, version)
	if version == BrowserVersion {
		build = browserBuild
	}
	sum := sumOf(Browser, browserBuiltIn(), version, o.platform())
	if sum == "" || build == "" || !toolVersionRE.MatchString(version) {
		return "", fmt.Errorf("agentyard knows no browser %.80q", version)
	}
	a := asset{URL: browserURL(version, build, o.platform()), SHA: sum, Size: browserSize[o.platform()]}
	rep.Start(StepBrowser, "downloading the browser, Chromium "+version+" ("+mb(a.Size)+")", map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepBrowser, "downloading the browser", a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	rep.Start(StepBrowser, "unpacking the browser", nil)
	if err := untarXzWith(file, dir, func(name string) string { return browserKeeps(o.GOOS, name) }, browserPart); err != nil {
		return "", fmt.Errorf("unpacking the browser: %w", err)
	}
	if !dirExists(filepath.Join(dir, framework)) {
		_ = os.RemoveAll(dir)
		return "", errors.New("the browser's download has no " + framework)
	}
	return dir, nil
}

// browserKeeps are the files of a build that agentyard keeps: what runs, and
// the licences. For a Mac that's a framework; for Windows two folders of files,
// which have to be in one.
func browserKeeps(goos, name string) string {
	_, name, _ = strings.Cut(strings.TrimPrefix(name, "./"), "/")
	if name == "LICENSE.txt" || name == "CREDITS.html" {
		return name
	}
	folder, f, _ := strings.Cut(name, "/")
	framework := browsercheck.FrameworkOn(goos)
	switch {
	case goos == "darwin":
		if folder == "Release" && strings.HasPrefix(f, framework+"/") {
			return filepath.FromSlash(f)
		}
	case (folder == "Release" || folder == "Resources") && f != "" && filepath.Ext(f) != ".lib" && f != "bootstrapc.exe" && f != "chrome-sandbox": // what's for building, and what would have to be root's
		return filepath.Join(framework, filepath.FromSlash(f))
	}
	return ""
}

// browserPart is what's kept of a file. Linux's library is 2.5 GB, of which 2.2
// are names for debuggers behind what's ever loaded.
func browserPart(rel string, r io.Reader) io.Reader {
	if filepath.Base(rel) != "libcef.so" {
		return r
	}
	return loaded(r)
}

// loaded is an ELF file up to the end of its last segment, without the sections
// behind them. Another file is as it is.
func loaded(r io.Reader) io.Reader {
	le := binary.LittleEndian
	const header, segment = 64, 56 // Elf64_Ehdr, Elf64_Phdr
	b := make([]byte, header)
	n, err := io.ReadFull(r, b)
	if b = b[:n]; err != nil || string(b[:6]) != "\x7fELF\x02\x01" || le.Uint64(b[32:]) != header || le.Uint16(b[54:]) != segment { // 64 bits, little-endian; e_phoff, e_phentsize
		return io.MultiReader(bytes.NewReader(b), r)
	}
	table := make([]byte, segment*int(le.Uint16(b[56:]))) // e_phnum
	n, err = io.ReadFull(r, table)
	b = append(b, table[:n]...)
	if err != nil {
		return io.MultiReader(bytes.NewReader(b), r)
	}
	end := uint64(len(b))
	for p := table; len(p) > 0; p = p[segment:] {
		end = max(end, le.Uint64(p[8:])+le.Uint64(p[32:])) // p_offset, p_filesz
	}
	clear(b[40:48]) // e_shoff
	clear(b[60:64]) // e_shnum, e_shstrndx
	return io.MultiReader(bytes.NewReader(b), io.LimitReader(r, int64(end)-int64(len(b))))
}

// DropBrowser removes every version, unless one runs.
func DropBrowser(ctx context.Context, o Options) error {
	done, err := oneInstall(ctx, o.Home, Browser)
	if err != nil {
		return err
	}
	defer done()
	all := browserDirs(o.Home)
	if !dirExists(all) {
		return nil
	}
	if used, err := sys.Running(ctx, all); err != nil {
		return err
	} else if used {
		return errors.New("the browser is running: close its pages, and try again a moment later")
	}
	return os.RemoveAll(all)
}

// RemoveBrowsers removes the versions in the home that aren't one of keep,
// nor what a browser starts with now, nor running.
func RemoveBrowsers(ctx context.Context, o Options, keep []string) {
	done, err := oneInstall(ctx, o.Home, Browser)
	if err != nil {
		return
	}
	defer done()
	if _, v, ok := BrowserInstalled(o.Home); ok {
		keep = append(slices.Clone(keep), v)
	}
	dirs, _ := filepath.Glob(filepath.Join(browserDirs(o.Home), "*"))
	for _, dir := range dirs {
		v := strings.TrimSuffix(filepath.Base(dir), ".new") // one whose unpacking was cut off
		if !toolVersionRE.MatchString(v) || slices.Contains(keep, filepath.Base(dir)) {
			continue
		}
		if used, err := sys.Running(ctx, dir); err != nil || used {
			continue
		}
		_ = os.RemoveAll(dir)
	}
}
