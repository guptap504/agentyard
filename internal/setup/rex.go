package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/rexcheck"
	"github.com/guptap504/agentyard/internal/versions"
)

// Rex is Rex's name where versions are looked after (internal/versions).
const Rex = "rex"

func init() {
	t := versions.Tool{Name: Rex, Label: "Rex", BuiltIn: harness.Release{Version: RexVersion, Sums: map[string]string{}, Commit: RexCommit},
		Newest: newestRex, How: "with servers made for it", Sure: true, End: rexcheck.End,
		Then: "agentyard's Rex server is on it from its next start, and no session ends for it"}
	for p, a := range rexAssets {
		t.BuiltIn.Sums[p] = a.SHA
	}
	if runtime.GOOS == "windows" {
		t.Newest = nil // the check hasn't run on Windows yet
	}
	versions.Keep(t)
}

// rexLatest is Superlogical's page of Rex's newest stable release, which its
// own install script reads.
const rexLatest = "https://blob.superlogical.com/api/releases/rex/stable"

// newestRex asks Superlogical for Rex's newest release.
func newestRex(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, rexLatest)
	if err != nil {
		return harness.Release{}, err
	}
	var page struct {
		Version, Commit string
		Artifacts       []struct{ OS, Arch, Libc, Filename, SHA256 string }
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return harness.Release{}, fmt.Errorf("Rex's newest release: %w", err)
	}
	r := harness.Release{Version: page.Version, Commit: page.Commit, Sums: map[string]string{}}
	if !toolVersionRE.MatchString(r.Version) || r.Commit == "" { // they go into a URL and a folder's name
		return harness.Release{}, fmt.Errorf("%.80q (commit %.80q) isn't a release of Rex", r.Version, r.Commit)
	}
	for _, a := range page.Artifacts {
		p := a.OS + "/" + a.Arch
		if _, ours := rexAssets[p]; ours && a.Libc == "" && a.Filename == filepath.Base(rexZipURL("", p)) {
			r.Sums[p] = a.SHA256
		}
	}
	return r, r.Check()
}

// RexInUse is the version of Rex that agentyard uses on this machine: the
// newest that passed rexcheck here, else the built-in one. Its server goes on
// as the version that started it until it's next started.
func RexInUse() string { return harness.InUse(Rex, RexVersion) }

// rexAsset is version's download for this machine.
func (o Options) rexAsset(version string) (asset, bool) {
	a, ok := o.RexAssets[o.platform()]
	if version == RexVersion || !ok {
		return a, ok
	}
	// About the same size: the download says its own.
	sum, commit := harness.SumOf(Rex, nil, version, o.platform()), harness.CommitOf(Rex, version)
	return asset{URL: rexZipURL(commit, o.platform()), SHA: sum, Size: a.Size}, sum != "" && commit != ""
}

func rexDir(o Options, version string) string { return filepath.Join(Dir(o.Home), "rex-"+version) }

// EnsureRex has runtime/bin's rex be version (RexInUse, unless that one
// doesn't work now), and records it. If that can't be had, the one that's
// there goes on. The caller serializes calls.
func EnsureRex(ctx context.Context, o Options, rep *progress.Reporter, version string) (*Tool, error) {
	o.fill()
	t, err := ensureRex(ctx, o, rep, true, version)
	if err != nil {
		return nil, err
	}
	if m, ok := o.load(); ok && *m.Rex == *t {
		return t, nil
	}
	return t, o.record(func(m *Manifest) { m.Rex = t })
}

// LinkedRex is the version of runtime/bin's rex ("": it doesn't run).
func LinkedRex(ctx context.Context, o Options) string {
	o.fill()
	return rexVersion(ctx, o, toolPath(o.GOOS, o.Home, "rex"))
}

// InstallRex gets version into the home beside the Rex in use, checks it and
// returns its program. Nothing uses it until it's the one in use.
func InstallRex(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, Rex)
	if err != nil {
		return "", err
	}
	defer done()
	return installRex(ctx, o, rep, version)
}

// RemoveRex removes agentyard's own copies of Rex that aren't one of keep,
// nor linked. The version that its server runs has to be in keep: a server
// doesn't name its folder.
func RemoveRex(ctx context.Context, o Options, keep []string) { removeTool(ctx, o, Rex, keep) }

// RexProgram is agentyard's own copy of version in home ("": none).
func RexProgram(home, version string) string {
	p := filepath.Join(rexDir(Options{Home: home}, version), exe(runtime.GOOS, "rex"))
	if version == "" || !fileExists(p) {
		return ""
	}
	return p
}

