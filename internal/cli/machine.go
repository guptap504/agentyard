package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// harnessesOf fills in what m offers of the harnesses it has: each one, which
// runs here if one of its isolations is available (with nil sandboxes,
// as a form's fallback before a machine answers: each, as itself), its
// models (none in a fallback), and what the forms look up about it. That's
// also there for more, which it can get.
func harnessesOf(m *ui.Machine, sandboxes []ui.Sandbox, have []harness.Offer, more ...harness.Offer) {
	fallback := sandboxes == nil
	m.DefaultHarness, m.Runs, m.SandboxLogin, m.Asks = harness.DefaultName(), map[string][]string{}, map[string]bool{}, map[string]string{}
	m.SharedLogin, m.Harnesses = map[string]string{}, nil
	m.ProjectSettings = harness.Default().UI().ProjectSettings
	for _, o := range slices.Concat(more, have) { // what it says of its own goes first
		m.Runs[o.Name], m.SandboxLogin[o.Name] = o.Isolations, o.SandboxLogin
		delete(m.Asks, o.Name)
		delete(m.SharedLogin, o.Name)
		if slices.Contains(o.Isolations, harness.IsolationNone) {
			m.Asks[o.Name] = o.Asks
		}
		why := o.SharedLogin
		if m.Space != "" && o.Apart != nil { // a login made in an agent's window there
			why = *o.Apart
		}
		if why != "" {
			m.SharedLogin[o.Name] = why
		}
	}
	for _, o := range have {
		c := ui.Choice{ID: o.Name, Label: o.Title(), Detail: o.Detail, Available: fallback}
		if fallback {
			m.Harnesses = append(m.Harnesses, c)
			continue
		}
		if o.Sandboxed != "" {
			c.Detail += "; " + o.Sandboxed
		}
		for _, sb := range sandboxes {
			c.Available = c.Available || sb.Available && slices.Contains(o.Isolations, sb.ID)
		}
		if !c.Available && slices.Equal(o.Isolations, []string{harness.IsolationVM}) {
			c.Why = "runs only in a microVM so far"
		}
		m.Harnesses = append(m.Harnesses, c)
	}
}

// FallbackMachine is what the forms offer while (or if) a machine can't
// say: no sandboxes or logins, and every harness.
func FallbackMachine() ui.Machine {
	var m ui.Machine
	harnessesOf(&m, nil, harness.Offers(runtime.GOOS))
	return m
}

// loginHarness is the harness whose host login the forms show and a
// machine forwards: the default one.
func loginHarness() harness.Adapter { return harness.Default() }

// Machine is what a machine offers an agent: host "" is this one; a
// host's answer comes from its daemon over the link.
func (b *uiBackend) Machine(ctx context.Context, host string) (ui.Machine, error) {
	if host != "" {
		return b.remoteMachine(ctx, host)
	}
	man, ok := setup.Load(b.env.dir())
	if !ok { // setup hasn't run: what it would find
		man = setup.Manifest{}
		if m, err := setup.Check(ctx, setup.Options{Home: b.env.dir(), User: b.env.UserHome}, nil); err == nil || errors.Is(err, setup.ErrMissing) {
			man = m
		}
	}
	m := machineOf(runtime.GOOS, runtime.GOARCH, man, b.hostLogin(ctx, man), "this machine hasn't been set up yet (agentyard setup)")
	if src, err := b.src(ctx); err == nil {
		if mc, ok := src.(machiner); ok {
			if mi, err := mc.Machine(ctx, ""); err == nil {
				// It looked just now: hostLogin has what it had when an agent
				// last needed the login, which may be gone since.
				if l := defaultLogin(mi.Logins); l != nil && !(m.Logins[0].Here && l.Here) && man.Sandbox != setup.SandboxNone {
					m.Logins[0] = *l
				}
				m.Logins = append(m.Logins, otherLogins(mi.Logins)...)
				m.Versions, m.Available = mi.Versions, mi.Available
			}
		}
	}
	m.Logins = offered(m.Logins)
	if mesh, err := config.LoadMesh(b.meshFile(), b.env.UserHome); err == nil {
		chosen(&m, &mesh.Defaults.Isolation.V)
	}
	return m, nil
}

