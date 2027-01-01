package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all" // every adapter
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// Adapter is the harness adapter of s's harness (ErrNoAdapter if
// agentyard has none).
func (s *Spec) Adapter() (harness.Adapter, error) {
	a, ok := harness.At(s.Harness, s.Script)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoAdapter, s.Harness)
	}
	return a, nil
}

// HasConversation reports whether the state dir holds a conversation to
// continue, of any harness (each adapter's HasConversation).
func HasConversation(stateDir, workdir string) bool {
	for _, a := range harness.All() {
		if a.HasConversation(stateDir, workdir) {
			return true
		}
	}
	return false
}

// SetHostMeta sets the lookup of what the host's login of a harness is
// (its kind, and where it was found), for plans made without an
// Env.HostMeta: the daemon sets it; unset, nothing is known.
func SetHostMeta(f func(harness string) (harness.LoginMeta, bool)) { hostMeta.Store(&f) }

var hostMeta atomic.Pointer[func(string) (harness.LoginMeta, bool)]

// SetHostLogin sets the check of whether the host has a fresh login of a
// harness that reuse can project: a harness's default auth may depend on
// it (agy's is reuse when it does, else login). The daemon sets it (creds
// reads the Keychain at most once a minute); unset, there's no host login.
func SetHostLogin(f func(harness string) bool) { hostLogin.Store(&f) }

var hostLogin atomic.Pointer[func(string) bool]

// HostLogin runs the check SetHostLogin set (false if none).
func HostLogin(harness string) bool {
	f := hostLogin.Load()
	return f != nil && *f != nil && (*f)(harness)
}

// SwapHosts are every host a credential may be swapped in for: the swap
// proxy's CA is constrained to them.
func SwapHosts() []string {
	var out []string
	for _, a := range harness.All() {
		out = append(out, a.Auth().SwapHosts...)
	}
	return out
}

// UnopenedHosts are the hosts any harness has traffic for that must not be
// opened (harness.Auth.Unopened).
func UnopenedHosts() []string {
	var out []string
	for _, a := range harness.All() {
		out = append(out, a.Auth().Unopened...)
	}
	return out
}

// UnopenedHostsOf is UnopenedHosts for one harness.
func UnopenedHostsOf(name string) []string {
	if a, ok := harness.Get(name); ok {
		return a.Auth().Unopened
	}
	return nil
}

// unopenedProxy is where an agent under iso sends what must not be opened.
func unopenedProxy(iso string) string {
	switch iso {
	case IsolationNone:
		return ""
	case IsolationVM: // smolvm opens TLS itself, so past it: the relay
		return harness.GuestAnswerURL
	}
	return fmt.Sprintf("http://%s:x@127.0.0.1:%d", harness.UnopenedUser, ContainerProxyPort)
}

