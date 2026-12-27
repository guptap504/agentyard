package setup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// ensureSmolvm finds smolvm at the pinned version (runtime/bin, then the
// PATH), else installs the pinned release into runtime/smolvm-<version>.
func ensureSmolvm(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	rep.Begin(StepSmolvm)
	version := func(path string) string {
		out, err := o.Run(ctx, path, "--version")
		if err != nil {
			return ""
		}
		return strings.TrimPrefix(strings.TrimSpace(firstLine(string(out))), "smolvm ")
	}
	ours := toolPath(o.GOOS, o.Home, "smolvm")
	if v := version(ours); ours != "" && v == SmolvmVersion {
		target := linkedTarget(o.GOOS, o.Home, "smolvm")
		t := &Tool{Path: ours, Version: v, Source: sourceOf(o.Home, target)}
		rep.OK(StepSmolvm, "smolvm "+v+" ("+t.Source+")", map[string]any{"path": target})
		return t, nil
	}
	if p, err := o.LookPath("smolvm"); err == nil {
		if v := version(p); v == SmolvmVersion {
			if !install {
				rep.Info(StepSmolvm, "smolvm "+v+" at "+p+": setup will use it", nil)
				return nil, ErrMissing
			}
			target, err := filepath.EvalSymlinks(p)
			if err != nil {
				return nil, err
			}
			if err := link(o.GOOS, o.Home, "smolvm", target); err != nil {
				return nil, err
			}
			rep.OK(StepSmolvm, "smolvm "+v+", already installed at "+p, map[string]any{"path": target})
			return &Tool{Path: toolPath(o.GOOS, o.Home, "smolvm"), Version: v, Source: p}, nil
		} else if v != "" {
			rep.Info(StepSmolvm, fmt.Sprintf("smolvm %s at %s isn't the version agentyard is tested with (%s): it's left as it is, and agentyard uses its own", v, p, SmolvmVersion), nil)
		}
	}
	a, ok := o.SmolvmAssets[o.platform()]
	if !ok {
		return nil, fmt.Errorf("no smolvm release for %s", o.platform())
	}
	if !install {
		rep.Info(StepSmolvm, fmt.Sprintf("smolvm %s will be downloaded (%s)", SmolvmVersion, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	dir := filepath.Join(Dir(o.Home), "smolvm-"+SmolvmVersion)
	rep.Start(StepSmolvm, fmt.Sprintf("downloading smolvm %s (%s)", SmolvmVersion, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepSmolvm, "downloading smolvm "+SmolvmVersion, a.Size, nil))
	if err != nil {
		return nil, err
	}
	defer os.Remove(file)
	unpack := untarGz
	if strings.HasSuffix(a.URL, ".zip") {
		unpack = unzip
	}
	if err := unpack(file, dir, 1); err != nil {
		return nil, fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
	}
	bin := filepath.Join(dir, exe(o.GOOS, "smolvm"))
	if o.GOOS == "darwin" {
		if err := checkSigned(ctx, o, filepath.Join(dir, "smolvm-bin"), ""); err != nil {
			return nil, err
		}
	}
	if v := version(bin); v != SmolvmVersion {
		return nil, fmt.Errorf("the unpacked smolvm reports %q, not %s", v, SmolvmVersion)
	}
	if err := link(o.GOOS, o.Home, "smolvm", bin); err != nil {
		return nil, err
	}
	rep.OK(StepSmolvm, "smolvm "+SmolvmVersion+" installed in "+dir, map[string]any{"path": bin})
	return &Tool{Path: toolPath(o.GOOS, o.Home, "smolvm"), Version: SmolvmVersion, Source: installedByAgentyard}, nil
}

// ensureRex finds Superlogical's rex (runtime/bin, the PATH, Rex.app),
// else installs the pinned release: Rex.app into ~/Applications on macOS,
// the .deb's rex unpacked into runtime/rex-<version> on Linux, the zip's
// rex.exe and OpenConsole.exe there on Windows.
func ensureRex(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	rep.Begin(StepRex)
	ours := toolPath(o.GOOS, o.Home, "rex")
	if v := rexVersion(ctx, o, ours); ours != "" && v != "" {
		target := linkedTarget(o.GOOS, o.Home, "rex")
		t := &Tool{Path: ours, Version: v, Source: sourceOf(o.Home, target)}
		rep.OK(StepRex, "Rex "+v+" ("+t.Source+")", map[string]any{"path": target})
		return t, nil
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
	for _, p := range found {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		v := rexVersion(ctx, o, target)
		if v == "" {
			if _, err := os.Stat(target); err == nil {
				rep.Info(StepRex, p+" isn't Superlogical's Rex (Homebrew's rex is another program): it's left alone", nil)
			}
			continue
		}
		if !install {
			rep.Info(StepRex, "Rex "+v+" at "+p+": setup will use it", nil)
			return nil, ErrMissing
		}
		if err := link(o.GOOS, o.Home, "rex", target); err != nil {
			return nil, err
		}
		rep.OK(StepRex, "Rex "+v+", already installed at "+p, map[string]any{"path": target})
		return &Tool{Path: toolPath(o.GOOS, o.Home, "rex"), Version: v, Source: p}, nil
	}
	a, ok := o.RexAssets[o.platform()]
	if !ok {
		return nil, fmt.Errorf("no Rex release for %s", o.platform())
	}
	if !install {
		rep.Info(StepRex, fmt.Sprintf("Rex %s will be downloaded from Superlogical (%s)", RexVersion, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	rep.Start(StepRex, fmt.Sprintf("downloading Rex %s from Superlogical (%s)", RexVersion, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepRex, "downloading Rex "+RexVersion, a.Size, nil))
	if err != nil {
		return nil, err
	}
	defer os.Remove(file)
	var bin, where string
	switch o.GOOS {
	case "darwin":
		app := filepath.Join(o.Apps[len(o.Apps)-1], "Rex.app")
		if err := installApp(ctx, o, file, app); err != nil {
			return nil, err
		}
		bin, where = rexInApp(app), app
	case "windows":
		dir := filepath.Join(Dir(o.Home), "rex-"+RexVersion)
		if err := unzip(file, dir, 0); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
		}
		bin, where = filepath.Join(dir, "rex.exe"), dir
	default:
		dir := filepath.Join(Dir(o.Home), "rex-"+RexVersion)
		terminfo := filepath.Join(o.User, ".terminfo")
		if config.SpaceID(o.Home) != "" {
			terminfo = config.SpaceTerminfo(o.Home) // $TERMINFO_DIRS names it (config.EnterSpace)
		}
		if err := unpackRexDeb(file, dir, terminfo); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
		}
		bin, where = filepath.Join(dir, "rex"), dir
	}
	v := rexVersion(ctx, o, bin)
	if v == "" {
		return nil, fmt.Errorf("the installed rex (%s) doesn't run", bin)
	}
	if err := link(o.GOOS, o.Home, "rex", bin); err != nil {
		return nil, err
	}
	rep.OK(StepRex, "Rex "+v+" installed in "+where, map[string]any{"path": bin})
	return &Tool{Path: toolPath(o.GOOS, o.Home, "rex"), Version: v, Source: installedByAgentyard}, nil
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

// sourceOf says where runtime/bin's link leads.
func sourceOf(home, target string) string {
	dirs := []string{Dir(home)}
	if d, err := filepath.EvalSymlinks(dirs[0]); err == nil {
		dirs = append(dirs, d) // a link's target is resolved (/var is /private/var on macOS); a record's isn't
	}
	for _, dir := range dirs {
		if strings.HasPrefix(target, dir+string(filepath.Separator)) {
			return "installed by agentyard"
		}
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

// ensureClaude finds this account's Claude Code (the harness unisolated
// agents run by default: the PATH, then ~/.local/bin, where its installer
// puts it), else runs that installer as the user for ClaudeVersion.
// runtime/bin/<its link> links it.
func ensureClaude(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	return ensureHost(ctx, o, rep, install, hostHarness())
}

// ensureHost finds this account's own binary of harness a (the PATH, then
// where its host install puts it), one that's at least its MinVersion and
// takes its Probe, else installs it as the user (Install.Host: its
// installer, or a pinned build). runtime/bin/<its link> links it.
func ensureHost(ctx context.Context, o Options, rep *progress.Reporter, install bool, a harness.Adapter) (*Tool, error) {
	ins, _ := a.Install(harness.InstallInput{})
	h := ins.Host
	in := a.Info()
	step := in.Name
	if h == nil {
		return nil, fmt.Errorf("%s has no host install", in.Label)
	}
	rep.Begin(step)
	ctx = o.atHome(ctx)
	version := func(path string) string { return o.hostVersion(ctx, path) }
	usable := func(path, v string) bool { return o.usableHost(ctx, in, h, path, v) }
	local := filepath.Join(o.tools(), h.Local, exe(o.GOOS, in.Binary))
	into := config.AbbrevPath(filepath.Join(o.tools(), h.Local), o.User)
	for _, p := range o.hostCandidates(in, h) {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		v := version(target)
		if v == "" {
			continue
		}
		if !usable(target, v) {
			why := fmt.Sprintf("is too old or lacks what agentyard needs (at least %s)", cmpOr(in.MinVersion, h.Version))
			if h.SameLine {
				why = "isn't " + releaseLine(h.Version) + ".x at or above the " + h.Version + " agentyard pins (its hooks, config and plugins were checked on that release line only)"
			}
			rep.Info(step, fmt.Sprintf("%s %s at %s %s: agentyard installs its own, for agents only", in.Label, v, p, why), nil)
			continue
		}
		if !install {
			rep.Info(step, in.Label+" "+v+" at "+p+": agents will use it", nil)
			return nil, ErrMissing
		}
		if err := link(o.GOOS, o.Home, h.Link, target); err != nil {
			return nil, err
		}
		rep.OK(step, in.Label+" "+v+", already installed at "+p+" (agents use your own "+in.Short+": "+cmpOr(h.Shares, "its login, each agent with its own settings and history")+")", map[string]any{"path": target})
		return &Tool{Path: toolPath(o.GOOS, o.Home, h.Link), Version: v, Source: p}, nil
	}
	if !install {
		rep.Info(step, in.Label+" "+h.Version+" will be installed with "+h.Via+", into "+into, nil)
		return nil, ErrMissing
	}
	// An installer that runs out of space says "Download failed", or less.
	if _, err := (&disk.Check{Paths: []string{o.User, o.Home}, Free: o.Free}).Need(ctx, "install "+in.Label, installRoom, 0); err != nil {
		return nil, err
	}
	failed := "installing " + in.Label + " failed: %w"
	stop := watchDownload(ctx, o, rep, step, "downloading "+in.Label+" "+h.Version, h)
	defer stop()
	if o.GOOS == "windows" {
		rep.Start(step, "installing "+in.Label+" "+h.Version+" with "+h.WinVia+", as you, into "+into, nil)
		// No progress drawing: in a hidden console nobody sees it, in a
		// terminal it draws over agentyard's own lines, and Windows
		// PowerShell downloads far slower while it draws. (Never
		// -WindowStyle Hidden: see internal/sys.)
		ps := "$ProgressPreference = 'SilentlyContinue'; " + h.WinScript + h.Version
		if _, err := o.Run(ctx, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", ps); err != nil {
			return nil, fmt.Errorf(failed, said(err))
		}
	} else {
		rep.Start(step, "installing "+in.Label+" "+h.Version+" with "+h.Via+", as you, into "+into, nil)
		if _, err := o.Run(ctx, "sh", "-c", h.Script, "install-"+in.Binary, h.Version); err != nil {
			return nil, fmt.Errorf(failed, said(err))
		}
	}
	stop()
	v := version(local)
	if v == "" {
		return nil, fmt.Errorf("the installer ran, but %s doesn't run", local)
	}
	if err := link(o.GOOS, o.Home, h.Link, local); err != nil {
		return nil, err
	}
	signIn := h.SignIn
	if config.SpaceID(o.Home) != "" {
		signIn = "for agents here only, with settings and history of their own"
	} else if signIn == "" {
		signIn = "log in once in an agent's window (" + in.Binary + " asks)"
	}
	rep.OK(step, in.Label+" "+v+" installed in "+into+"; "+signIn, map[string]any{"path": local})
	return &Tool{Path: toolPath(o.GOOS, o.Home, h.Link), Version: v, Source: installedByAgentyard}, nil
}

// hostCandidates are where the account's own binary of a harness may be: on
// the PATH, then where its installer puts it.
func (o Options) hostCandidates(in harness.Info, h *harness.HostInstall) []string {
	var out []string
	if p, err := o.LookPath(in.Binary); err == nil {
		out = append(out, p)
	}
	return append(out, filepath.Join(o.tools(), h.Local, exe(o.GOOS, in.Binary)))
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

// usableHost reports whether agents can run the harness binary at path,
// which is version v.
func (o Options) usableHost(ctx context.Context, in harness.Info, h *harness.HostInstall, path, v string) bool {
	if h.SameLine && !onLine(v, h.Version) {
		return false // another line, a newer one too: what agentyard relies on was checked on this one only
	}
	if in.MinVersion != "" && olderThan(v, in.MinVersion) {
		return false
	}
	if len(h.Probe) > 0 {
		if _, err := o.Run(ctx, path, h.Probe...); err != nil {
			return false
		}
	}
	return true
}

// follow has runtime/bin's link of harness a go along with the account's own
// binary, which was updated since: installers put each version in a file of
// its own, and move the command to it. It returns nil while that's the one
// linked, or no newer than it. It installs nothing.
func (o Options) follow(ctx context.Context, rep *progress.Reporter, a harness.Adapter) (*Tool, error) {
	ins, _ := a.Install(harness.InstallInput{})
	in, h := a.Info(), ins.Host
	if h == nil {
		return nil, nil
	}
	linked, err := filepath.EvalSymlinks(toolPath(o.GOOS, o.Home, h.Link))
	if err != nil {
		return nil, nil
	}
	ctx = o.atHome(ctx)
	for _, p := range o.hostCandidates(in, h) {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if target == linked {
			return nil, nil
		}
		v := o.hostVersion(ctx, target)
		if v == "" || !o.usableHost(ctx, in, h, target, v) {
			continue
		}
		was := o.hostVersion(ctx, linked)
		if was != "" && !olderThan(was, v) {
			return nil, nil
		}
		if err := link(o.GOOS, o.Home, h.Link, target); err != nil {
			return nil, err
		}
		rep.OK(in.Name, in.Label+" "+v+", which you updated to since (agents used "+cmpOr(was, "one that no longer runs")+")", map[string]any{"path": target})
		return &Tool{Path: toolPath(o.GOOS, o.Home, h.Link), Version: v, Source: p}, nil
	}
	return nil, nil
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

// olderThan reports whether dotted version v is older than min (the parts
// before any "-" compared as numbers; one that doesn't parse is older).
// onLine reports whether v is on pin's release line: the same major.minor,
// and not older than pin (2.6.7 and 2.6.6 for 2.6.6; not 2.7.0 or 2.6.5).
func onLine(v, pin string) bool {
	return releaseLine(v) != "" && releaseLine(v) == releaseLine(pin) && !olderThan(strings.TrimPrefix(v, "v"), pin)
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

func olderThan(v, min string) bool {
	num := func(s string) []int {
		s, _, _ = strings.Cut(s, "-")
		var out []int
		for _, p := range strings.Split(s, ".") {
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
	glob := filepath.Join(o.tools(), h.Download)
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