// chosen has the user's choice of an isolation for a machine in it; nil is a
// machine that can't be told one.
func chosen(m *ui.Machine, isolation *string) {
	if isolation == nil {
		return
	}
	m.Chose, m.CanChoose = *isolation, true
	m.Default = cmp.Or(m.Chose, m.Best)
}

// DefaultIsolation writes it into the machine's own mesh.yaml, which its daemon
// follows.
func (b *uiBackend) DefaultIsolation(ctx context.Context, host, isolation string) error {
	if host != "" {
		return b.manage(ctx, host, manageIsolation, isolationParams{Isolation: isolation}, nil)
	}
	if isolation != "" {
		m, err := b.Machine(ctx, "")
		if err != nil {
			return err
		}
		i := slices.IndexFunc(m.Sandboxes, func(s ui.Sandbox) bool { return s.ID == isolation })
		if i >= 0 && !m.Sandboxes[i].Available {
			return fmt.Errorf("%s isn't usable here: %s", m.Sandboxes[i].Label, m.Sandboxes[i].Why)
		}
	}
	return config.SetDefaultIsolation(b.meshFile(), b.env.UserHome, isolation)
}

// offered leaves out the logins of coding agents that the user doesn't have.
func offered(all []ui.Login) []ui.Login {
	return slices.DeleteFunc(all, func(l ui.Login) bool { return harness.Shelved(l.Harness) })
}

// otherLogins are the daemon's answers for the harnesses besides the
// default one, whose login the forms already show (and a machine
// forwards).
func otherLogins(ls []control.HarnessLogin) []ui.Login {
	var out []ui.Login
	for _, l := range ls {
		if l.Harness != loginHarness().Info().Name {
			out = append(out, ui.Login{Harness: l.Harness, Known: true, Here: l.Here, Detail: l.Detail, More: l.More, Optional: l.Optional})
		}
	}
	return out
}

// defaultLogin is the daemon's answer for the default harness, nil without
// one.
func defaultLogin(ls []control.HarnessLogin) *ui.Login {
	for _, l := range ls {
		if l.Harness == loginHarness().Info().Name {
			return &ui.Login{Harness: l.Harness, Known: true, Here: l.Here, Detail: l.Detail, More: l.More, Optional: l.Optional}
		}
	}
	return nil
}

// modelLister is a daemon connection that asks harnesses for models.
type modelLister interface {
	Models(ctx context.Context, host, harness string) (control.ModelsResult, error)
}

// versionChecker is a daemon connection that looks for newer harnesses.
type versionChecker interface {
	CheckVersions(ctx context.Context, host, harness string) error
	UseVersion(ctx context.Context, host, harness, version string) error
	InstallVersion(ctx context.Context, host, harness, version string) error
	RemoveVersion(ctx context.Context, host, harness string) error
}

func (b *uiBackend) CheckVersions(ctx context.Context, host string) error {
	return b.onVersions(ctx, func(vc versionChecker) error { return vc.CheckVersions(ctx, host, "") })
}

func (b *uiBackend) UseVersion(ctx context.Context, host, harness, version string) error {
	return b.onVersions(ctx, func(vc versionChecker) error { return vc.UseVersion(ctx, host, harness, version) })
}

func (b *uiBackend) InstallVersion(ctx context.Context, host, harness, version string) error {
	return b.onVersions(ctx, func(vc versionChecker) error { return vc.InstallVersion(ctx, host, harness, version) })
}

func (b *uiBackend) RemoveVersion(ctx context.Context, host, harness string) error {
	return b.onVersions(ctx, func(vc versionChecker) error { return vc.RemoveVersion(ctx, host, harness) })
}

func (b *uiBackend) onVersions(ctx context.Context, do func(versionChecker) error) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	vc, ok := src.(versionChecker)
	if !ok {
		return errors.New("the daemon can't look for newer versions")
	}
	if err = do(vc); err != nil && strings.Contains(err.Error(), "unknown method") {
		return errors.New("the daemon here is older than this app: agentyard daemon restart")
	}
	return err
}

// browserInstaller is a daemon connection that installs the browser.
type browserInstaller interface {
	InstallBrowser(ctx context.Context, on func(progress.Event)) error
}

