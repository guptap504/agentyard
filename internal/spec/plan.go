package spec

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/guptap504/agentyard/internal/harness"
	toollayer "github.com/guptap504/agentyard/internal/layer"
)

// ErrNoAdapter means agentyard has no adapter for the agent's harness yet.
var ErrNoAdapter = errors.New("no harness adapter yet")

// ErrRemote means the agent runs on another host, whose daemon plans and
// runs its spawn (§7).
var ErrRemote = errors.New("the agent runs on another host")

// Env is what a plan needs from the host.
type Env struct {
	Dir      string // agentyard home (~/.agentyard or $AGENTYARD_HOME)
	TZ       string // host time zone, passed to the harness
	GuestDir string // host dir holding the linux/arm64 agentyard binary; default <Dir>/guest
	// HasConversation says the agent's state dir already holds a
	// conversation (see HasConversation), so session: resume continues it.
	HasConversation bool
	// HostLogin says whether the host has a fresh login of a harness
	// (for a default auth that depends on it); nil means the check SetHostLogin set.
	HostLogin func(harness string) bool
	// HostMeta is the non-secret part of the host login agentyard last
	// projected for a harness (ok false: none), for the plan's warnings;
	// nil: not known here.
	HostMeta func(harness string) (m harness.LoginMeta, ok bool)
	// HostLogins lists the non-secret part of every host login of a
	// harness that keeps one per account (harness.AuthInput.HostLogins);
	// nil: not known here.
	HostLogins func(harness string) ([]harness.LoginMeta, error)
	// Isolation is the machine's sandbox: "" (smolvm), IsolationGVisor
	// (Linux without a usable hypervisor), or IsolationNone, when it has
	// none and agents run on the host, as the user (setup's SandboxNone;
	// PlanHost).
	Isolation string
	// HostExe is this agentyard binary, which an unisolated agent's hooks
	// and MCP server run (its guest commands, on the host).
	HostExe string
	// UserHome is the user's home directory, where an unisolated harness
	// keeps its own conversations.
	UserHome string
	// OwnLogin: this account has a login of the agent's harness of its
	// own, which an unisolated agent uses itself. Without one it gets the
	// daemon's reused or forwarded login through the swap proxy.
	OwnLogin bool
	// OwnLoginOf, if set, answers OwnLogin per harness instead.
	OwnLoginOf func(harness string) bool
	// Container is this machine's container engine for isolation:
	// devcontainer; nil when it has none.
	Container *ContainerEnv
	// GVisor is this machine's gVisor; nil when it has none.
	GVisor *GVisorEnv
	// GitObjects is a worker's project object store (git rev-parse
	// --git-common-dir + /objects), which its clone borrows from; ""
	// means <project>/.git/objects.
	GitObjects string
}

// DefaultMemory is a VM's memory in MiB when its spec sets none (0:
// smolvm's own, half the host's RAM up to 8 GiB). On Windows a running VM
// reserves all of it against RAM plus the page file, so it's 2 GiB there.
var DefaultMemory = map[string]int{"windows": 2048}[runtime.GOOS]

// AgentOwns ends a writable -v mount on Windows: NTFS records no Unix
// owner, so smolvm shows a file as root's, mode 755, and the agent (uid
// 1000) couldn't write the project. With it, a file that records no owner
// of its own is the agent's. On macOS and Linux every file has an owner,
// so it would change nothing but the create args (and recreate VMs).
var AgentOwns = map[string]string{"windows": ":uid=1000,gid=1000"}[runtime.GOOS]

// WorkerStaged: a worker's VM works on a copy of its clone on the VM's
// own disk (smolvm's :staged mount), not on the host's folder. On a
// Windows host, git in the VM sometimes can't read back an object it has
// just written to the shared folder ("loose object … is corrupt",
// "invalid object … Error building trees": 6 commits of 25 on a test
// laptop with smolvm 1.42, fsync or not); on the VM's disk none failed
// of 80. Only the result (a bundle in /out) has to reach the host.
var WorkerStaged = runtime.GOOS == "windows"

// WorkerChown hands a staged workspace, which smolvm copies in as root,
// to the agent user.
var WorkerChown = []string{"chown", "-R", "agent:agent", "/workspace"}

