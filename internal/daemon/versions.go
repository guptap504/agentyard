package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/gvisorcheck"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// lowBattery is sys.LowBattery (a test stands in for it).
var lowBattery = sys.LowBattery

// tryRoom is the disk space that getting and trying a newer version of a
// harness needs left: the biggest unpacks to 600 MB, twice while it's tried.
const tryRoom = 2 * disk.GB

// newVersions is what keeps this machine's harnesses at their newest
// versions that work here (internal/versions). sandboxes are the drivers
// that list the sandboxes running now, for what may be removed; ctr is this
// machine's container engine (nil: none).
func (d *Daemon) newVersions(sandboxes func() clean.Inputs, ctr *container.CLI) *versions.Manager {
	so := setup.Options{Home: d.o.Dir, User: d.o.UserHome}
	dev := devTools{so, ctr}
	return versions.New(versions.Config{
		Home: d.o.Dir, Log: d.log, Fetch: versions.Fetch,
		Agents: func() map[string][]string {
			if d.Broker == nil {
				return nil
			}
			used := d.Broker.HarnessVersions()
			if setup.ToolPath(d.o.Dir, setup.Smolvm) != "" && d.Broker.RunsVMs() {
				used[setup.Smolvm] = nil // what a microVM runs under is seen as it's removed
			}
			for _, name := range dev.used(d.Broker.RunsContainers()) {
				used[name] = nil
			}
			if d.rexSup != nil && d.rexSup.Supervised() {
				used[setup.Rex] = []string{d.rexSup.Info().Version}
			}
			if d.gvisor() != "" && d.Broker.RunsGVisor() {
				used[spec.GVisorTool] = nil
			}
			if _, _, ok := setup.BrowserInstalled(d.o.Dir); ok {
				used[setup.Browser] = nil // one that runs is seen as it's removed
			}
			if _, _, ok := setup.AdBlockerInstalled(d.o.Dir); ok {
				used[setup.AdBlocker] = nil
			}
			return used
		},
		Can: func() map[string]versions.Have {
			// Also with a record that's no longer right (a program that was
			// removed): what this machine can have is the same.
			man, _ := setup.Load(d.o.Dir)
			out := d.canHave(man, so, dev)
			if _, err := browsercheck.Program(); err == nil && setup.BrowserSupported() { // a machine without the app has no use for it
				_, _, here := setup.BrowserInstalled(d.o.Dir)
				out[setup.Browser] = versions.Have{Here: here, Free: true}
				if _, _, ok := setup.AdBlockerInstalled(d.o.Dir); ok || here { // the browser tries it
					out[setup.AdBlocker] = versions.Have{Here: ok, Free: true}
				}
			}
			return out
		},
		First: func(ctx context.Context, rep *progress.Reporter, name string) (bool, error) {
			if name == setup.Browser {
				return true, d.getBrowser(ctx, rep)
			}
			if name == setup.AdBlocker {
				return true, d.getAdBlocker(ctx, rep)
			}
			if name != setup.Smolvm {
				return false, nil
			}
			if d.vmTool == nil {
				return true, errors.New("no microVM runs on this computer")
			}
			_, err := d.vmTool(ctx, rep)
			return true, err
		},
		Remove: func(ctx context.Context, name string) error {
			if name == setup.Smolvm {
				return d.dropSmolvm(ctx, so)
			}
			if name == setup.Browser {
				return d.dropBrowser(ctx, so)
			}
			if name == setup.AdBlocker {
				return setup.DropAdBlocker(ctx, so)
			}
			return setup.DropHarness(so, name)
		},
		Install: func(ctx context.Context, rep *progress.Reporter, name, version string) (string, error) {
			switch name {
			case setup.Smolvm:
				return setup.InstallSmolvm(ctx, so, rep, version)
			case spec.GVisorTool:
				return setup.InstallGVisor(ctx, so, rep, version)
			case setup.Browser:
				return setup.InstallBrowser(ctx, so, rep, version)
			case setup.AdBlocker:
				return setup.InstallAdBlocker(ctx, so, rep, version)
			}
			if isDevTool(name) {
				return dev.install(ctx, rep, name, version)
			}
			if name == setup.Rex {
				return setup.InstallRex(ctx, so, rep, version)
			}
			return setup.InstallVersion(ctx, so, rep, name, version)
		},
		InstallWith: func(ctx context.Context, rep *progress.Reporter, name, version, plugin string) (string, error) {
			a, ok := harness.At(name, plugin)
			if !ok {
				return "", fmt.Errorf("no harness %s", name)
			}
			return setup.InstallVersionOf(ctx, so, rep, a, version)
		},
		TryWith: func(ctx context.Context, name, bin, plugin string) (versions.Result, error) {
			a, _ := harness.At(name, plugin)
			return d.tryHarness(ctx, name, bin, a)
		},
		Try: func(ctx context.Context, name, bin string) (versions.Result, error) {
			if a, ok := harness.Get(name); ok {
				return d.tryHarness(ctx, name, bin, a)
			}
			exe, err := os.Executable()
			if err != nil {
				return versions.Result{}, err
			}
			var more []string
			switch name {
			case setup.Smolvm:
				working, err := filepath.EvalSymlinks(setup.ToolPath(d.o.Dir, setup.Smolvm))
				if err != nil {
					return versions.Result{}, err
				}
				more = []string{working, d.anyTemplate("*.smolmachine")}
			case spec.GVisorTool:
				more = []string{d.gvisor(), d.anyTemplate("*.rootfs")}
			case setup.Browser:
				program, err := browsercheck.Program()
				if err != nil {
					return versions.Result{}, err
				}
				more = []string{program}
			case setup.AdBlocker:
				program, err := browsercheck.Program()
				if err != nil {
					return versions.Result{}, err
				}
				browser, _, ok := setup.BrowserInstalled(d.o.Dir)
				if !ok {
					return versions.Result{}, errNoBrowserYet
				}
				more = []string{program, browser}
			}
			if isDevTool(name) {
				opts, err := dev.try(ctx, name, bin)
				if err != nil {
					return versions.Result{}, err
				}
				more = []string{opts}
			}
			if name == setup.Rex {
				working, err := filepath.EvalSymlinks(setup.ToolPath(d.o.Dir, setup.Rex))
				if err != nil {
					return versions.Result{}, err
				}
				more = []string{working, setup.RexProgram(d.o.Dir, d.rexSup.Info().Version)}
			}
			res, said, err := versions.Try(ctx, d.o.Dir, exe, name, bin, more...)
			d.log.Debug("tried "+bin, "said", said)
			if name == setup.Browser && err == nil && res.Failed == "" {
				err = setup.PassBrowser(bin)
			}
			if name == setup.AdBlocker && err == nil && res.Failed == "" {
				err = setup.PassAdBlocker(bin)
			}
			return res, err
		},
		Needs: d.harnessesOfAgents,
		Found: func() []string {
			var out []string
			for _, a := range harness.All() {
				if setup.HarnessHere(so, a) {
					out = append(out, a.Info().Name)
				}
			}
			return out
		},
		Hold: func(name string) string {
			why := ""
			switch name {
			case setup.Smolvm:
				why = smolvmcheck.Hold(d.anyTemplate("*.smolmachine"), d.o.Dir)
			case spec.GVisorTool:
				why = gvisorcheck.Hold(d.anyTemplate("*.rootfs"), d.o.Dir)
			case setup.Browser:
				if _, err := browsercheck.Program(); err != nil {
					why = err.Error()
				}
			case setup.AdBlocker:
				if _, _, ok := setup.BrowserInstalled(d.o.Dir); !ok {
					why = "the browser, which tries it, isn't installed"
				}
			}
			if why != "" {
				return why
			}
			if isDevTool(name) {
				if why := dev.hold(d.ctx); why != "" {
					return why
				}
			}
			if free, err := disk.Free(d.o.Dir); err == nil && free < tryRoom {
				return fmt.Sprintf("trying it needs %s of free disk space, and there's %s", disk.Human(tryRoom), disk.Human(free))
			}
			if lowBattery() {
				return "this computer's battery is low"
			}
			return ""
		},
		Changed: func() { // the caller may hold the broker's lock
			go func() {
				if d.rexSup != nil && d.rexSup.Supervised() {
					_, _ = d.useRex(d.ctx, setup.RexInUse())
				}
				d.pluginsChanged()
				d.logSpecChange(d.Broker.Refresh())
				d.keepBrowser(d.ctx)
				d.keepAdBlocker(d.ctx)
			}()
		},
		Prune: func(name string, keep []string) {
			if h, ok := harness.IsPlugin(name); ok { // the ones sandboxes have
				plugins.Drop(filepath.Join(d.o.Dir, "guest"), h, keep)
				return
			}
			switch name {
			case setup.Smolvm:
				setup.RemoveSmolvm(d.ctx, so, keep)
				return
			case spec.GVisorTool:
				setup.RemoveGVisor(d.ctx, so, keep)
				return
			case setup.Browser:
				setup.RemoveBrowsers(d.ctx, so, keep)
				return
			case setup.AdBlocker:
				setup.RemoveAdBlockers(d.ctx, so, keep)
				return
			}
			if isDevTool(name) {
				setup.RemoveDevcontainers(d.ctx, so, name, keep)
				return
			}
			if name == setup.Rex {
				if d.rexSup.Info().Version != "" { // else what its server runs isn't known yet
					setup.RemoveRex(d.ctx, so, keep)
				}
				return
			}
			setup.RemoveVersions(so, name, keep)
			in := sandboxes()
			in.Size = func(string) int64 { return 0 } // nobody asks
			p, err := clean.Make(d.ctx, in)
			if err != nil {
				return
			}
			p.Only(func(it disk.Item) bool {
				return it.Kind == clean.KindLayer && strings.HasPrefix(it.Name, name+"-") &&
					!slices.ContainsFunc(keep, func(v string) bool { return v != "" && strings.HasPrefix(it.Name, name+"-"+v+"-") })
			}).Do(d.ctx)
		},
	})
}