func (b *uiBackend) InstallBrowser(ctx context.Context, say func(string)) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	bi, ok := src.(browserInstaller)
	if !ok {
		return errors.New("the daemon can't install the browser")
	}
	var rate progress.Rate
	err = bi.InstallBrowser(ctx, func(e progress.Event) {
		switch {
		case say == nil:
		case e.Bytes != nil:
			say(e.Msg + ": " + progress.BytesLine(*e.Bytes, rate.Add(e.Time, e.Bytes.Done)))
		default:
			say(e.Msg)
		}
	})
	if err != nil && strings.Contains(err.Error(), "unknown method") {
		return errors.New("the daemon here is older than this app: agentyard daemon restart")
	}
	return err
}

func (b *uiBackend) Browse(ctx context.Context, do func(context.Context, wire.BrowseCall) wire.BrowseAnswer) error {
	src, err := b.env.Dial(ctx, b.env.dir())
	if err != nil {
		return err
	}
	c, ok := src.(interface {
		Browse(context.Context, func(context.Context, wire.BrowseCall) wire.BrowseAnswer) error
	})
	if !ok {
		return progress.ErrUnsupported
	}
	return c.Browse(ctx, do)
}

func (b *uiBackend) BrowserInstalled() (dir, version string, ok bool) {
	versions.Load(b.env.dir()) // the daemon may have found a newer one
	return setup.BrowserInstalled(b.env.dir())
}

func (b *uiBackend) AdBlockerInstalled() (dir string, ok bool) {
	versions.Load(b.env.dir())
	dir, _, ok = setup.AdBlockerInstalled(b.env.dir())
	return dir, ok
}

func (b *uiBackend) Models(ctx context.Context, host, harness string) ([]ui.Choice, error) {
	var ms []control.ModelInfo
	if src, err := b.src(ctx); err == nil {
		ml, ok := src.(modelLister)
		if !ok {
			return nil, errors.New("the daemon can't ask harnesses for their models")
		}
		r, err := ml.Models(ctx, host, harness)
		if err != nil {
			if strings.Contains(err.Error(), "unknown method") || strings.Contains(err.Error(), "unknown control method") {
				return nil, fmt.Errorf("agentyard on %s is older than this one: update it", cmp.Or(host, "this machine"))
			}
			return nil, err
		}
		ms = r.Models
	} else if host != "" {
		return nil, errors.New("agentyard isn't running, so " + host + " can't be asked")
	} else {
		got, err := setup.ListModels(ctx, setup.Options{Home: b.env.dir(), User: b.env.UserHome}, harness)
		if err != nil {
			return nil, err
		}
		for _, m := range got {
			ms = append(ms, control.ModelInfo{ID: m.ID, Label: m.Label, Detail: m.Detail})
		}
	}
	out := []ui.Choice{}
	for _, m := range ms {
		out = append(out, ui.Choice{ID: m.ID, Label: cmp.Or(m.Label, m.ID), Detail: m.Detail, Available: true})
	}
	return out, nil
}

// machiner is a daemon connection that describes machines.
type machiner interface {
	Machine(ctx context.Context, host string) (control.MachineInfo, error)
}

func (b *uiBackend) remoteMachine(ctx context.Context, host string) (ui.Machine, error) {
	src, err := b.src(ctx)
	if err != nil {
		return ui.Machine{}, err
	}
	mc, ok := src.(machiner)
	if !ok {
		return ui.Machine{}, errors.New("the daemon can't describe other machines")
	}
	mi, err := mc.Machine(ctx, host)
	if err != nil {
		if strings.Contains(err.Error(), "unknown method") || strings.Contains(err.Error(), "unknown control method") {
			return ui.Machine{}, fmt.Errorf("%s's agentyard is older than this one: update it in Machines (or agentyard host add %s again)", host, host)
		}
		// The link's errors name the host already ("devbox: the link to
		// devbox is down"): say it once.
		return ui.Machine{}, fmt.Errorf("asking %s: %s", host, strings.TrimPrefix(err.Error(), host+": "))
	}
	var man setup.Manifest
	if len(mi.Manifest) > 0 {
		_ = json.Unmarshal(mi.Manifest, &man)
	}
	m := remoteMachineOf(host, b.selfName(), mi.OS, mi.Arch, man, mi.DefaultLogin, mi.ForwardLogin, b.selfCanForward(ctx), mi.Space)
	if l := defaultLogin(mi.Logins); l != nil {
		m.Logins[0] = *l
	}
	m.Logins, m.Versions = append(m.Logins, otherLogins(mi.Logins)...), mi.Versions
	m.Available = mi.Available
	chosen(&m, mi.Isolation)
	if mi.Space != nil {
		for i := range m.Logins {
			m.Logins[i].Theirs, m.Logins[i].Here = m.Logins[i].Here, false
		}
	}
	for i := range m.Logins {
		standIn(&m.Logins[i], host, m.ForwardFrom, mi)
	}
	itsOwn(&m, mi)
	return m, nil
}