// WorkerObjectsAt is where a worker's VM sees the project's object store
// (which its clone borrows from), when not at the host's own path: on
// Windows the host's C:\… means nothing to Linux git.
var WorkerObjectsAt = map[string]string{"windows": "/opt/agentyard-objects"}[runtime.GOOS]

// EnvelopeArg is the placeholder for the first prompt, the last argument of
// the harness command line. The broker replaces it with the message's
// envelope, or drops it when there's no message.
const EnvelopeArg = harness.Envelope

// Plan is what spawning a stopped agent would run (§2.1 spawn sequence).
// Nothing in it is a secret: credentials appear only as references.
type Plan struct {
	Address  string         `json:"address"`
	Template TemplatePlan   `json:"template"`
	Instance InstancePlan   `json:"instance"`
	Render   []RenderedFile `json:"render"`
	// Runs is the program a sandbox's PATH has for the harness, written at
	// spawn: it runs the layer of the version agents use (nil: no sandbox).
	Runs        *RenderedFile `json:"runs,omitempty"`
	Credentials []Credential  `json:"credentials"`
	// HostEnv is the file an unisolated agent's launch sources first (0600,
	// written at spawn): each credential's env var as its swap proxy
	// placeholder, the proxy settings, and HostUnset unset. "" = none.
	HostEnv   string   `json:"host_env,omitempty"`
	HostUnset []string `json:"host_unset,omitempty"`
	Rex       RexPlan  `json:"rex"`
	// AuthMode is the auth the harness gets (§6): AuthReuse, AuthAPIKey or
	// AuthLogin. It is the spec's, or what the harness picks for
	// its default (harness.Auth.Pick), and AuthNote then says why.
	AuthMode string `json:"auth_mode"`
	AuthNote string `json:"auth_note,omitempty"`
	// Isolation is IsolationNone for an agent that runs on the host, as
	// the user (PlanHost); "" for one in its VM.
	Isolation string `json:"isolation,omitempty"`
	// Worker is an ephemeral project's worker's workspace and result
	// (worker.go); nil for any other agent.
	Worker *WorkerPlan `json:"worker,omitempty"`
	// Container is a dev container agent's devcontainer.json, relay and
	// env file (isolation: devcontainer); nil for any other agent.
	Container *ContainerPlan `json:"container,omitempty"`
	// HarnessHome is the harness's config home on the host, which Render
	// is relative to; Launch is its command line (the argv is in Rex).
	HarnessHome string         `json:"-"`
	Launch      harness.Launch `json:"-"`
	// ShellStart are the agent's start commands, which its launch asks the
	// daemon for: here only so that a change of them shows.
	ShellStart string `json:"-"`
	// Warnings are the harness's about this start: what to do before it
	// fails for want of it (`agentyard spec`, the app's agent settings).
	Warnings []string `json:"warnings,omitempty"`

	vars   []string     // the sandbox's own variables, as K=V
	others []Credential // what a VM is made with for the agent's subagents
}

// Cmd is one command line. Dir, if set, is its working directory.
type Cmd struct {
	Argv []string `json:"argv"`
	Dir  string   `json:"dir,omitempty"`
}

func (c Cmd) String() string { return ShellJoin(c.Argv) }

// TemplatePlan: build the template if Path doesn't exist.
type TemplatePlan struct {
	Hash string `json:"hash"`
	Path string `json:"path"`
	// Image is a dev container template's image tag; Path is then a
	// marker file naming it, written once the image is built.
	Image    string         `json:"image,omitempty"`
	Inputs   TemplateInputs `json:"inputs"`
	BuildDir string         `json:"build_dir"`
	Files    []RenderedFile `json:"files"`
	Build    []Cmd          `json:"build"`
	// Layers are the agent's tool layers, each filled (Cmds) if its folder
	// doesn't exist yet, after the template is built: the fill VM is made
	// from it.
	Layers []LayerPlan `json:"layers"`
}

// LayerPlan: fill the layer into Path (running Cmds) if it doesn't exist. The fill packs
// nothing: the recipe runs in a VM made from the template, writes into
// Staging (mounted at /out), and Staging is renamed to Path once the copy
// matches what Linux wrote.
type LayerPlan struct {
	toollayer.Layer
	Key     string `json:"key"`
	Path    string `json:"path"`    // <home>/layers/<key>
	Staging string `json:"staging"` // <home>/layers/.fill-<key>
	Cmds    []Cmd  `json:"cmds"`
}