// tryHarness tries a harness's program with a, its adapter: the process that
// does has only the plugins agentyard comes with, so it's given a's folder.
func (d *Daemon) tryHarness(ctx context.Context, name, bin string, a harness.Adapter) (versions.Result, error) {
	exe, err := os.Executable()
	if err != nil {
		return versions.Result{}, err
	}
	var more []string
	if dir, err := plugins.At(d.o.Dir, a); err != nil {
		return versions.Result{}, err
	} else if dir != "" {
		more = []string{dir}
	}
	res, said, err := versions.Try(ctx, d.o.Dir, exe, name, bin, more...)
	d.log.Debug("tried "+bin, "said", said)
	return res, err
}

// canHave is what a machine that was set up as man can have of what's kept
// at its newest version, besides the coding agents: what its kinds of
// isolation run with.
func (d *Daemon) canHave(man setup.Manifest, so setup.Options, dev devTools) map[string]versions.Have {
	out := map[string]versions.Have{}
	if man.Sandbox == setup.SandboxSmolvm && d.vmTool != nil {
		out[setup.Smolvm] = versions.Have{Here: man.Smolvm != nil && setup.ToolPath(d.o.Dir, setup.Smolvm) != ""}
	}
	if man.GVisor.Ready() {
		out[spec.GVisorTool] = versions.Have{Here: true, Setup: true}
	}
	if dev.ctr != nil && man.Container.Ready() {
		for _, name := range dev.used(true) {
			out[name] = versions.Have{Here: true, Setup: true}
		}
	}
	return out
}