// itsOwn has m, another machine, offer the coding agents that it says it has,
// not this computer's.
func itsOwn(m *ui.Machine, mi control.MachineInfo) {
	if mi.Harnesses == nil { // an older one, which went by this computer's
		m.Logins = offered(m.Logins)
		return
	}
	harnessesOf(m, m.Sandboxes, mi.Harnesses, harness.Offers(mi.OS)...)
	m.Logins = slices.DeleteFunc(m.Logins, func(l ui.Login) bool {
		return !slices.ContainsFunc(mi.Harnesses, func(o harness.Offer) bool { return o.Name == l.Harness })
	})
}

// selfCanForward: this machine has a login of the default harness to
// forward (or it can't tell yet, so it doesn't rule it out).
func (b *uiBackend) selfCanForward(ctx context.Context) bool {
	man, _ := setup.Load(b.env.dir())
	l := b.hostLogin(ctx, man)
	return l.Here || !l.Known
}

// standIn says of a login that host has none of its own of whether this
// computer's (self's) stands in for it, or could.
func standIn(l *ui.Login, host, self string, mi control.MachineInfo) {
	l.ForwardFrom = self
	if l.Here {
		return
	}
	ours := slices.IndexFunc(mi.Forwardable, func(f control.HarnessLogin) bool { return f.Harness == l.Harness })
	a, ok := harness.Get(l.Harness)
	switch by := mi.LoginsOf[l.Harness]; {
	case !ok:
	case by != "":
		l.CanForward = ours >= 0 && mi.Forwardable[ours].Here
		l.Forwarding, l.ForwardFrom, l.LentBy, l.Detail = true, by, by, "uses "+by+"'s login"
	case mi.Space != nil && (ours < 0 || !mi.Forwardable[ours].Here):
		l.Detail = "no " + a.Info().Short + " login on " + self + " to use there yet"
		if t := a.Auth().Host.Text.Optional; t != "" {
			l.Detail += ": " + t
		}
	case ours < 0 || !mi.Forwardable[ours].Here:
		l.Detail = "no " + a.Info().Short + " login there or on " + self + " yet"
		if t := a.Auth().Host.Text.Optional; t != "" {
			l.Detail += ": " + t
		}
	case !mi.AnyLogin && l.Harness != loginHarness().Info().Name:
		l.Detail = "no " + a.Info().Short + " login of its own, and " + host + "'s agentyard is too old to use " + self + "'s: update it in Machines"
	case mi.ForwardLogin:
		l.CanForward, l.Forwarding = true, true
		l.Detail = "uses " + self + "'s login: " + strings.TrimPrefix(mi.Forwardable[ours].Detail, "reused: ")
	case mi.Space != nil:
		l.CanForward, l.Detail = true, "none: "+self+" has one, which agents there don't use yet"
	default:
		l.CanForward, l.Detail = true, "no login of its own yet; "+self+" has one"
	}
}

