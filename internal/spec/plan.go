package spec

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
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
	// conversation (see HasConversation), so session: resume passes
	// --continue.
	HasConversation bool
	// HostLogin says whether the host has a fresh login of a harness
	// (agy's default auth); nil means the check SetHostLogin set.
	HostLogin func(harness string) bool
	// Isolation is the machine's sandbox: "" (smolvm), IsolationGVisor
	// (Linux without a usable hypervisor), or IsolationNone, when it has
	// none and agents run on the host, as the user (setup's SandboxNone;
	// PlanHost).
	Isolation string
	// HostExe is this agentyard binary, which an unisolated agent's hooks
	// and MCP server run (its guest commands, on the host).
	HostExe string
	// UserHome is the user's home directory, where an unisolated Claude
	// keeps its own conversations (~/.claude).
	UserHome string
	// OwnClaudeLogin: this account has a Claude login of its own, which an
	// unisolated Claude uses itself (the Keychain on macOS, ~/.claude on
	// Linux). Without one it gets the daemon's reused or forwarded login
	// through the swap proxy.
	OwnClaudeLogin bool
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
const EnvelopeArg = "<envelope>"

// HasConversation reports whether the state dir holds a conversation to
// continue: a Claude transcript for workdir
// (CLAUDE_CONFIG_DIR/projects/<workdir with / as ->/*.jsonl), or an agy
// conversation (HasAgyConversation).
func HasConversation(stateDir, workdir string) bool {
	dir := filepath.Join(stateDir, "claude", "projects", strings.ReplaceAll(workdir, "/", "-"))
	matches, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	return len(matches) > 0 || HasAgyConversation(stateDir)
}