// dropSmolvm removes the smolvm that no agent uses. While there are
// templates, clean needs it, for the machines that may be left.
func (d *Daemon) dropSmolvm(ctx context.Context, so setup.Options) error {
	if d.anyTemplate("*.smolmachine") != "" {
		return errors.New("what agents' microVMs were made from is still here: remove it first (agentyard clean)")
	}
	d.vmTooling.Lock()
	defer d.vmTooling.Unlock()
	if err := setup.DropSmolvm(ctx, so); err != nil {
		return err
	}
	spec.SetSmolvmBin(setup.Smolvm)
	return nil
}

// gvisor is the runsc that this machine's sandboxes start with now ("":
// gVisor doesn't run here).
func (d *Daemon) gvisor() string {
	m, ok := setup.Load(d.o.Dir)
	if !ok || !m.GVisor.Ready() {
		return ""
	}
	return m.GVisor.Env().Bin()
}

// anyTemplate is the newest template built in this home whose name is like
// pattern ("": none).
func (d *Daemon) anyTemplate(pattern string) (newest string) {
	var at time.Time
	all, _ := filepath.Glob(filepath.Join(d.o.Dir, "templates", pattern))
	for _, f := range all {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(at) {
			newest, at = f, fi.ModTime()
		}
	}
	return newest
}