// harnessInput is what s's adapter is configured from, for an agent under
// isolation iso (sandbox names it in sentences).
func (s *Spec) harnessInput(env Env, iso, sandbox string) harness.Input {
	in := harness.Input{
		Name: s.Name, Address: s.Address(), Home: env.Dir,
		StateDir: s.StateDir(env.Dir), GuestState: s.guestState(),
		Workdir: s.Workdir(), Project: s.Path, UserHome: env.UserHome,
		Isolation: iso, Sandbox: sandbox, OS: hostOS,
		Version: s.Toolchain.HarnessVersion, Model: s.Model,
		Permissions:   harness.Permissions{Mode: s.Permissions.Mode, Allow: s.Permissions.Allow},
		Session:       s.Session,
		Instructions:  s.Instructions,
		Agentyard:     harness.MCPServer{Name: "agentyard", Command: append([]string{guestBinary}, guestMCPArgs(s)...)},
		HookExe:       harness.ShellQuote(guestBinary),
		UnopenedProxy: unopenedProxy(iso),
		Apart:         iso == IsolationNone && config.SpaceID(env.Dir) != "",
		ToolsHome:     config.InstallHome(env.Dir),
		// The state dir holds a conversation: session: resume continues it.
		HasConversation: env.HasConversation,
		Auth: harness.AuthInput{
			Mode: s.Auth.Mode, Default: s.Auth.Default, Forward: s.Auth.Forward, Endpoint: s.Auth.Endpoint,
			OwnLogin: env.OwnLogin,
			HostLogin: func() bool {
				fresh := env.HostLogin
				if fresh == nil {
					fresh = HostLogin
				}
				return fresh(s.LoginName())
			},
		},
	}
	if in.Apart {
		in.Auth.OwnLogin = false
	} else if env.OwnLoginOf != nil {
		in.Auth.OwnLogin = env.OwnLoginOf(s.Harness)
	}
	if env.HostMeta != nil {
		in.Auth.HostMeta = func() (harness.LoginMeta, bool) { return env.HostMeta(s.LoginName()) }
	} else if f := hostMeta.Load(); f != nil && *f != nil {
		in.Auth.HostMeta = func() (harness.LoginMeta, bool) { return (*f)(s.LoginName()) }
	}
	if env.HostLogins != nil {
		in.Auth.HostLogins = func() ([]harness.LoginMeta, error) { return env.HostLogins(s.LoginName()) }
	}
	if s.Auth.APIKey != nil {
		in.Auth.APIKey = s.Auth.APIKey.String()
	}
	for _, m := range s.MCP {
		in.MCP = append(in.MCP, harness.MCPServer{Name: m.Name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	if iso == IsolationNone {
		in.StateDir, in.GuestState = s.StateDir(env.Dir), s.StateDir(env.Dir)
		in.Workdir = s.Path
		in.Agentyard.Command = append([]string{env.HostExe}, guestMCPArgs(s)...)
		in.HookExe = hookExe(env.HostExe)
	}
	return in
}

// LoginName names, among the daemon's sources, the login s's agent reuses:
// its harness's, or in a space the machine's own (creds.OfMachine).
func (s *Spec) LoginName() string {
	if s.Auth.Machine {
		return s.Harness + "@machine"
	}
	return s.Harness
}

// apart settles, for an agent in a space, whose login it reuses: where the
// machine's own is kept, and what the plan says of it.
func (p *Plan) apart(s *Spec, dir string) {
	if config.SpaceID(dir) == "" {
		return
	}
	reused := false
	for i := range p.Credentials {
		if c := &p.Credentials[i]; c.HostLogin {
			reused = true
			if s.Auth.Machine {
				c.File = filepath.Join(filepath.Dir(c.File), "machine-"+filepath.Base(c.File))
				c.Source = "the login of this machine's own " + s.Harness + ", which the agent's settings name: never its refresh token"
			} else {
				c.Source = "the " + s.Harness + " login of the computer that added this machine, forwarded: never its refresh token"
			}
		}
	}
	switch {
	case !reused || p.AuthMode != AuthReuse:
	case s.Auth.Machine:
		p.AuthNote = "this machine's own login, as the agent's settings say; the harness holds a placeholder"
	default:
		p.AuthNote = "the login of the computer that added this machine, forwarded (never its refresh token); this machine's own isn't used; the harness holds a placeholder"
	}
}

// hostBinary is where setup linked a harness binary for agents with no
// isolation (runtime/bin, so a Rex server started without ~/.local/bin on
// its PATH still finds it), or "" for the bare name.
func hostBinary(home, name string) string {
	if linked := filepath.Join(home, "runtime", "bin", name); fileExists(linked) {
		return linked
	} else if b, err := os.ReadFile(linked + ".path"); err == nil && fileExists(strings.TrimSpace(string(b))) {
		return strings.TrimSpace(string(b)) // Windows: setup records where it is
	}
	return ""
}

// applyConfig puts an adapter's config into the plan: auth, credentials,
// the rendered files and the launch.
func (p *Plan) applyConfig(s *Spec, dir string, c harness.Config) {
	p.AuthMode, p.AuthNote = c.AuthMode, c.AuthNote
	p.Credentials = make([]Credential, 0, len(c.Credentials))
	for _, cr := range c.Credentials {
		p.Credentials = append(p.Credentials, Credential{Env: cr.Env, Hosts: cr.Hosts, Source: cr.Source, File: cr.File, InVM: cr.InVM, Prefix: cr.Prefix,
			Binding: cr.Binding, InEnvFile: cr.InEnvFile, HostLogin: cr.HostLogin, Header: cr.Header, HeaderFormat: cr.HeaderFormat, Paths: cr.Paths, Account: cr.Account,
			Extra: cr.Extra, Login: cr.Login, Rev: cr.Rev, Answered: cr.Answered})
	}
	p.Render = make([]RenderedFile, 0, len(c.Files))
	for _, f := range c.Files {
		p.Render = append(p.Render, RenderedFile{Path: f.Path, Purpose: f.Purpose, Content: f.Content, Merge: f.Merge})
	}
	p.HarnessHome = c.Home.Host
	p.Launch = c.Launch
	p.ShellStart = s.ShellStart
	p.HostUnset = c.HostUnset
	p.Warnings = c.Warnings
	p.apart(s, dir)
}

// noContinueYet is the Rex note of a resume with nothing to continue.
func noContinueYet(l harness.Launch, why string) string {
	return "no " + strings.Join(l.Continue, " ") + " yet: " + why + "; it's added once one exists"
}

// unsupported says which harnesses run under an isolation, for an error
// about one that doesn't.
func runsUnder(iso string) string {
	return strings.Join(harness.Labels(harness.Where(func(a harness.Adapter) bool { return harness.Runs(a, iso) })), ", ")
}

// EffectiveAuth is the auth mode s's agent gets (its harness may pick a
// default from its state dir and fresh, the host-login check; nil: the
// one SetHostLogin set).
func (s *Spec) EffectiveAuth(home string, fresh func(string) bool) string {
	a, err := s.Adapter()
	if err != nil || a.Auth().Pick == nil {
		return s.Auth.Mode
	}
	in := s.harnessInput(Env{Dir: home, HostLogin: fresh}, IsolationVM, "")
	mode, _ := a.Auth().Pick(in.Auth, s.StateDir(home))
	return mode
}

// runs reports whether s's harness runs under isolation iso.
func runs(s *Spec, iso string) bool {
	a, err := s.Adapter()
	return err == nil && harness.Runs(a, iso)
}

// guestBin is a folder on a sandbox's PATH, in the agent's state: the
// program in it runs the harness's layer (Plan.Runs), so another version
// needs no other sandbox.
const guestBin = "/state/bin"

// RunsLayers are the keys of the layers that the programs in an agent's
// state dir run (runsLayer).
func RunsLayers(stateDir string) []string {
	var out []string
	files, _ := os.ReadDir(filepath.Join(stateDir, "bin"))
	for _, f := range files {
		b, _ := projectfs.ReadSmall(stateDir, "bin/"+f.Name(), 4<<10) // the agent may have changed it
		if _, rest, ok := strings.Cut(string(b), "exec "+toollayer.Mount+"/"); ok {
			key, _, _ := strings.Cut(rest, "/")
			out = append(out, key)
		}
	}
	return out
}

// runsLayer is the program in guestBin that runs tools' first layer, the
// harness's.
func (s *Spec) runsLayer(env Env, tools []toollayer.Layer) (*RenderedFile, error) {
	a, err := s.Adapter()
	if err != nil {
		return nil, err
	}
	name := a.Info().Binary
	return &RenderedFile{
		Path: filepath.Join(s.SandboxState(env.Dir), "bin", name), Purpose: "runs " + tools[0].Title,
		Content: "#!/bin/sh\nexec " + tools[0].Guest() + "/" + tools[0].Bin[0] + "/" + name + " \"$@\"\n",
	}, nil
}

// forwards reports whether a harness has a login that agents reuse, so that
// another machine's can stand in for it.
func forwards(name string) bool {
	a, ok := harness.Get(name)
	return ok && a.Auth().Host != nil
}