// Plan is what spawning a stopped agent would run (§2.1 spawn sequence).
// Nothing in it is a secret: credentials appear only as references.
type Plan struct {
	Address     string         `json:"address"`
	Template    TemplatePlan   `json:"template"`
	Instance    InstancePlan   `json:"instance"`
	Render      []RenderedFile `json:"render"`
	Credentials []Credential   `json:"credentials"`
	// HostEnv is the file an unisolated agent's launch sources first (0600,
	// written at spawn): each credential's env var as its swap proxy
	// placeholder, the proxy settings, and HostUnset unset. "" = none.
	HostEnv   string   `json:"host_env,omitempty"`
	HostUnset []string `json:"host_unset,omitempty"`
	Rex       RexPlan  `json:"rex"`
	// AuthMode is the auth the harness gets (§6): AuthReuse, AuthAPIKey or
	// AuthLogin. It is the spec's, except that agy's default is picked
	// here (AgyAuth), and AuthNote then says why.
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

// layerPlans plans the fills of ls from the template at tpl.
func layerPlans(home, tpl string, ls []toollayer.Layer) []LayerPlan {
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
		vm := LayerVMName(l.Key())
		staging := filepath.Join(dir, ".fill-"+l.Key())
		create := []string{"smolvm", "machine", "create", "--name", vm, "--from", tpl, "-u", "root", "-v", staging + ":/out"}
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

// HomeID identifies a agentyard home dir: the first 12 hex digits of the
// SHA-256 of its path, symlinks resolved.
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
}

// SwapHosts are every host a credential may be swapped in for: the swap
// proxy's CA is constrained to them.
func SwapHosts() []string {
	return append([]string{claudeAPIHost, AgyAPIKeyHost}, AgyReuseHosts...)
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

// claudeHooks is every Claude Code 2.1.351 hook event that says something
// about state (P3 part 2). All of them call the guest relay.
var claudeHooks = []string{
	"SessionStart", "UserPromptSubmit", "UserPromptExpansion", "PreToolUse", "PermissionRequest",
	"PermissionDenied", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "Notification",
	"SubagentStart", "SubagentStop", "Stop", "StopFailure", "Interrupt", "PreCompact", "PostCompact",
	"Elicitation", "ElicitationResult", "TeammateIdle", "SessionEnd",
}

// claudeEnv keeps Claude to api.anthropic.com and off the host's personal
// connectors (P6).
var claudeEnv = []string{
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"DISABLE_AUTOUPDATER=1",
	"CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1",
	"ENABLE_CLAUDEAI_MCP_SERVERS=false",
}

const claudeAPIHost = "api.anthropic.com"

// PlanSpawn lays out the spawn sequence for a local agent with a harness
// adapter (only claude so far).
func PlanSpawn(s *Spec, env Env) (*Plan, error) {
	if !s.Local() {
		return nil, fmt.Errorf("%w: %s's daemon on %s plans its spawn", ErrRemote, s.Name, s.Host)
	}
	if s.Harness != "claude" && s.Harness != "agy" {
		return nil, fmt.Errorf("%w: %s", ErrNoAdapter, s.Harness)
	}
	switch iso, err := s.IsolationOn(env); {
	case err != nil:
		return nil, err
	case iso == IsolationNone:
		return PlanHost(s, env)
	case iso == IsolationContainer:
		return PlanContainer(s, env)
	case iso == IsolationGVisor:
		return PlanGVisor(s, env)
	}
	agy := s.Harness == "agy"
	hash := s.TemplateHash()
	vm := s.VMName()
	state := s.StateDir(env.Dir)
	cfg := filepath.Join(state, "claude")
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
	buildVM := "agentyard-build-" + hash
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
			{Argv: []string{"smolvm", "machine", "create", "--name", buildVM, "--smolfile", filepath.Join(buildDir, "Smolfile")}},
			{Argv: []string{"smolvm", "machine", "start", "--name", buildVM}},
			{Argv: []string{"smolvm", "machine", "stop", "--name", buildVM}},
			// Closed by default: a pack carries its build VM's egress policy
			// (P8), so an instance missing its egress flags gets no network
			// instead of the open internet. Every instance's --allow-host
			// replaces it.
			{Argv: []string{"smolvm", "machine", "update", "--name", buildVM, "--outbound-localhost-only"}},
			{Argv: []string{"smolvm", "pack", "create", "--from-vm", buildVM, "-o", strings.TrimSuffix(tplPath, ".smolmachine")}},
			{Argv: []string{"smolvm", "machine", "delete", "--name", buildVM, "-f"}},
		},
	}

	tools, err := s.ToolLayers()
	if err != nil {
		return nil, err
	}
	p.Template.Layers = layerPlans(env.Dir, tplPath, tools)

	// 2. Credentials (§6): reuse the host login unless mesh.yaml names a key.
	p.AuthMode = s.Auth.Mode
	if !agy && s.Auth.Mode == AuthLogin {
		// Claude's own login in a VM isn't built: the host login is reused.
		p.AuthMode = AuthReuse
		p.AuthNote = "auth: login is only for agents without isolation so far, so in a VM the host login is reused (or set an api_key)"
	}
	if s.Auth.Forward {
		p.AuthNote = "this machine's own Claude login, or when it has none, a short-lived access token forwarded by the machine you work on (forward_login there); never a refresh token"
	}
	if agy {
		p.AuthMode, p.AuthNote = AgyAuth(s, state, env.HostLogin)
		p.Credentials = agyCredential(s, env, p.AuthMode)
		if p.Credentials == nil {
			p.Credentials = []Credential{}
		}
	}
	var cred Credential
	if agy {
		// no claude credential
	} else if s.Auth.Mode == AuthAPIKey {
		cred = Credential{
			Env: "ANTHROPIC_API_KEY", Hosts: []string{claudeAPIHost},
			Source: s.Auth.APIKey.String() + " (from mesh.yaml auth)",
			File:   filepath.Join(env.Dir, "secrets", s.Name+".anthropic-api-key"),
			InVM:   "a placeholder; smolvm swaps in the key on requests to " + claudeAPIHost,
		}
	} else {
		cred = Credential{
			Env: "AGENTYARD_CLAUDE_TOKEN", Hosts: []string{claudeAPIHost},
			Source: "the host's Claude Code login (macOS Keychain): access token only, never the refresh token; rewritten before it expires",
			File:   filepath.Join(env.Dir, "secrets", "claude-access-token"),
			InVM:   "a placeholder (also the accessToken in .credentials.json); smolvm swaps in the token on requests to " + claudeAPIHost,
		}
	}
	if !agy {
		p.Credentials = []Credential{cred}
	}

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
		var dirs, lenv []string
		for _, l := range tools {
			dirs = append(dirs, l.PathDirs()...)
			lenv = append(lenv, l.GuestEnv()...)
		}
		create = append(create, "-v", filepath.Join(env.Dir, toollayer.Dir)+":"+toollayer.Mount+":ro",
			"-e", "PATH="+strings.Join(dirs, ":")+":"+toollayer.BasePath, "-e", "AGENTYARD_PATH="+strings.Join(dirs, ":"))
		for _, e := range lenv {
			create = append(create, "-e", e)
		}
	}
	if err := checkMounts(s, create); err != nil {
		return nil, err
	}
	gitName := s.Address() + " (agentyard)"
	gitEmail := vm + "@agentyard.invalid"
	harnessEnv := claudeEnv
	if agy {
		harnessEnv = append([]string{"AGENTYARD_HARNESS=agy"}, agyEnv...)
	} else {
		create = append(create, "-e", "CLAUDE_CONFIG_DIR=/state/claude")
	}
	create = append(create,
		"-e", "USER=agent", "-e", "AGENTYARD_AGENT="+s.Address(),
		"-e", "GIT_AUTHOR_NAME="+gitName, "-e", "GIT_AUTHOR_EMAIL="+gitEmail,
		"-e", "GIT_COMMITTER_NAME="+gitName, "-e", "GIT_COMMITTER_EMAIL="+gitEmail)
	for _, e := range harnessEnv {
		create = append(create, "-e", e)
	}
	if s.RexInVM() {
		// The workload's env is every tab's: the guest has no TZ of its own,
		// and rex open from a tab must not reach the Mac.
		create = append(create, "-e", "TZ="+env.TZ, "-e", "REX_BROWSER=off",
			"--expose-socket", RexSocket+":"+RexSocketPath(env.Dir, s.Name))
	}
	harnessHosts := []string{claudeAPIHost}
	if agy {
		harnessHosts = agyEgress(p.AuthMode)
	}
	for _, h := range dedupe(append(append([]string{}, harnessHosts...), s.Egress...)) {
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
	for _, c := range p.Credentials {
		name := credName(c.Env)
		if agy {
			name = agyCredName(c.Env)
		}
		create = append(create, "--secret-file", c.Env+"="+c.File, "--credential", name+"="+c.Env+"@"+strings.Join(c.Hosts, ","))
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

	// 4. Render the harness config into the state dir, from the host.
	if agy {
		if p.Render, err = agyRender(s, AgyConfigDir(state), p.AuthMode); err != nil {
			return nil, err
		}
	} else if err := claudeRender(s, p, cfg, workdir); err != nil {
		return nil, err
	}

	// 5. Rex: the agent window runs the harness in the VM.
	cont := s.Session == "resume" && env.HasConversation
	if agy {
		cont = cont && HasAgyConversation(state)
	}
	harness := claudeLaunch(s, cont)
	if agy {
		harness = agyLaunch(s, cont)
	}
	var vmVars []string // the VM's own variables, which its login shell keeps
	for i := 0; i+1 < len(create); i++ {
		if create[i] == "-e" {
			vmVars = append(vmVars, create[i+1])
		}
	}
	harness = sandboxLaunch(vmVars, "", harness) // TERM and the like are kept anyway
	// rex: host runs it through smolvm exec; rex: vm as a plain child of the
	// in-VM Rex server, which runs it as agent (root's login shell).
	exec := VMExec(vm, env.TZ, "", harness)
	if s.RexInVM() {
		exec = harness
	}
	window := "agent"
	switch {
	case s.Kind == KindOrchestrator:
		window = s.Name
	case s.Worker():
		window = s.Task // one window per worker in the project's session
	}
	session := s.RexSession()
	p.Rex = RexPlan{
		Server:     rexServer(s, env),
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append([]string{"rex", "new", session, "--window", window, "--json", "--"}, exec...)},
		NewWindow:  Cmd{Argv: append([]string{"rex", "window", "new", "-s", session, window, "--json", "--"}, exec...)},
	}
	if s.Session == "resume" && !cont {
		p.Rex.Note = "no --continue yet: the state dir holds no conversation; it's added once one exists"
	}
	return p, nil
}