// LayerVMPrefix starts every fill machine's name (LayerVMName).
const LayerVMPrefix = "agentyard-layer-"

// LayerVMName is the fill machine of the layer with this key: smolvm
// names can't hold dots, so the version's become dashes.
func LayerVMName(key string) string { return LayerVMPrefix + strings.ReplaceAll(key, ".", "-") }

// MinBuildMemory (MiB) is the least a template or layer is built with: an
// agent may run in less than installing its tools takes.
const MinBuildMemory = 1024

// buildMemory is the create flags for a build machine's memory: the
// agent's own when its spec sets one, so its build takes no more of the
// host than it will (none: smolvm's default). It isn't in the template's
// hash.
func buildMemory(s *Spec) []string {
	mem := cmp.Or(s.Resources.Memory, DefaultMemory)
	if mem <= 0 {
		return nil
	}
	return []string{"--mem", fmt.Sprint(max(mem, MinBuildMemory))}
}

// layerPlans plans the fills of ls from the template at tpl.
func layerPlans(home, prefix, tpl string, mem []string, ls []toollayer.Layer) []LayerPlan {
	dir := filepath.Join(home, toollayer.Dir)
	byRef := map[string]toollayer.Layer{}
	for _, l := range ls {
		byRef[l.Ref()] = l
	}
	out := make([]LayerPlan, 0, len(ls))
	for _, l := range ls {
		var needs []string
		for _, n := range l.Needs {
			needs = append(needs, byRef[n].PathDirs()...)
		}
		vm := prefix + LayerVMName(l.Key())
		staging := filepath.Join(dir, ".fill-"+l.Key())
		create := []string{"smolvm", "machine", "create", "--name", vm, "--from", tpl, "-u", "root", "-v", staging + ":/out"}
		create = append(create, mem...)
		if !l.Fixed {
			// A fixed layer installs at its own /opt/layers path.
			create = append(create, "-v", dir+":"+toollayer.Mount+":ro")
		}
		for _, h := range l.Hosts {
			create = append(create, "--allow-host", h)
		}
		out = append(out, LayerPlan{
			Layer: l, Key: l.Key(), Path: filepath.Join(dir, l.Key()), Staging: staging,
			Cmds: []Cmd{
				{Argv: create},
				{Argv: []string{"smolvm", "machine", "start", "--name", vm}},
				{Argv: []string{"smolvm", "machine", "exec", "--name", vm, "-u", "root", "--", "sh", "-c", toollayer.FillScript(l, "/out", needs)}},
				{Argv: []string{"smolvm", "machine", "delete", "--name", vm, "-f"}},
			},
		})
	}
	return out
}

// InstancePlan: Start if the instance carries every one of Labels,
// otherwise Recreate (the delete is skipped when no instance exists).
// agentyard.template is the template hash; agentyard.create hashes the rest
// of the create argv, so changed mounts, egress, ports or resources also
// recreate it (about 0.5 s) at the next start.
type InstancePlan struct {
	Name     string            `json:"name"`
	Labels   map[string]string `json:"labels"`
	Start    Cmd               `json:"start"`
	Recreate []Cmd             `json:"recreate"`
}

// Instance labels.
const (
	LabelAgent    = "agentyard.agent"
	LabelTemplate = "agentyard.template"
	LabelCreate   = "agentyard.create"
	// LabelHome is HomeID of the agentyard home that made the instance, so
	// agentyard clean tells its own VMs from another home's. It isn't in
	// InstancePlan.Labels: an instance without it isn't recreated.
	LabelHome = "agentyard.home"
)

// HomeID identifies an agentyard home dir: the first 12 hex digits of the
// SHA-256 of its path, symlinks resolved.
// VMPrefix starts the name of every VM (and container) an agentyard home
// makes: "" for the default home, ~/.agentyard, so its VMs keep the names
// they had; ay and six characters of its HomeID for another, so two homes'
// agents may have one name and never share a VM ("ay3f9c2a-backend-agent").
func VMPrefix(dir, userHome string) string {
	if dir == "" || userHome == "" {
		return ""
	}
	real := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	if real(dir) == real(filepath.Join(userHome, ".agentyard")) {
		return ""
	}
	return "ay" + HomeID(dir)[:6] + "-"
}