// remoteMachineOf is what another machine offers, from its setup manifest
// and whether it has a login of the default harness (or gets self's
// forwarded, which needs one on self: selfLogin).
func remoteMachineOf(host, self, goos, arch string, man setup.Manifest, hasLogin, forwarding, selfLogin bool, space *control.SpaceInfo) ui.Machine {
	def := loginHarness().Info()
	l := ui.Login{Harness: def.Name, Known: true, Here: hasLogin, Detail: "its own " + def.Short + " login, reused"}
	if !hasLogin {
		l.Detail = ""
	}
	standIn(&l, host, self, control.MachineInfo{Space: space, ForwardLogin: forwarding, AnyLogin: true, Forwardable: []control.HarnessLogin{{Harness: def.Name, Here: selfLogin, Detail: def.Short}}})
	m := machineOf(goos, arch, man, l, host+" hasn't been set up yet (Update it in Machines, or agentyard host add "+host+")")
	m.Host, m.Forwards, m.ForwardFrom = host, forwarding, self
	if space != nil {
		m.Space, m.Owner = "~/"+config.SpaceName(space.ID), space.Owner
		harnessesOf(&m, m.Sandboxes, harness.Offers(goos))
		for _, o := range space.Others {
			if !o.Leaving && config.ValidID(o.ID) {
				m.Others = append(m.Others, ui.OtherSpace{ID: o.ID, Names: cleanNames(o.Names), Used: o.Used, Linked: o.Linked})
			}
		}
	}
	if man.Sandbox == setup.SandboxNone {
		for i := range m.Sandboxes {
			if m.Sandboxes[i].ID == config.IsolationNone {
				m.Sandboxes[i].Detail = "the agent runs on " + host + " as your account there: it can read and change everything that account can"
			}
		}
	}
	return m
}

func (b *uiBackend) selfName() string {
	if m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome); err == nil {
		return m.SelfName()
	}
	return "this machine"
}

// machineOf builds the forms' options from a machine's setup manifest.
func machineOf(goos, arch string, man setup.Manifest, login ui.Login, unset string) ui.Machine {
	m := ui.Machine{Platform: platformName(goos, arch), OS: goos}
	vm := ui.Sandbox{ID: config.IsolationVM, Label: "MicroVM", Detail: "its own Linux VM (smolvm): only its project folder and the hosts you allow; your account and files stay out of reach", Isolated: true}
	switch {
	case man.Sandbox == setup.SandboxSmolvm:
		vm.Available = true
	case man.Sandbox == setup.SandboxNone, man.Sandbox == setup.SandboxGVisor:
		vm.Why = man.SandboxWhy
		// Only a hypervisor's step (manifests from before AdminStep may
		// hold gVisor's here).
		if u := man.Upgrade; u != nil && (man.GVisor == nil || man.GVisor.Upgrade == nil || u.Command != man.GVisor.Upgrade.Command) {
			vm.Upgrade = upgradeOf(u)
		}
	default:
		vm.Why = unset
	}
	gv := gvisorSandbox(goos, man.GVisor, unset)
	none := ui.Sandbox{ID: config.IsolationNone, Label: "No isolation", Available: true,
		Detail: "the agent runs on this machine as you: it can read and change everything your account can"}
	m.Sandboxes = []ui.Sandbox{vm, gv, devcontainerSandbox(goos, man.Container, unset), none}
	m.Default = config.IsolationNone
	switch {
	case vm.Available:
		m.Default = config.IsolationVM
	case gv.Available:
		m.Default = config.IsolationGVisor
	}
	m.Best = m.Default
	m.Logins = []ui.Login{login}
	harnessesOf(&m, m.Sandboxes, harness.Offers(goos))
	return m
}

// hostLogin says whether agents here can reuse a login of the default
// harness: the daemon's view of the one it found, or the account's own
// login file on a machine with no sandbox.
func (b *uiBackend) hostLogin(ctx context.Context, man setup.Manifest) ui.Login {
	a := loginHarness()
	l := ui.Login{Harness: a.Info().Name, Known: true}
	if man.Sandbox == setup.SandboxNone {
		file := a.UI().LoginFile
		if _, err := os.Stat(filepath.Join(b.env.UserHome, filepath.FromSlash(file))); err == nil && file != "" {
			dir, _, _ := strings.Cut(file, "/")
			l.Here, l.Detail = true, "this account's own "+a.Info().Short+" login (~/"+dir+")"
		} else {
			l.Detail = "no " + a.Info().Short + " login on this account yet: the agent asks you to log in once, in its window"
		}
		return l
	}
	snap := b.Snapshot(ctx)
	switch {
	case snap.Daemon == nil:
		l.Known, l.Detail = false, "checked once the daemon runs"
	case snap.Daemon.LoginVia != "":
		l.Here, l.Detail = true, "uses "+snap.Daemon.LoginVia+"'s "+a.Info().Short+" login"
	case !snap.Daemon.Login.IsZero():
		l.Here, l.Detail = true, "your "+a.Info().Short+" login on this Mac, reused; token "+creds.ExpiryText(snap.Daemon.Login, time.Now())
	case snap.Daemon.LastError != "":
		l.Detail, l.More = "no "+a.Info().Short+" login to reuse yet: sign in with "+a.Info().Binary+" here, or the agent signs in once in its window", snap.Daemon.LastError
	default:
		l.Known, l.Detail = false, "not checked yet: the daemon looks for your "+a.Info().Short+" login when an agent first needs it"
	}
	return l
}