// claudeRender lays out the Claude files in $CLAUDE_CONFIG_DIR.
func claudeRender(s *Spec, p *Plan, cfg, workdir string) error {
	settings, err := claudeSettings(s)
	if err != nil {
		return err
	}
	seed, err := claudeSeed(s, workdir)
	if err != nil {
		return err
	}
	p.Render = []RenderedFile{
		{Path: filepath.Join(cfg, "settings.json"), Purpose: "agentyard hooks (" + fmt.Sprint(len(claudeHooks)) + " events), permission mode " + permissionMode(s), Content: settings},
		{Path: filepath.Join(cfg, ".claude.json"), Purpose: "merged into the existing file: onboarding done, " + workdir + " trusted, MCP servers", Content: seed},
	}
	if s.Auth.Mode == AuthReuse || s.Auth.Mode == AuthLogin {
		p.Render = append(p.Render, RenderedFile{Path: filepath.Join(cfg, ".credentials.json"), Purpose: "subscription login with the placeholder as accessToken and no refresh token (re-rendered at every create)"})
	}
	if s.Instructions != "" {
		p.Render = append(p.Render, RenderedFile{Path: filepath.Join(cfg, "CLAUDE.md"), Purpose: "the spec's instructions (the repo's own CLAUDE.md is still read)", Content: s.Instructions})
	}
	return nil
}

