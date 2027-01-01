package setup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// ownTool is a program that agentyard gets a copy of its own of: whatever
// installed another one may move, update or remove it.
type ownTool struct {
	name, label, step string
	want              string                               // the version in use
	dir               func(version string) string          // where agentyard's own is
	asset             func(version string) (asset, bool)   // its download for this machine
	install           func(version string) (string, error) // gets it, unless it's here, and returns its program
	version           func(path string) string             // what the program at path says ("": it isn't this tool)
	// theirs are where the user's own copy may be, and serves says whether one
	// at version v will do. They're used only when agentyard's can't be had.
	theirs []string
	serves func(v string) bool
	goOn   string // who goes on with another one
}

// ensureOwn has runtime/bin link agentyard's own copy of t, installed if it
// isn't here. Without the network, the one that's linked goes on if it runs,
// else the user's own; the next call tries again (see Astray).
func ensureOwn(ctx context.Context, o Options, rep *progress.Reporter, install bool, t ownTool) (*Tool, error) {
	rep.Begin(t.step)
	at := toolPath(o.GOOS, o.Home, t.name)
	linked := linkedTarget(o.GOOS, o.Home, t.name)
	have := ""
	if linked != "" {
		have = t.version(at)
	}
	if have == t.want && o.inHome(linked) {
		rep.OK(t.step, t.label+" "+have+" ("+installedByAgentyard+")", map[string]any{"path": linked})
		return &Tool{Path: at, Version: have, Source: installedByAgentyard}, nil
	}
	use := func(target, v, source string) (*Tool, error) {
		if err := link(o.GOOS, o.Home, t.name, target); err != nil {
			return nil, err
		}
		return &Tool{Path: toolPath(o.GOOS, o.Home, t.name), Version: v, Source: source}, nil
	}
	if !install {
		if p := filepath.Join(t.dir(t.want), exe(o.GOOS, t.name)); t.version(p) == t.want {
			rep.Info(t.step, fmt.Sprintf("%s %s in %s: setup will use it", t.label, t.want, filepath.Dir(p)), nil)
			return nil, ErrMissing
		}
		a, ok := t.asset(t.want)
		if !ok {
			return nil, fmt.Errorf("no %s %s for %s", t.label, t.want, o.platform())
		}
		rep.Info(t.step, fmt.Sprintf("%s %s will be downloaded (%s)", t.label, t.want, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	bin, err := t.install(t.want)
	if err == nil {
		tool, err := use(bin, t.want, installedByAgentyard)
		if err == nil {
			rep.OK(t.step, t.label+" "+t.want+" installed in "+filepath.Dir(bin), map[string]any{"path": bin})
		}
		return tool, err
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, err
	}
	other := func(target, v, source string) (*Tool, error) {
		rep.Warn(t.step, fmt.Sprintf("%s %s: %s: %s with %s (%s)", t.label, t.want, err, t.goOn, v, source), nil)
		return use(target, v, source)
	}
	if have != "" && !harness.Avoided(t.name, have) {
		return other(linked, have, sourceOf(o.Home, linked))
	}
	for _, p := range t.theirs {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if v := t.version(target); v != "" && t.serves(v) && !harness.Avoided(t.name, v) {
			return other(target, v, p)
		}
	}
	return nil, err
}

// onPath is where the user's own name is, if it's on the PATH.
func (o Options) onPath(name string) []string {
	if p, err := o.LookPath(name); err == nil {
		return []string{p}
	}
	return nil
}

// Astray are the tools that runtime/bin links to a copy that isn't
// agentyard's own, or to one that's gone: ensureOwn puts them right.
func Astray(home string) (names []string) {
	o := Options{Home: home}
	for _, name := range []string{Smolvm, Rex} {
		p := filepath.Join(BinDir(home), name)
		if runtime.GOOS == "windows" {
			p = linkRecord(home, name)
		}
		if _, err := os.Lstat(p); err != nil {
			continue // not set up
		}
		if t := linkedTarget(runtime.GOOS, home, name); !fileExists(t) || !o.inHome(t) {
			names = append(names, name)
		}
	}
	return names
}

// ensureSmolvm has the version of smolvm in use linked (ensureOwn).
func ensureSmolvm(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	want := SmolvmInUse()
	return ensureOwn(ctx, o, rep, install, ownTool{
		name: Smolvm, label: "smolvm", step: StepSmolvm, want: want, asset: o.smolvmAsset,
		dir: func(v string) string { return smolvmDir(o, v) }, goOn: "agents go on",
		install: func(v string) (string, error) { return InstallSmolvm(ctx, o, rep, v) },
		version: func(p string) string { return smolvmSays(ctx, o, p) },
		theirs:  o.onPath("smolvm"),
		serves:  func(v string) bool { return v == want }, // another one may not read this one's VMs
	})
}

// rexInApp is the rex command inside a Rex.app.
func rexInApp(app string) string {
	return filepath.Join(app, "Contents", "Helpers", "Rex Server.rex", "Contents", "MacOS", "rex")
}

// rexVersion is the version Superlogical's rex at path reports, or "" when
// it isn't there or isn't that rex (Homebrew's rex is another program).
func rexVersion(ctx context.Context, o Options, path string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	out, err := o.Run(ctx, path, "version")
	if err != nil {
		return ""
	}
	s := string(out)
	if !strings.HasPrefix(s, "rex ") || !strings.Contains(s, "commit:") {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(firstLine(s)), "rex ")
}

// inHome reports whether target, where runtime/bin's link leads, is a copy
// that agentyard installed in this home.
func (o Options) inHome(target string) bool {
	dirs := []string{Dir(o.Home)}
	if d, err := filepath.EvalSymlinks(dirs[0]); err == nil {
		dirs = append(dirs, d) // a link's target is resolved (/var is /private/var on macOS); a record's isn't
	}
	return slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(target, d+string(filepath.Separator)) })
}

// sourceOf says where runtime/bin's link leads.
func sourceOf(home, target string) string {
	if (Options{Home: home}).inHome(target) {
		return installedByAgentyard
	}
	if target == "" {
		return "runtime/bin"
	}
	return target
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// mb is a download's size, in the units its progress counts in (decimal:
// 48 MB, as the bar's "of 48.3 MB").
func mb(n int64) string {
	return fmt.Sprintf("%d MB", (n+500_000)/1_000_000)
}

// ensureHost finds the program of harness a that unisolated agents run now,
// and has runtime/bin/<its link> link it: the user's own (on the PATH, or
// where its installer puts it) if it's as new as the version agents use
// (harness.VersionOf) and can be used, else that version, which agentyard
// installs beside it in this home (config.InstallHome). When that can't be
// installed, agents go on with what they ran before, or with the user's own
// older one, and rep says so. It never goes back from a newer one of the
// user's own to an older one, unless the user chose a version
// (harness.Kept): then it's that one.
func ensureHost(ctx context.Context, o Options, rep *progress.Reporter, install bool, a harness.Adapter) (*Tool, error) {
	version := harness.VersionOf(a)
	ins, _ := a.Install(harness.InstallInput{Version: version})
	h, in := ins.Host, a.Info()
	step := in.Name
	if h == nil {
		return nil, fmt.Errorf("%s has no host install", in.Label)
	}
	rep.Begin(step)
	linked, _ := filepath.EvalSymlinks(toolPath(o.GOOS, o.Home, h.Link))
	was := ""
	if linked != "" {
		if was = o.installedAt(linked); was == "" {
			was = o.hostVersion(ctx, linked)
		}
	}
	goOn := was != "" && !harness.Avoided(in.Name, was) && !(in.MinVersion != "" && harness.Older(was, in.MinVersion))
	use := func(target, v, source, say string, args ...any) (*Tool, error) {
		if target != linked {
			if err := link(o.GOOS, o.Home, h.Link, target); err != nil {
				return nil, err
			}
			rep.OK(step, fmt.Sprintf(say, args...), map[string]any{"path": target})
		}
		return &Tool{Path: toolPath(o.GOOS, o.Home, h.Link), Version: v, Source: source}, nil
	}
	kept := harness.Kept(in.Name)
	type found struct{ path, target, version string }
	var older *found
	for _, p := range o.ownHosts(in, h) {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		v := o.hostVersion(ctx, target)
		if v == "" {
			continue
		}
		if kept && harness.Plain(v) != harness.Plain(version) {
			continue // the user chose another one for agents
		}
		if goOn && target != linked && !o.ours(linked) && harness.Older(v, was) {
			break // never back to an older one: what's linked is looked at below
		}
		why := o.unusable(ctx, in, h, target, v)
		if why == "" && harness.Older(v, version) {
			why = "is older than " + version
			if older == nil {
				older = &found{p, target, v}
			}
		}
		if why != "" {
			rep.Info(step, fmt.Sprintf("%s %s at %s %s: agentyard installs its own, for agents only", in.Label, v, p, why), nil)
			continue
		}
		if !install {
			rep.Info(step, in.Label+" "+v+" at "+p+": agents will use it", nil)
			return nil, ErrMissing
		}
		if was != "" {
			return use(target, v, p, "%s %s, which you updated to since (agents used %s)", in.Label, v, was)
		}
		return use(target, v, p, "%s %s, already installed at %s (agents use your own %s: %s)", in.Label, v, p, in.Short, cmpOr(h.Shares, "its login, each agent with its own settings and history"))
	}
	if goOn && !o.ours(linked) && !harness.Older(was, version) && (!kept || harness.Plain(was) == harness.Plain(version)) {
		return use(linked, was, linked, "")
	}
	local := filepath.Join(o.installs(), h.Local, exe(o.GOOS, in.Binary))
	if fileExists(local) && fileExists(o.installed(in.Name, version)) {
		if target, err := filepath.EvalSymlinks(local); err == nil {
			return use(target, harness.Plain(version), installedByAgentyard, "%s %s, which agentyard installed", in.Label, version)
		}
	}
	if !install {
		rep.Info(step, in.Label+" "+version+" will be installed with "+h.Via+", into "+config.AbbrevPath(filepath.Join(o.installs(), h.Local), o.User), nil)
		return nil, ErrMissing
	}
	target, v, err := installHost(ctx, o, rep, a, version)
	if err == nil {
		return use(target, v, installedByAgentyard, "%s %s installed; %s", in.Label, v, o.signIn(in, h))
	}
	// Its agents can still start: with the one before, or the user's own.
	if goOn {
		rep.Warn(step, fmt.Sprintf("%s: agents go on with %s", err, was), map[string]any{"path": linked})
		return &Tool{Path: toolPath(o.GOOS, o.Home, h.Link), Version: was, Source: sourceOf(o.Home, linked)}, nil
	}
	if older != nil {
		rep.Warn(step, fmt.Sprintf("%s: agents use your own %s", err, older.version), nil)
		return use(older.target, older.version, older.path, "%s %s, already installed at %s", in.Label, older.version, older.path)
	}
	return nil, err
}

// signIn is what's said of signing in once a harness is installed.
func (o Options) signIn(in harness.Info, h *harness.HostInstall) string {
	switch {
	case config.SpaceID(o.Home) != "":
		return "for agents here only, with settings and history of their own"
	case h.SignIn == "":
		return "log in once in an agent's window (" + in.Binary + " asks)"
	}
	return h.SignIn
}

// installs is the folder of this home's own copies of harnesses.
func (o *Options) installs() string { return config.InstallHome(o.Home) }

// installed is the file that's there once version of harness name is
// installed whole: an install that was cut short lacks it, and starts over.
func (o *Options) installed(name, version string) string {
	return filepath.Join(o.installs(), harness.InstallDir(name, version), ".installed")
}

// installedAt is the version of the copy that agentyard installed whose
// program is target ("": it's none).
func (o *Options) installedAt(target string) string {
	dir := o.installs()
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return ""
	}
	top, _, _ := strings.Cut(rel, string(filepath.Separator))
	b, _ := os.ReadFile(filepath.Join(dir, top, ".installed"))
	return harness.Plain(strings.TrimSpace(string(b)))
}

// InstallVersion gets version of harness name into this home, beside those
// that are there, and returns its program. Agents go on with theirs: nothing
// links it until it's the version they use (harness.Use).
func InstallVersion(ctx context.Context, o Options, rep *progress.Reporter, name, version string) (string, error) {
	a, ok := harness.Get(name)
	if !ok {
		return "", fmt.Errorf("no harness %s", name)
	}
	return InstallVersionOf(ctx, o, rep, a, version)
}

// InstallVersionOf is InstallVersion as a does it, which may be a plugin that
// isn't in use.
func InstallVersionOf(ctx context.Context, o Options, rep *progress.Reporter, a harness.Adapter, version string) (string, error) {
	name := a.Info().Name
	done, err := oneInstall(ctx, o.Home, name)
	if err != nil {
		return "", err
	}
	defer done()
	o.fill()
	ins, _ := a.Install(harness.InstallInput{Version: version})
	if ins.Host != nil && fileExists(o.installed(name, version)) {
		if bin, err := filepath.EvalSymlinks(filepath.Join(o.installs(), ins.Host.Local, exe(o.GOOS, a.Info().Binary))); err == nil {
			return bin, nil
		}
	}
	rep.Begin(name)
	bin, _, err := installHost(ctx, o, rep, a, version)
	return bin, err
}

// RemoveVersions removes agentyard's own copies of harness name that aren't
// one of keep, nor what agents without a sandbox are linked to.
func RemoveVersions(o Options, name string, keep []string) {
	a, ok := harness.Get(name)
	if !ok {
		return
	}
	o.fill()
	done, err := oneInstall(context.Background(), o.Home, name)
	if err != nil {
		return
	}
	defer done()
	if h := hostInstallOf(a); h != nil {
		keep = append(slices.Clone(keep), o.installedAt(linkedTarget(o.GOOS, o.Home, h.Link)))
	}
	dirs, _ := filepath.Glob(filepath.Join(o.installs(), name+"-*"))
	for _, dir := range dirs {
		v := strings.TrimPrefix(filepath.Base(dir), name+"-")
		if !slices.ContainsFunc(keep, func(k string) bool { return k != "" && harness.Plain(k) == harness.Plain(v) }) {
			_ = os.RemoveAll(dir) // on Windows one that still runs stays, until the next time
		}
	}
}

func hostInstallOf(a harness.Adapter) *harness.HostInstall {
	ins, _ := a.Install(harness.InstallInput{})
	return ins.Host
}

// installHost installs version of harness a in this home, and returns its
// program and the version that says it is. It starts nothing else, and links
// nothing.
func installHost(ctx context.Context, o Options, rep *progress.Reporter, a harness.Adapter, version string) (bin, v string, err error) {
	ins, _ := a.Install(harness.InstallInput{Version: version})
	h, in := ins.Host, a.Info()
	if h == nil {
		return "", "", fmt.Errorf("%s has no host install", in.Label)
	}
	step := in.Name
	local := filepath.Join(o.installs(), h.Local, exe(o.GOOS, in.Binary))
	into := config.AbbrevPath(filepath.Join(o.installs(), h.Local), o.User)
	// An installer that runs out of space says "Download failed", or less.
	if _, err := (&disk.Check{Paths: []string{o.Home}, Free: o.Free}).Need(ctx, "install "+in.Label, installRoom, 0); err != nil {
		return "", "", err
	}
	dir := filepath.Join(o.installs(), harness.InstallDir(in.Name, version))
	if err := os.RemoveAll(dir); err != nil { // what an install that was cut short left
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	whole := false
	defer func() {
		if !whole {
			_ = os.RemoveAll(dir)
		}
	}()
	failed := "installing " + in.Label + " " + version + " failed: %w"
	stop := watchDownload(ctx, o, rep, step, "downloading "+in.Label+" "+version, h)
	defer stop()
	ctx = context.WithValue(ctx, homeKey{}, o.installs())
	if o.GOOS == "windows" {
		rep.Start(step, "installing "+in.Label+" "+version+" with "+h.WinVia+", as you, into "+into, nil)
		// No progress drawing: in a hidden console nobody sees it, in a
		// terminal it draws over agentyard's own lines, and Windows
		// PowerShell downloads far slower while it draws. (Never
		// -WindowStyle Hidden: see internal/sys.)
		ps := "$ProgressPreference = 'SilentlyContinue'; " + h.WinScript + version
		if _, err := o.Run(ctx, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", ps); err != nil {
			return "", "", fmt.Errorf(failed, said(err))
		}
	} else {
		rep.Start(step, "installing "+in.Label+" "+version+" with "+h.Via+", as you, into "+into, nil)
		if _, err := o.Run(ctx, "sh", "-c", h.Script, "install-"+in.Binary, version); err != nil {
			return "", "", fmt.Errorf(failed, said(err))
		}
	}
	stop()
	if bin, err = filepath.EvalSymlinks(local); err != nil { // the script ran it
		return "", "", fmt.Errorf("the installer ran, but %s isn't there", local)
	}
	if err := writeFile(o.installed(in.Name, version), []byte(version+"\n"), 0o600); err != nil {
		return "", "", err
	}
	whole = true
	return bin, harness.Plain(version), nil
}

// ours reports whether target is a program agentyard installed.
func (o *Options) ours(target string) bool {
	for _, dir := range []string{Dir(o.Home), o.installs()} {
		if d, err := filepath.EvalSymlinks(dir); err == nil {
			dir = d
		}
		if target == dir || strings.HasPrefix(target, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// ownHosts are where the user's own program of a harness may be: on the
// PATH, which has agentyard's own link first (UsePath), then where its
// installer puts it.
func (o *Options) ownHosts(in harness.Info, h *harness.HostInstall) []string {
	var out []string
	if p, err := o.LookPath(in.Binary); err == nil && !o.ourDir(filepath.Dir(p)) {
		out = append(out, p)
	} else if err == nil {
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if dir == "" || o.ourDir(dir) {
				continue
			}
			if p, err := exec.LookPath(filepath.Join(dir, in.Binary)); err == nil {
				out = append(out, p)
				break
			}
		}
	}
	if h.Own != "" && config.SpaceID(o.Home) == "" { // a space's account is somebody else's
		out = append(out, filepath.Join(o.User, h.Own, exe(o.GOOS, in.Binary)))
	}
	return out
}

func (o *Options) ourDir(dir string) bool {
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	return o.ours(dir)
}

// hostVersion is the version of the harness binary at path ("": it doesn't
// run).
func (o Options) hostVersion(ctx context.Context, path string) string {
	out, err := o.Run(ctx, path, "--version")
	if err != nil {
		return ""
	}
	return versionWord(firstLine(string(out)))
}

// unusable says why agents can't run the user's own harness program at
// path, which is version v ("": they can).
func (o Options) unusable(ctx context.Context, in harness.Info, h *harness.HostInstall, path, v string) string {
	switch {
	case harness.Avoided(in.Name, v):
		return "didn't pass agentyard's checks"
	case h.SameLine && releaseLine(v) != releaseLine(h.Version) && !harness.Older(v, h.Version):
		return "is newer than any agentyard has checked"
	case in.MinVersion != "" && harness.Older(v, in.MinVersion):
		return "is too old (agents need at least " + in.MinVersion + ")"
	}
	if len(h.Probe) > 0 {
		if _, err := o.Run(ctx, path, h.Probe...); err != nil {
			return "lacks what agentyard needs"
		}
	}
	return ""
}

// installRoom is what a harness's download and what it unpacks to take.
const installRoom = 700_000_000

// said is a failed installer's error with its last words, which say why:
// "exit status 1" alone helps nobody.
func said(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(ee.Stderr)), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return err
	}
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "…"
	}
	return fmt.Errorf("%w: %s", err, last)
}

// versionWord is the version a --version line names: its first word that
// starts with a digit ("2.1.351 (Claude Code)"), a leading v dropped
// ("opencode v2.6.6") and trailing punctuation too ("GitHub Copilot CLI
// 1.0.129."); else its first word.
func versionWord(line string) string {
	f := strings.Fields(line)
	for _, w := range f {
		if w = strings.TrimPrefix(w, "v"); w != "" && w[0] >= '0' && w[0] <= '9' {
			return strings.TrimRight(w, ".,;")
		}
	}
	if len(f) > 0 {
		return f[0]
	}
	return ""
}

// releaseLine is v's major.minor ("2.6" of "2.6.7-beta"; "" if it has none).
func releaseLine(v string) string {
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return ""
	}
	for _, p := range parts[:2] {
		if _, err := strconv.Atoi(p); err != nil {
			return ""
		}
	}
	return parts[0] + "." + parts[1]
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// watchDownload counts a host install's download as it lands where the
// install says (HostInstall.Download), against its package's size, asked
// of its server. stop ends the count. An install that doesn't say where
// it downloads counts nothing: its step shows without bytes.
func watchDownload(ctx context.Context, o Options, rep *progress.Reporter, step, msg string, h *harness.HostInstall) (stop func()) {
	if h.Download == "" || rep == nil {
		return func() {}
	}
	glob := filepath.Join(o.installs(), h.Download)
	var total int64
	if h.Package != nil {
		if u := h.Package(o.platform()); u != "" {
			total = remoteSize(ctx, o.HTTP, u)
		}
	}
	c := rep.Bytes(step, msg, total, nil)
	// The most seen: the scripts remove the download once it's unpacked.
	var most int64
	size := func() int64 {
		var n int64
		files, _ := filepath.Glob(glob)
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
		}
		if total > 0 {
			n = min(n, total)
		}
		most = max(most, n)
		return most
	}
	end := c.Watch(size, 250*time.Millisecond)
	var once sync.Once
	return func() {
		once.Do(func() {
			end()
			c.Done()
		})
	}
}

// remoteSize is the size the server gives for url (a HEAD, redirects
// followed), or 0.
func remoteSize(ctx context.Context, c *http.Client, url string) int64 {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		return 0
	}
	return resp.ContentLength
}