func HomeID(dir string) string {
	p := filepath.Clean(dir)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:])[:12]
}

// RenderedFile is a file agentyard writes on the host before a spawn.
type RenderedFile struct {
	Path    string `json:"path"`
	Purpose string `json:"purpose"`
	Content string `json:"content,omitempty"`
	Merge   string `json:"-"` // how it joins what's there (harness.Merge*)
}

// Credential is one secret binding (§6). The value is read on the host at
// spawn into File (0600, host only) and never enters the VM.
type Credential struct {
	Env    string   `json:"env"`
	Hosts  []string `json:"hosts"`
	Source string   `json:"source"`
	File   string   `json:"file"`
	InVM   string   `json:"in_vm"`
	// Prefix starts the placeholder, so it looks like the real thing to a
	// harness that checks (the swap proxy, for an unisolated agent).
	Prefix string `json:"prefix,omitempty"`
	// Binding is the --credential binding's name; InEnvFile: a sandbox's
	// env file carries the placeholder; HostLogin: it's the reused host
	// login of the harness (else an API key).
	Binding   string `json:"-"`
	InEnvFile bool   `json:"-"`
	HostLogin bool   `json:"-"`
	// Header: in a VM, smolvm sets this request header to the whole of
	// HeaderFile (the secret as HeaderFormat says, written beside File)
	// on every request to Hosts (harness.Credential.Header).
	Header       string `json:"header,omitempty"`
	HeaderFormat string `json:"-"`
	// Paths limits the secret, on a host named here, to these paths and
	// what's under them (harness.Credential.Paths).
	Paths map[string][]string `json:"paths,omitempty"`
	// Account is which of the harness's host logins it holds
	// (harness.Credential.Account); "" for its one login.
	Account string `json:"account,omitempty"`
	// Extra: a login beside the one its model needs; Login names it, and
	// Rev tells it from another in its place (harness.Credential).
	Extra bool   `json:"extra,omitempty"`
	Login string `json:"login,omitempty"`
	Rev   string `json:"-"`
	// Absent: the start goes on without this one (creds.Projector says so:
	// an Extra the host has nothing to give for now).
	Absent bool `json:"-"`
	// Warn is what the start warns about this binding: in a VM, that
	// smolvm can't keep it to Paths.
	Warn string `json:"warn,omitempty"`
	// Answered: the daemon answers the harness's requests on the VM's
	// loopback with it (harness.Credential.Answered).
	Answered bool `json:"answered,omitempty"`
}

// HeaderFile is where a Header credential's header value is kept, beside
// its secret ("" for one without a Header).
func (c Credential) HeaderFile() string {
	if c.Header == "" {
		return ""
	}
	return c.File + ".header"
}

// RexPlan: NewSession if the session doesn't exist, else NewWindow. The
// broker tracks the agent's block by the ID these print (--json), since
// labels aren't unique.
type RexPlan struct {
	// Server is the Rex server the session lives on: "" for your own (rex:
	// host), or the VM's exposed socket (rex: vm).
	Server     string `json:"server,omitempty"`
	Session    string `json:"session"`
	Window     string `json:"window"`
	NewSession Cmd    `json:"new_session"`
	NewWindow  Cmd    `json:"new_window"`
	Note       string `json:"note,omitempty"`
}

// PlanSpawn lays out the spawn sequence for a local agent with a harness
// adapter.
func PlanSpawn(s *Spec, env Env) (*Plan, error) {
	if !s.Local() {
		return nil, fmt.Errorf("%w: %s's daemon on %s plans its spawn", ErrRemote, s.Name, s.Host)
	}
	if _, err := s.Adapter(); err != nil {
		return nil, err
	}
	switch iso, err := s.IsolationOn(env); {
	case err != nil:
		return nil, err
	case iso == IsolationNone:
		return PlanHost(s, env)
	case s.Sub != "":
		return planSub(s, env, iso)
	default:
		return planSandbox(s, env, iso)
	}
}