// claudeLaunch is Claude's command line; the envelope is its last argument.
func claudeLaunch(s *Spec, cont bool) []string {
	claude := []string{"claude"}
	if s.Model != "" {
		claude = append(claude, "--model", s.Model)
	}
	claude = append(claude, "--permission-mode", permissionMode(s))
	if cont {
		claude = append(claude, "--continue")
	}
	return append(claude, EnvelopeArg)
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

// credName is the --credential binding's name: claude for the OAuth token,
// anthropic for an API key (P6).
func credName(env string) string {
	if env == "ANTHROPIC_API_KEY" {
		return "anthropic"
	}
	return "claude"
}

func permissionMode(s *Spec) string {
	if s.Permissions.Mode == config.PermSkip {
		return "bypassPermissions"
	}
	return "default"
}

// claudeSettings renders $CLAUDE_CONFIG_DIR/settings.json.
func claudeSettings(s *Spec) (string, error) {
	env := map[string]string{}
	for _, e := range claudeEnv {
		k, v, _ := strings.Cut(e, "=")
		env[k] = v
	}
	// env repeats the create flags, so a harness started some other way
	// (a shell in the VM) still stays on api.anthropic.com.
	return claudeSettingsWith(s, shellQuote(guestBinary), env)
}

// claudeSettingsWith renders the settings with hooks that run exe's guest
// hook, and env (nil: none).
func claudeSettingsWith(s *Spec, exe string, env map[string]string) (string, error) {
	hooks := map[string]any{}
	for _, ev := range claudeHooks {
		hooks[ev] = []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": exe + " guest hook " + ev, "timeout": 5,
		}}}}
	}
	perms := map[string]any{"defaultMode": permissionMode(s)}
	settings := map[string]any{"hooks": hooks, "permissions": perms}
	if env != nil {
		settings["env"] = env
	}
	switch s.Permissions.Mode {
	case config.PermSkip:
		// Otherwise a "Make auto mode your default?" dialog follows
		// SessionStart, and its default answer switches to auto (skeleton).
		perms["disableAutoMode"] = "disable"
		settings["disableAutoMode"] = "disable"
		// And without this the "Bypass Permissions mode" warning, whose
		// default answer is "No, exit", comes up before SessionStart.
		settings["skipDangerousModePermissionPrompt"] = true
	case config.PermAllow:
		perms["allow"] = s.Permissions.Allow
	}
	return marshal(settings)
}