// ensureRex finds version want of Superlogical's rex (runtime/bin, the PATH,
// Rex.app), else installs it into runtime/rex-<version>. Without the
// network another version that's there will do.
func ensureRex(ctx context.Context, o Options, rep *progress.Reporter, install bool, want string) (*Tool, error) {
	rep.Begin(StepRex)
	ours := toolPath(o.GOOS, o.Home, "rex")
	linked := linkedTarget(o.GOOS, o.Home, "rex")
	have := rexVersion(ctx, o, ours)
	if have == want {
		t := &Tool{Path: ours, Version: have, Source: sourceOf(o.Home, linked)}
		rep.OK(StepRex, "Rex "+have+" ("+t.Source+")", map[string]any{"path": linked})
		return t, nil
	}
	use := func(target, v, source string) (*Tool, error) {
		if err := link(o.GOOS, o.Home, "rex", target); err != nil {
			return nil, err
		}
		return &Tool{Path: toolPath(o.GOOS, o.Home, "rex"), Version: v, Source: source}, nil
	}
	var found []string
	if p, err := o.LookPath("rex"); err == nil {
		found = append(found, p)
	}
	if o.GOOS == "darwin" {
		for _, d := range o.Apps {
			found = append(found, rexInApp(filepath.Join(d, "Rex.app")))
		}
	}
	type other struct{ target, version, source string }
	var others []other
	if have != "" {
		others = append(others, other{linked, have, sourceOf(o.Home, linked)})
	}
	for _, p := range found {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		switch v := rexVersion(ctx, o, target); v {
		case "":
			rep.Info(StepRex, p+" isn't Superlogical's Rex (Homebrew's rex is another program): it's left alone", nil)
		case want:
			if !install {
				rep.Info(StepRex, "Rex "+v+" at "+p+": setup will use it", nil)
				return nil, ErrMissing
			}
			t, err := use(target, v, p)
			if err == nil {
				rep.OK(StepRex, "Rex "+v+", already installed at "+p, map[string]any{"path": target})
			}
			return t, err
		default:
			rep.Info(StepRex, fmt.Sprintf("Rex %s at %s isn't the version agentyard uses (%s): it's left as it is, and agentyard uses its own", v, p, want), nil)
			others = append(others, other{target, v, p})
		}
	}
	if !install {
		a, ok := o.rexAsset(want)
		if !ok {
			return nil, fmt.Errorf("no Rex %s for %s", want, o.platform())
		}
		rep.Info(StepRex, fmt.Sprintf("Rex %s will be downloaded from Superlogical (%s)", want, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	bin, err := InstallRex(ctx, o, rep, want)
	if err != nil {
		for _, x := range others { // the linked one, else the user's own
			if harness.Avoided(Rex, x.version) {
				continue
			}
			rep.Warn(StepRex, fmt.Sprintf("Rex %s: %s: agentyard goes on with %s", want, err, x.version), nil)
			return use(x.target, x.version, x.source)
		}
		return nil, err
	}
	t, err := use(bin, want, installedByAgentyard)
	if err == nil {
		rep.OK(StepRex, "Rex "+want+" installed in "+filepath.Dir(bin), map[string]any{"path": bin})
	}
	return t, err
}

// installRex downloads version's build into its own folder, unless it's
// there, and returns its program.
func installRex(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	dir := rexDir(o, version)
	bin := filepath.Join(dir, exe(o.GOOS, "rex"))
	if rexVersion(ctx, o, bin) == version {
		return bin, nil
	}
	a, ok := o.rexAsset(version)
	if !ok {
		return "", fmt.Errorf("no Rex %s for %s", version, o.platform())
	}
	rep.Start(StepRex, fmt.Sprintf("downloading Rex %s from Superlogical (%s)", version, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepRex, "downloading Rex "+version, a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	if filepath.Ext(a.URL) == ".deb" {
		terminfo := filepath.Join(o.User, ".terminfo")
		if config.SpaceID(o.Home) != "" {
			terminfo = config.SpaceTerminfo(o.Home) // $TERMINFO_DIRS names it (config.EnterSpace)
		}
		err = unpackRexDeb(file, dir, terminfo)
	} else {
		err = unzip(file, dir, 0) // all of it: Rex runs programs that come beside it
	}
	if err != nil {
		return "", fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
	}
	if o.GOOS == "darwin" && version != RexVersion { // whose zip has none: its checksum is built in
		if err := checkSigned(ctx, o, bin, RexTeam); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	if v := rexVersion(ctx, o, bin); v != version {
		return "", fmt.Errorf("the unpacked rex (%s) reports %q, not %s", bin, v, version)
	}
	return bin, nil
}