// planSandbox is PlanSpawn for an agent in a sandbox.
func planSandbox(s *Spec, env Env, iso string) (*Plan, error) {
	a, err := s.Adapter()
	if err != nil {
		return nil, err
	}
	switch {
	case iso == IsolationContainer:
		return PlanContainer(s, env)
	case iso == IsolationGVisor:
		return PlanGVisor(s, env)
	}
	hash := s.TemplateHash()
	vm := s.VMName()
	state := s.StateDir(env.Dir)
	workdir := s.Workdir()
	guestDir := env.GuestDir
	if guestDir == "" {
		guestDir = filepath.Join(env.Dir, "guest")
	}
	p := &Plan{Address: s.Address()}
	tplPath := s.TemplatePath(env.Dir)
	if s.Worker() {
		objects := env.GitObjects
		if objects == "" {
			objects = filepath.Join(s.Path, ".git", "objects")
		}
		p.Worker = &WorkerPlan{
			Task: s.Task, Branch: WorkerBranch(s.Task),
			Clone: WorkerClone(env.Dir, s.Name, s.Task), Objects: objects, Out: WorkerOut(env.Dir, s.Name, s.Task),
			Socket: s.SocketPath(env.Dir),
		}
		if err := checkSocket(p.Worker.Socket); err != nil {
			return nil, err
		}
	}

	// 1. Template.
	buildDir := filepath.Join(env.Dir, "templates", "build", hash)
	buildVM := s.VMPrefix + "agentyard-build-" + hash
	initSh, err := s.InitScript()
	if err != nil {
		return nil, err
	}
	p.Template = TemplatePlan{
		Hash:     hash,
		Path:     tplPath,
		Inputs:   s.TemplateInputs(),
		BuildDir: buildDir,
		Files: []RenderedFile{
			{Path: filepath.Join(buildDir, "Smolfile"), Purpose: "build machine: image, init", Content: s.Smolfile(buildDir)},
			{Path: filepath.Join(buildDir, "init.sh"), Purpose: initPurpose(s), Content: initSh},
		},
		Build: []Cmd{
			{Argv: append([]string{"smolvm", "machine", "create", "--name", buildVM, "--smolfile", filepath.Join(buildDir, "Smolfile")}, buildMemory(s)...)},
			{Argv: []string{"smolvm", "machine", "start", "--name", buildVM}},
			{Argv: []string{"smolvm", "machine", "stop", "--name", buildVM}},
			// Closed by default: a pack carries its build VM's egress policy
			// (P8), so an instance missing its egress flags gets no network
			// instead of the open internet. Every instance's --allow-host
			// replaces it. No network at all, not localhost only: smolvm
			// 1.45 won't pack a policy that reaches the host.
			{Argv: []string{"smolvm", "machine", "update", "--name", buildVM, "--no-net"}},
			{Argv: []string{"smolvm", "pack", "create", "--from-vm", buildVM, "-o", strings.TrimSuffix(tplPath, ".smolmachine")}},
			{Argv: []string{"smolvm", "machine", "delete", "--name", buildVM, "-f"}},
		},
	}

	tools, err := s.ToolLayers()
	if err != nil {
		return nil, err
	}
	if p.Runs, err = s.runsLayer(env, tools); err != nil {
		return nil, err
	}

	// 2. The harness's config (§6 credentials: reuse the host login
	// unless mesh.yaml names a key).
	hc, err := a.Configure(s.harnessInput(env, IsolationVM, "a VM"))
	if err != nil {
		return nil, err
	}
	p.applyConfig(s, env.Dir, hc)
	p.Warnings = append(p.Warnings, s.notRemoved(a.Info().Label, hc.Egress)...)
	subs := s.subNeeds(env, IsolationVM, "a VM", p)
	p.others = subs.creds
	tools = withTools(tools, subs.tools)
	p.Template.Layers = layerPlans(env.Dir, s.VMPrefix, tplPath, buildMemory(s), tools)

	// 3. Instance: create argv. Runtime flags override what the pack carries.
	// Under rex: vm the workload (the in-VM Rex server) runs as root, and
	// root's login shell drops every terminal to agent (P8, hardened).
	user := "agent"
	if s.RexInVM() {
		user = "root"
	}
	create := []string{"smolvm", "machine", "create", "--name", vm, "--from", p.Template.Path, "-u", user, "-w", workdir}
	if s.Resources.CPUs > 0 {
		create = append(create, "--cpus", fmt.Sprint(s.Resources.CPUs))
	}
	if mem := cmp.Or(s.Resources.Memory, DefaultMemory); mem > 0 {
		create = append(create, "--mem", fmt.Sprint(mem))
	}
	switch {
	case s.Kind == KindProject:
		create = append(create, "-v", s.Path+":/workspace"+AgentOwns)
	case p.Worker != nil:
		// The clone borrows the project's objects (alternates) at their
		// host path (or WorkerObjectsAt), read-only: the worker can't touch
		// the project's .git.
		ws := ":/workspace" + AgentOwns
		if WorkerStaged {
			ws, p.Worker.Staged = ":/workspace:staged", true // its owner is set by chown
		}
		create = append(create, "-v", p.Worker.Clone+ws,
			"-v", p.Worker.Objects+":"+cmp.Or(WorkerObjectsAt, p.Worker.Objects)+":ro", "-v", p.Worker.Out+":/out"+AgentOwns)
	}
	create = append(create, "-v", state+":/state"+AgentOwns, "-v", guestDir+":"+GuestMount+":ro")
	for _, r := range s.Reads {
		if path, ok := s.ReadPaths[r]; ok { // a missing folder is left out (a spec warning)
			create = append(create, "-v", path+":/peers/"+r+":ro")
		}
	}
	for _, mt := range s.Mounts {
		if mt.Writable {
			create = append(create, "-v", mt.Path+":"+mt.At+AgentOwns)
		} else {
			create = append(create, "-v", mt.Path+":"+mt.At+":ro")
		}
	}
	if len(tools) > 0 {
		// Every layer folder is mounted, read-only; the agent's PATH picks
		// its own. Login shells reset PATH, so AGENTYARD_PATH puts them back
		// (the template's profile hook).
		path, front, after := toollayer.PathEnv(tools)
		create = append(create, "-v", filepath.Join(env.Dir, toollayer.Dir)+":"+toollayer.Mount+":ro", "-e", "PATH="+path)
		if front != "" {
			create = append(create, "-e", "AGENTYARD_PATH="+front)
		}
		if after != "" {
			create = append(create, "-e", "AGENTYARD_PATH_AFTER="+after)
		}
		for _, e := range toollayer.AgentEnv(tools) {
			create = append(create, "-e", e)
		}
	}
	if err := checkMounts(s, create); err != nil {
		return nil, err
	}
	gitName := s.Address() + " (agentyard)"
	gitEmail := vm + "@agentyard.invalid"
	if hc.Home.Env != "" {
		create = append(create, "-e", hc.Home.Env)
	}
	create = append(create,
		"-e", "USER=agent", "-e", "AGENTYARD_AGENT="+s.Address(),
		"-e", "GIT_AUTHOR_NAME="+gitName, "-e", "GIT_AUTHOR_EMAIL="+gitEmail,
		"-e", "GIT_COMMITTER_NAME="+gitName, "-e", "GIT_COMMITTER_EMAIL="+gitEmail)
	for _, e := range hc.Env {
		create = append(create, "-e", e)
	}
	if s.RexInVM() {
		// The workload's env is every tab's: the guest has no TZ of its own,
		// and rex open from a tab must not reach the Mac.
		create = append(create, "-e", "TZ="+env.TZ, "-e", "REX_BROWSER=off",
			"--expose-socket", RexSocket+":"+RexSocketPath(env.Dir, s.Name))
	}
	for _, h := range dedupe(slices.Concat(hc.Egress, s.Egress, subs.egress)) {
		create = append(create, "--allow-host", h)
	}
	for _, port := range s.Ports {
		create = append(create, "-p", port.String())
	}
	create = append(create, "--mount-socket", s.SocketPath(env.Dir)+":/run/agentyard.sock")
	if s.UsesSSH(IsolationVM) {
		// The user's SSH keys, through the daemon's filter; the VM
		// reaches the SSH hosts directly (they're in --allow-host).
		create = append(create, "--mount-socket", s.SSHSocketPath(env.Dir)+":"+SSHGuestSocket)
		for _, e := range SSHEnv() {
			create = append(create, "-e", e)
		}
	}
	for i, c := range p.Credentials {
		p.Credentials[i].Warn = vmPathsWarning(c)
	}
	for _, c := range slices.Concat(p.Credentials, p.others) {
		file, bind := c.File, c.Binding+"="+c.Env+"@"+strings.Join(c.Hosts, ",")
		if c.Header != "" {
			file, bind = c.HeaderFile(), bind+":set-header="+c.Header
		}
		create = append(create, "--secret-file", c.Env+"="+file, "--credential", bind)
	}
	labels := map[string]string{LabelAgent: s.Name, LabelTemplate: hash, LabelCreate: argvHash(create)}
	keys := []string{LabelAgent, LabelTemplate, LabelCreate}
	if s.Worker() {
		labels[LabelTask], labels[LabelRole] = s.Task, RoleWorker
		keys = append(keys, LabelTask, LabelRole)
	}
	for _, k := range keys {
		create = append(create, "--label", k+"="+labels[k])
	}
	create = append(create, "--label", LabelHome+"="+HomeID(env.Dir))
	if s.RexInVM() {
		create = append(create, append([]string{"--"}, RexWorkload...)...) // last: the workload command
	}
	p.Instance = InstancePlan{
		Name:   vm,
		Labels: labels,
		Start:  Cmd{Argv: []string{"smolvm", "machine", "start", "--name", vm}},
		Recreate: []Cmd{
			{Argv: []string{"smolvm", "machine", "delete", "--name", vm, "-f"}},
			{Argv: create},
			{Argv: []string{"smolvm", "machine", "start", "--name", vm}},
		},
	}

	// 4. The harness config is rendered into the state dir from the host
	// (p.Render, written at spawn). 5. Rex: the agent window runs the
	// harness in the VM.
	cont := hc.Continues
	hargv := hc.Launch.Argv
	var vmVars []string // the VM's own variables, which its login shell keeps
	for i := 0; i+1 < len(create); i++ {
		if create[i] == "-e" {
			vmVars = append(vmVars, create[i+1])
		}
	}
	p.vars = vmVars
	hargv = s.startLaunch(s.sandboxLaunch(vmVars, nil, "", hargv), nil) // TERM and the like are kept anyway
	// rex: host runs it through smolvm exec; rex: vm as a plain child of the
	// in-VM Rex server, which runs it as agent (root's login shell).
	exec := VMExec(vm, env.TZ, "", hargv)
	if s.RexInVM() {
		exec = hargv
	}
	window := s.RexWindow()
	session := s.RexSession()
	p.Rex = RexPlan{
		Server:     rexServer(s, env),
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append([]string{"rex", "new", session, "--window", window, "--json", "--"}, exec...)},
		NewWindow:  Cmd{Argv: append([]string{"rex", "window", "new", "-s", session, window, "--json", "--"}, exec...)},
	}
	if s.Session == "resume" && !cont {
		p.Rex.Note = noContinueYet(hc.Launch, "the state dir holds no conversation")
	}
	return p, nil
}