// claudeSeed renders the keys agentyard owns in $CLAUDE_CONFIG_DIR/.claude.json.
func claudeSeed(s *Spec, workdir string) (string, error) {
	servers := claudeServers(s, guestBinary)
	seed := map[string]any{
		"hasCompletedOnboarding": true,
		"lastOnboardingVersion":  s.Toolchain.HarnessVersion,
		"theme":                  "dark",
		"projects":               map[string]any{workdir: map[string]any{"hasTrustDialogAccepted": true}},
		"mcpServers":             servers,
	}
	if s.Permissions.Mode == config.PermSkip {
		seed["bypassPermissionsModeAccepted"] = true
	}
	if s.Auth.Mode == AuthAPIKey {
		seed["customApiKeyResponses"] = map[string]any{"approved": []string{"<last 20 characters of the placeholder, filled in at create>"}}
	}
	return marshal(seed)
}

// guestMCPArgs runs agentyard's MCP server: with --role orchestrator
// for an orchestrator, which also gets the agentyard_* tools.
func guestMCPArgs(s *Spec) []string {
	if s.Kind == KindOrchestrator {
		return []string{"guest", "mcp", "--role", "orchestrator"}
	}
	return []string{"guest", "mcp"}
}

// claudeServers is the agent's MCP servers: agentyard's own (exe's guest
// mcp) and the spec's.
func claudeServers(s *Spec, exe string) map[string]any {
	servers := map[string]any{
		"agentyard": map[string]any{"type": "stdio", "command": exe, "args": guestMCPArgs(s)},
	}
	for _, m := range s.MCP {
		switch {
		case m.URL != "":
			servers[m.Name] = map[string]any{"type": "http", "url": m.URL}
		default:
			srv := map[string]any{"type": "stdio", "command": m.Command[0], "args": m.Command[1:]}
			if len(m.Env) > 0 {
				srv["env"] = m.Env
			}
			servers[m.Name] = srv
		}
	}
	return servers
}

func marshal(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n", err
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
		out[i] = shellQuote(a)
	}
	return strings.Join(out, " ")
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
	out := []string{SmolvmBin, "machine", "exec", "-it", "-u", "agent"}
	if SmolvmStateDir != "" {
		out = append(out, "--state-dir", SmolvmStateDir)
	}
	if workdir != "" {
		out = append(out, "-w", workdir)
	}
	out = append(out, guestEnv("-e", tz)...)
	if len(argv) == 0 {
		out = append(out, "-e", "SHELL=/bin/bash")
	}
	out = append(out, "--name", vm, "--")
	if len(argv) == 0 {
		return append(out, LoginShell...)
	}
	return append(out, argv...)
}

// SmolvmBin is the smolvm an agent's Rex windows run. The daemon sets it
// to the one setup installed: a Rex server it didn't start (a systemd
// unit's, one from a plain shell) has no runtime/bin on its PATH.
var SmolvmBin = "smolvm"

// SmolvmStateDir is the daemon's smolvm state folder when it isn't
// smolvm's default ($SMOLVM_DATA_DIR): its windows name it, because the
// Rex server that runs them has its own environment.
var SmolvmStateDir = os.Getenv("SMOLVM_DATA_DIR")

// LoginShell is the agent user's login shell (the template makes agent
// with /bin/bash).
var LoginShell = []string{"/bin/bash", "-l"}

// initPurpose says what a template's init.sh installs.
func initPurpose(s *Spec) string {
	if s.HarnessLayered() {
		return "toolchain install: base packages, spec init, MCP packages (" + s.Harness + " " + s.Toolchain.HarnessVersion + " is a layer)"
	}
	return "toolchain install: spec init, " + s.Harness + " " + s.Toolchain.HarnessVersion + ", MCP packages"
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