// cleanInputs is what clean looks at on this daemon's machine.
func (d *Daemon) cleanInputs(vms clean.VMs, cache string, ctrs []clean.Containers) clean.Inputs {
	in := clean.Inputs{Home: d.o.Dir, UserHome: d.o.UserHome, Mesh: d.Broker.Mesh(), VMs: vms, Cache: cache, Containers: ctrs}
	if m, ok := setup.Load(d.o.Dir); ok && m.Smolvm == nil {
		in.VMs, in.NoSmolvm = nil, true
	}
	return in
}

// CheckVersions looks for newer versions of the harnesses on this machine,
// or on a host it dials, now (control.VersionChecker).
func (d *Daemon) CheckVersions(ctx context.Context, p control.VersionsParams) error {
	return d.onVersions(ctx, control.MethodVersions, p, func(m *versions.Manager) error { return m.Ask(p.Harness) })
}

// UseVersion has agents there stay on a version (control.VersionChecker).
func (d *Daemon) UseVersion(ctx context.Context, p control.VersionsParams) error {
	if _, ok := harness.Get(p.Harness); ok { // one version for all machines
		if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
			return fmt.Errorf("a coding agent has the same version on all your machines: choose it without naming %s", p.Host)
		}
		_, err := d.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesVersion, Name: p.Harness, Version: p.Version})
		return err
	}
	return d.onVersions(ctx, control.MethodUseVersion, p, func(m *versions.Manager) error { return m.Choose(p.Harness, p.Version) })
}

// InstallVersion installs a coding agent or a tool on this machine, or on a
// host it dials, before any agent there needs it, and returns once it's
// there and checked (control.VersionInstaller).
func (d *Daemon) InstallVersion(ctx context.Context, p control.VersionsParams) error {
	return d.onVersions(ctx, control.MethodInstallVersion, p, func(m *versions.Manager) error {
		// It goes on if whoever asked is gone: the link to them may only be
		// down for a moment.
		done := make(chan error, 1)
		crash.Go(func() {
			err := errors.New("installing it went wrong: the daemon's log says how")
			defer func() { done <- err }()
			err = m.Preinstall(d.ctx, p.Harness, p.Version)
		})
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	})
}

// RemoveVersion takes one there that no agent uses off it
// (control.VersionInstaller).
func (d *Daemon) RemoveVersion(ctx context.Context, p control.VersionsParams) error {
	return d.onVersions(ctx, control.MethodRemoveVersion, p, func(m *versions.Manager) error { return m.Remove(ctx, p.Harness) })
}

func (d *Daemon) onVersions(ctx context.Context, method string, p control.VersionsParams, here func(*versions.Manager) error) error {
	if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
		if d.Broker.Mesh().Host(p.Host) == nil {
			return fmt.Errorf("mesh.yaml has no host named %s", p.Host)
		}
		host := p.Host
		p.Host = ""
		err := d.control(ctx, host, method, p, nil)
		if err != nil && strings.Contains(err.Error(), "unknown control method") {
			return fmt.Errorf("%s's agentyard is older than this one: update it in Machines (or agentyard host add %s again)", host, host)
		}
		return err
	}
	if d.versions == nil {
		return fmt.Errorf("agentyard on %s isn't set up yet", config.AbbrevPath(filepath.Clean(d.o.Dir), d.o.UserHome))
	}
	if p.Harness == setup.Browser && method != control.MethodInstallVersion { // asking for it doesn't install it
		if _, _, ok := setup.BrowserInstalled(d.o.Dir); !ok {
			return errNoBrowserYet
		}
	}
	return here(d.versions)
}

// HarnessStatus is this machine's harnesses' (nil: nothing looks after them).
func (d *Daemon) HarnessStatus() []versions.Status {
	if d.versions == nil {
		return nil
	}
	return d.versions.Status()
}

// available is what this machine can have besides (Manager.Available).
func (d *Daemon) available() []versions.Status {
	if d.versions == nil {
		return nil
	}
	return d.versions.Available()
}

var (
	_ control.VersionChecker   = (*Daemon)(nil)
	_ control.VersionInstaller = (*Daemon)(nil)
)
