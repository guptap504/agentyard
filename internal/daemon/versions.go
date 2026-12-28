package daemon

import (
	"context"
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
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/gvisorcheck"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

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
			return used
		},
		Install: func(ctx context.Context, rep *progress.Reporter, name, version string) (string, error) {
			switch name {
			case setup.Smolvm:
				return setup.InstallSmolvm(ctx, so, rep, version)
			case spec.GVisorTool:
				return setup.InstallGVisor(ctx, so, rep, version)
			case setup.Browser:
				return setup.InstallBrowser(ctx, so, rep, version)
			}
			if isDevTool(name) {
				return dev.install(ctx, rep, name, version)
			}
			if name == setup.Rex {
				return setup.InstallRex(ctx, so, rep, version)
			}
			return setup.InstallVersion(ctx, so, rep, name, version)
		},
		Try: func(ctx context.Context, name, bin string) (versions.Result, error) {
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
			return res, err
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
			if sys.LowBattery() {
				return "this computer's battery is low"
			}
			return ""
		},
		Changed: func() { // the caller may hold the broker's lock
			go func() {
				if d.rexSup != nil && d.rexSup.Supervised() {
					_, _ = d.useRex(d.ctx, setup.RexInUse())
				}
				d.logSpecChange(d.Broker.Refresh())
				d.keepBrowser(d.ctx)
			}()
		},
		Prune: func(name string, keep []string) {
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
	return d.onVersions(ctx, control.MethodUseVersion, p, func(m *versions.Manager) error { return m.Choose(p.Harness, p.Version) })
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
	if p.Harness == setup.Browser { // asking for it doesn't install it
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

var _ control.VersionChecker = (*Daemon)(nil)