func platformName(goos, arch string) string {
	switch goos {
	case "darwin":
		goos = "macOS"
	case "linux":
		goos = "Linux"
	case "windows":
		goos = "Windows"
	}
	return goos + " on " + arch
}

func (b *uiBackend) ForwardLogin(host string, on bool) error { return setForwardLogin(b.env, host, on) }

func (b *uiBackend) UseLogins(ctx context.Context, host string) error {
	return b.manage(ctx, host, control.ManageUseLogins, struct{}{}, nil)
}

// devcontainerSandbox describes isolation: devcontainer on a machine.
func devcontainerSandbox(goos string, c *setup.Container, unset string) ui.Sandbox {
	sb := ui.Sandbox{ID: config.IsolationContainer, Label: "Dev container", Isolated: true,
		Detail: "a container from a devcontainer.json agentyard writes: its project folder, no network of its own, only the hosts you allow through agentyard's proxy; no ephemeral workers"}
	switch {
	case c == nil:
		sb.Why = unset
		return sb
	case c.Why != "":
		sb.Why = c.Why
		if c.Fix != "" && c.Upgrade == nil {
			sb.Why += ": " + c.Fix
		}
		sb.Upgrade = upgradeOf(c.Upgrade)
		return sb
	}
	sb.Available = true
	if goos == "linux" && c.Kind == "docker" && c.Rootless {
		sb.Detail = "Docker, rootless: " + sb.Detail
		sb.Warning = fmt.Sprintf("Rootless Docker makes the agent uid %d on this machine, not you. agentyard shares the project and the agent's state with that uid (ACLs, set as you; no root anywhere), and gives the agent's files back to you when it stops. Until then, files it creates show as owned by %d, and a file it creates private stays private to it. Rootless Podman or a microVM don't have this.", c.AgentUID, c.AgentUID)
		return sb
	}
	kind := map[string]string{"docker": "Docker", "podman": "Podman"}[c.Kind]
	switch {
	case c.Rootless:
		sb.Detail = kind + ", rootless: " + sb.Detail
	case goos == "linux":
		sb.Detail = kind + " runs as root here, so an escape from the container is root on this machine: " + sb.Detail
	default:
		sb.Detail = kind + " in its own Linux VM: " + sb.Detail
	}
	return sb
}

// upgradeOf is an admin step for the forms.
func upgradeOf(u *setup.Upgrade) *ui.Upgrade {
	if u == nil {
		return nil
	}
	return &ui.Upgrade{Command: u.Command, Then: u.Then, Gives: u.Gives, Relogin: u.Relogin, Restart: u.Restart}
}

// gvisorSandbox is the gVisor card: a user-space kernel, rootless, for
// Linux machines without a usable hypervisor.
func gvisorSandbox(goos string, g *setup.GVisor, unset string) ui.Sandbox {
	sb := ui.Sandbox{ID: config.IsolationGVisor, Label: "gVisor sandbox", Isolated: true,
		Detail: "a user-space kernel (gVisor), rootless: only its project folder and the hosts you allow; slower than a microVM on builds, and CPU and memory limits aren't enforced"}
	switch {
	case goos != "linux":
		sb.Why = "gVisor runs only on Linux"
	case g == nil:
		sb.Why = unset
	case g.Ready():
		sb.Available = true
	default:
		sb.Why = g.Why
		sb.Upgrade = upgradeOf(g.Upgrade)
	}
	return sb
}