// vmPathsWarning is what a VM's start warns about a credential limited
// to some paths on a host: smolvm's --credential swaps it in on every
// path of its hosts, so the VM could use it on other paths there too
// (the daemon's swap proxy, for the other isolations, refuses them).
func vmPathsWarning(c Credential) string {
	var hosts []string
	for _, h := range c.Hosts {
		if len(c.Paths[h]) > 0 {
			hosts = append(hosts, h+" (meant for "+strings.Join(c.Paths[h], ", ")+")")
		}
	}
	if len(hosts) == 0 {
		return ""
	}
	return "in a microVM, smolvm swaps " + c.Env + "'s secret in on every path of " + strings.Join(hosts, "; ") +
		": it can't limit it to those paths, so software in the VM could use it for other requests there; " +
		"for an agent you don't trust that far, use an api_key or login mode, or another isolation (whose swap proxy refuses the other paths)"
}

// argvHash is the first 12 hex digits of the SHA-256 of an argv, one
// NUL-terminated argument at a time.
func argvHash(argv []string) string {
	h := sha256.New()
	for _, a := range argv {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// guestMCPArgs runs agentyard's MCP server: with --role orchestrator
// for an orchestrator, which also gets the agentyard_* tools.
func guestMCPArgs(s *Spec) []string {
	if s.Kind == KindOrchestrator && s.Sub == "" {
		return []string{"guest", "mcp", "--role", "orchestrator"}
	}
	return []string{"guest", "mcp"}
}

func dedupe(list []string) []string {
	var out []string
	for _, s := range list {
		if !containsStr(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// ShellJoin quotes argv for a POSIX shell, leaving plain words bare.
func ShellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = harness.ShellQuote(a)
	}
	return strings.Join(out, " ")
}

// RexWorkload is a rex: vm instance's workload: the in-VM Rex server, which
// smolvm restarts on every machine start and stops with SIGTERM (a clean
// save).
var RexWorkload = []string{"rex", "server", "run", "--log-format", "text"}

// RexSocketPath is where the host reaches a rex: vm agent's Rex server:
// smolvm --expose-socket bridges the guest's socket to this file.
func RexSocketPath(dir, name string) string { return filepath.Join(dir, "rex", name+".sock") }

// RexServerAddr is the rex -S address of a rex: vm agent's server.
func RexServerAddr(dir, name string) string { return "unix://" + RexSocketPath(dir, name) }

func rexServer(s *Spec, env Env) string {
	if !s.RexInVM() {
		return ""
	}
	return RexServerAddr(env.Dir, s.Name)
}

// VMExec is the smolvm command line that runs argv in the agent's VM as
// agent, interactively (rex: host's agent window, agentyard shell and
// windows: entries). workdir "" keeps the instance's own (-w at create).
// No argv: a login shell.
func VMExec(vm, tz, workdir string, argv []string) []string {
	out := []string{SmolvmBin(), "machine", "exec", "-it", "-u", "agent"}
	if SmolvmStateDir != "" {
		out = append(out, "--state-dir", SmolvmStateDir)
	}
	if workdir != "" {
		out = append(out, "-w", workdir)
	}
	out = append(out, guestEnv("-e", tz)...)
	if len(argv) == 0 {
		out = append(out, "-e", ReportDir)
	}
	out = append(out, "--name", vm, "--")
	if len(argv) == 0 {
		return sandboxWindow(append(out, LoginShell...))
	}
	return sandboxWindow(append(out, argv...))
}

// smolvmBin is the smolvm an agent's Rex windows run (SetSmolvmBin).
var smolvmBin atomic.Pointer[string]

// SetSmolvmBin sets the smolvm an agent's Rex windows run: the daemon sets
// it to the one setup installed, at its start or when an agent's first
// start in a microVM installs it. A Rex server started before that, or not
// by the daemon (a systemd unit's, one from a plain shell), has no
// runtime/bin on its PATH.
func SetSmolvmBin(path string) { smolvmBin.Store(&path) }

// SmolvmBin is the smolvm an agent's Rex windows run: "smolvm" until the
// daemon sets one.
func SmolvmBin() string {
	if p := smolvmBin.Load(); p != nil {
		return *p
	}
	return "smolvm"
}

// SmolvmStateDir is the daemon's smolvm state folder when it isn't
// smolvm's default ($SMOLVM_DATA_DIR): its windows name it, because the
// Rex server that runs them has its own environment.
var SmolvmStateDir = os.Getenv("SMOLVM_DATA_DIR")

// ReportDir makes a sandbox's bash (the template makes agent with
// /bin/bash) say where it is at each prompt (OSC 7,
// as a Mac or Linux terminal shell does), so the tab can be reopened there
// after the sandbox stops (the broker's saved tabs).
const ReportDir = `PROMPT_COMMAND=printf '\033]7;file://%s%s\033\\' "${HOSTNAME:-}" "$PWD"`

// initPurpose says what a template's init.sh installs.
func initPurpose(s *Spec) string {
	return "toolchain install: base packages, spec init, MCP packages (" + s.Harness + " " + s.Toolchain.HarnessVersion + " is a layer)"
}

// Missing says what a build of t would make: the template itself (tpl),
// and the titles of the layers not filled yet.
func (t TemplatePlan) Missing() (tpl bool, layers []string) {
	fi, err := os.Stat(t.Path)
	tpl = err != nil || !fi.Mode().IsRegular() || fi.Size() == 0
	for _, l := range t.Layers {
		if fi, err := os.Stat(l.Path); err != nil || !fi.IsDir() {
			layers = append(layers, l.Title)
		}
	}
	return tpl, layers
}

// Titles are t's layers' titles.
func (t TemplatePlan) Titles() []string {
	out := make([]string, len(t.Layers))
	for i, l := range t.Layers {
		out[i] = l.Title
	}
	return out
}
