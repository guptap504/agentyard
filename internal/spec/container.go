package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sort"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	toollayer "github.com/guptap504/agentyard/internal/layer"
)

// IsolationContainer is a dev container (isolation: devcontainer, P17):
// Docker or Podman, brought up by the devcontainer CLI from a
// devcontainer.json agentyard writes from the spec. The repo never has one.
const IsolationContainer = config.IsolationContainer

// ErrNoContainers: the spec asks for a dev container, and this machine
// can't run one.
var ErrNoContainers = errors.New("isolation: devcontainer can't run here")

// ContainerEnv is this machine's container engine, as a plan needs it.
type ContainerEnv struct {
	Engine   string // the docker or podman binary
	Podman   bool
	Rootless bool
	// Linux: the engine shares this machine's kernel, so file ids cross
	// the bind mounts as they are (on macOS the engine's VM maps them).
	Linux    bool
	UID, GID int // this user's, for a rootful Linux engine's layer fills
	// Shared: rootless Docker on Linux, whose container users are
	// subordinate uids here. The agent stays a normal user (AgentUID here),
	// and its writable folders are shared with it through ACLs
	// (internal/userns), its files given back when it stops.
	Shared   bool
	AgentUID int
	// Why says why dev containers can't run here; "" when they can.
	Why string
}

// SharedNote is what an agent under rootless Docker should know.
func SharedNote(uid int) string {
	return fmt.Sprintf("rootless Docker: the agent stays a normal user, uid %d on this machine. agentyard shares its project and state folders with that uid through ACLs, and gives its files back to you when it stops; until then, what it creates shows as owned by %d", uid, uid)
}

// SharedDir is a folder shared with the agent under rootless Docker.
type SharedDir struct {
	Path  string `json:"path"`
	Write bool   `json:"write"`
}

// Shared is share.json: what the driver shares with the agent's uid
// before a start, and gives back after it.
type Shared struct {
	UID  int         `json:"uid"`
	Dirs []SharedDir `json:"dirs"`
}

// Dev container constants. Under a dev container the agent has no network
// of its own (--network=none): a relay over `<engine> exec -i` carries
// its hooks (/run/agentyard.sock), its egress (an HTTPS proxy on its
// loopback, ContainerProxyPort, which the daemon's swap proxy serves
// with the agent's allowlist) and its ports.
const (
	ContainerProxyPort = 47391
	// ContainerTrust is where the swap proxy's CA and trust bundle are
	// mounted read-only (never its key).
	ContainerTrust = "/opt/agentyard-trust"
	// ContainerEnvFile is the file the harness's launch sources: the
	// credential placeholders, written by the daemon at every start.
	ContainerEnvFile = "/state/env"
	containerImage   = "agentyard-template:"
	fillPrefix       = "agentyard-fill-"
)

// ContainerImage is the image a template hash builds.
func ContainerImage(hash string) string { return containerImage + hash }

// ContainerDir is where an agent's devcontainer.json and relay.json live:
// in the agentyard home, out of the agent's reach (its state dir is
// mounted read-write, and a config the agent could edit would choose its
// next container's flags).
func ContainerDir(home, name string) string { return filepath.Join(home, "containers", name) }

// ContainerTrustDir holds the swap proxy's CA and bundle for containers.
func ContainerTrustDir(home string) string { return filepath.Join(home, "runtime", "trust") }

// ContainerPlan is what a dev container agent runs on (Plan.Container).
type ContainerPlan struct {
	Engine string `json:"engine"`
	Dir    string `json:"dir"`
	// Files are devcontainer.json and relay.json, written before a create.
	Files []RenderedFile `json:"files"`
	// EnvFile is the host path of ContainerEnvFile.
	EnvFile string   `json:"env_file"`
	Mounts  []string `json:"mounts"` // host:guest[:ro], for reports
	Relay   Relay    `json:"relay"`
	// Note is what this kind of sandbox doesn't do that a VM does.
	Note string `json:"note,omitempty"`
	// Shared: rootless Docker's sharing (nil: the engine maps the folder).
	Shared *Shared `json:"shared,omitempty"`
}

// Relay is relay.json: what the daemon's end of a container's relay
// connects (the driver reads it at each start).
type Relay struct {
	Container string        `json:"container"`
	Socket    string        `json:"socket"`               // the agent's socket on the host
	SSHSocket string        `json:"ssh_socket,omitempty"` // its SSH agent socket on the host, when it uses SSH keys
	Allow     []string      `json:"allow"`                // the egress allowlist
	Ports     []config.Port `json:"ports"`                // host:guest, on loopback
	ProxyPort int           `json:"proxy_port"`
}

// ContainerExec runs argv in the agent's container as agent,
// interactively (its Rex windows). No argv: a login shell.
func ContainerExec(engine, name, tz, workdir string, argv []string) []string {
	out := []string{engine, "exec", "-it", "-u", "agent"}
	if workdir != "" {
		out = append(out, "-w", workdir)
	}
	out = append(out, guestEnv("-e", tz)...)
	if len(argv) == 0 {
		out = append(out, "-e", "SHELL=/bin/bash", name)
		return append(out, LoginShell...)
	}
	return append(append(out, name), argv...)
}

// containerUnsupported says what a dev container can't do yet, "" if it
// can run s.
func containerUnsupported(s *Spec) string {
	switch {
	case s.Harness != "claude":
		return s.Harness + " runs only in a microVM so far; a dev container runs Claude Code"
	case s.RexInVM():
		return "rex: vm puts a Rex server in a VM; use rex: host"
	case s.Worker() || s.Lifecycle == "ephemeral":
		return "ephemeral workers (a fresh clone per task) need a microVM"
	}
	return ""
}

// PlanContainer lays out the spawn of an agent in a dev container.
func PlanContainer(s *Spec, env Env) (*Plan, error) {
	c := env.Container
	if c == nil || c.Engine == "" {
		return nil, fmt.Errorf("%w: no container engine", ErrNoContainers)
	}
	if why := containerUnsupported(s); why != "" {
		return nil, fmt.Errorf("isolation: devcontainer: %s", why)
	}
	hash := s.TemplateHash()
	image := ContainerImage(hash)
	state := s.StateDir(env.Dir)
	workdir := s.Workdir()
	guestDir := env.GuestDir
	if guestDir == "" {
		guestDir = filepath.Join(env.Dir, "guest")
	}
	dir := ContainerDir(env.Dir, s.Name)
	name := s.VMName()
	p := &Plan{Address: s.Address(), Isolation: IsolationContainer}

	// 1. Template: an image from the same init.sh as a VM template, so
	// the hash (and the tool layers) are shared.
	buildDir := filepath.Join(env.Dir, "templates", "build", hash+"-image")
	initSh, err := s.InitScript()
	if err != nil {
		return nil, err
	}
	p.Template = TemplatePlan{
		Hash: hash, Image: image,
		Path:     filepath.Join(env.Dir, "templates", hash+".image"),
		Inputs:   s.TemplateInputs(),
		BuildDir: buildDir,
		Files: []RenderedFile{
			{Path: filepath.Join(buildDir, "Dockerfile"), Purpose: "the template image: image, init", Content: s.dockerfile(hash)},
			{Path: filepath.Join(buildDir, "init.sh"), Purpose: initPurpose(s), Content: initSh},
		},
		Build: []Cmd{{Argv: []string{c.Engine, "build", "-t", image, "--label", LabelTemplate + "=" + hash, "--label", LabelHome + "=" + HomeID(env.Dir), buildDir}}},
	}
	tools, err := s.ToolLayers()
	if err != nil {
		return nil, err
	}
	p.Template.Layers = containerLayerPlans(env.Dir, image, c, tools)

	// 2. Credentials: the daemon's swap proxy swaps them in, as for an
	// agent without isolation; the container holds placeholders.
	sandboxCredentials(s, env, p, "a dev container")

	// 3. The container: devcontainer.json and relay.json.
	var mounts, shown []string
	bind := func(src, dst string, ro bool) error {
		if strings.ContainsAny(src+dst, ",\"") {
			return fmt.Errorf("isolation: devcontainer: can't mount %s: a dev container mount path can't hold a comma or a quote", src)
		}
		m := "source=" + src + ",target=" + dst + ",type=bind"
		s := src + ":" + dst
		if ro {
			m += ",readonly"
			s += ":ro"
		}
		mounts, shown = append(mounts, m), append(shown, s)
		return nil
	}
	ws := s.Path
	if s.Kind != KindProject {
		ws = filepath.Join(dir, "workspace") // an orchestrator has no folder of its own
	}
	if err := bind(ws, "/workspace", false); err != nil {
		return nil, err
	}
	binds := sandboxBinds(s, env, state, guestDir, tools)
	for _, b := range binds {
		if err := bind(b[0], b[1], b[2] == "ro"); err != nil {
			return nil, err
		}
	}

	cenv := sandboxEnv(s, env, tools, name)
	cenv["USER"] = "agent"
	if c.Shared {
		// The folders are this user's, which is root inside: git would
		// call them dubiously owned.
		cenv["GIT_CONFIG_COUNT"], cenv["GIT_CONFIG_KEY_0"], cenv["GIT_CONFIG_VALUE_0"] = "1", "safe.directory", "*"
	}

	relay := sandboxRelay(s, env, name)
	labels := map[string]string{LabelAgent: s.Name, LabelTemplate: hash}
	run := []string{"--name", name, "--hostname", name, "--network=none", "--cap-drop=ALL", "--security-opt", "no-new-privileges"}
	if s.Resources.CPUs > 0 {
		run = append(run, "--cpus", fmt.Sprint(s.Resources.CPUs))
	}
	if s.Resources.Memory > 0 {
		run = append(run, "--memory", fmt.Sprintf("%dm", s.Resources.Memory))
	}
	if c.Podman && c.Rootless {
		// This user is agent (1000) inside, so the project folder is
		// agent's on both sides.
		run = append(run, "--userns=keep-id:uid=1000,gid=1000")
	}
	dc := devcontainer{
		Name: "agentyard " + s.Address(), Image: image,
		WorkspaceFolder: workdir, WorkspaceMount: mounts[0], Mounts: mounts[1:],
		RemoteUser: "agent", ContainerUser: "agent",
		// On Linux, rootful Docker: agent takes this user's uid, so the
		// project folder stays this user's.
		UpdateRemoteUserUID: c.Linux && !c.Rootless && !c.Podman,
		OverrideCommand:     true, ShutdownAction: "none",
		ContainerEnv: cenv, RunArgs: run,
	}
	relayJSON, err := marshal(relay)
	if err != nil {
		return nil, err
	}
	// agentyard.create hashes everything the container is made with, so a
	// change to any of it recreates the container at the next start.
	pre, err := marshal(dc)
	if err != nil {
		return nil, err
	}
	labels[LabelCreate] = argvHash([]string{pre, relayJSON})
	for _, k := range []string{LabelAgent, LabelTemplate, LabelCreate} {
		dc.RunArgs = append(dc.RunArgs, "--label", k+"="+labels[k])
	}
	dc.RunArgs = append(dc.RunArgs, "--label", LabelHome+"="+HomeID(env.Dir))
	dcJSON, err := marshal(dc)
	if err != nil {
		return nil, err
	}
	cfgFile := filepath.Join(dir, "devcontainer.json")
	p.Container = &ContainerPlan{
		Engine: c.Engine, Dir: dir, EnvFile: filepath.Join(state, "env"), Mounts: shown, Relay: relay,
		Files: []RenderedFile{
			{Path: cfgFile, Purpose: "the dev container, from the spec: image, mounts, env, --network=none, labels", Content: dcJSON},
			{Path: filepath.Join(dir, "relay.json"), Purpose: "what the daemon's end of the relay connects: the agent socket, the egress allowlist, the ports", Content: relayJSON},
		},
	}
	if c.Shared {
		sh := &Shared{UID: c.AgentUID, Dirs: []SharedDir{{ws, true}, {state, true}}}
		for _, b := range binds {
			if b[0] != state {
				sh.Dirs = append(sh.Dirs, SharedDir{b[0], b[2] != "ro"})
			}
		}
		shJSON, err := marshal(sh)
		if err != nil {
			return nil, err
		}
		p.Container.Shared = sh
		p.Container.Note = SharedNote(c.AgentUID)
		p.Container.Files = append(p.Container.Files, RenderedFile{Path: filepath.Join(dir, "share.json"),
			Purpose: "the folders shared with the agent's uid through ACLs (rootless Docker), and given back when it stops", Content: shJSON})
	}
	create := []string{"devcontainer", "up", "--workspace-folder", ws, "--config", cfgFile,
		"--id-label", LabelAgent + "=" + s.Name, "--id-label", LabelHome + "=" + HomeID(env.Dir),
		"--docker-path", c.Engine, "--log-format", "json"}
	p.Instance = InstancePlan{
		Name: name, Labels: labels,
		Start: Cmd{Argv: []string{c.Engine, "start", name}},
		Recreate: []Cmd{
			{Argv: []string{c.Engine, "rm", "-f", name}},
			{Argv: create},
			{Argv: []string{c.Engine, "start", name}},
		},
	}

	// 4. Claude's config, as in a VM: the state dir is /state.
	if err := claudeRender(s, p, filepath.Join(state, "claude"), workdir); err != nil {
		return nil, err
	}

	// 5. Rex: the agent window runs Claude in the container, after the
	// placeholders file.
	sandboxRex(s, env, p, cenv, func(argv []string) []string { return ContainerExec(c.Engine, name, env.TZ, "", argv) })
	return p, nil
}

// devcontainer is the devcontainer.json agentyard writes (the spec's
// containers.dev schema, the keys agentyard sets).
type devcontainer struct {
	Name                string            `json:"name"`
	Image               string            `json:"image"`
	WorkspaceFolder     string            `json:"workspaceFolder"`
	WorkspaceMount      string            `json:"workspaceMount"`
	Mounts              []string          `json:"mounts"`
	RemoteUser          string            `json:"remoteUser"`
	ContainerUser       string            `json:"containerUser"`
	UpdateRemoteUserUID bool              `json:"updateRemoteUserUID"`
	OverrideCommand     bool              `json:"overrideCommand"`
	ShutdownAction      string            `json:"shutdownAction"`
	ContainerEnv        map[string]string `json:"containerEnv"`
	RunArgs             []string          `json:"runArgs"`
}

// dockerfile renders the template image's Dockerfile: the image, then
// init.sh, once, as root.
func (s *Spec) dockerfile(hash string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# agentyard template %s: toolchain only, no secrets, no logins.\n", hash)
	fmt.Fprintf(&b, "FROM %s\n", s.Toolchain.Image)
	baked := claudeEnv
	if s.HarnessLayered() {
		baked = nil
	}
	if len(baked) > 0 {
		env := append([]string(nil), baked...)
		sort.Strings(env)
		b.WriteString("ENV " + strings.Join(env, " ") + "\n")
	}
	b.WriteString("COPY init.sh /agentyard-build/init.sh\n")
	b.WriteString("RUN sh /agentyard-build/init.sh && rm -rf /agentyard-build\n")
	b.WriteString("WORKDIR /workspace\n")
	return b.String()
}

// containerLayerPlans plans the fills of ls in containers of image: the
// same recipes and folders as a VM's, so either kind of agent can use a
// layer the other filled.
func containerLayerPlans(home, image string, c *ContainerEnv, ls []toollayer.Layer) []LayerPlan {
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
		staging := filepath.Join(dir, ".fill-"+l.Key())
		script := toollayer.FillScript(l, "/out", needs)
		if c.Linux && !c.Rootless {
			// Root in a rootful engine's container is root here: give the
			// layer to this user, so agentyard clean can remove it.
			script += fmt.Sprintf("chown -R %d:%d /out\n", c.UID, c.GID)
		}
		run := []string{c.Engine, "run", "--rm", "--name", fillPrefix + strings.ReplaceAll(l.Key(), ".", "-"), "-u", "root", "-v", staging + ":/out"}
		if !l.Fixed {
			run = append(run, "-v", dir+":"+toollayer.Mount+":ro")
		}
		run = append(run, image, "sh", "-c", script)
		out = append(out, LayerPlan{Layer: l, Key: l.Key(), Path: filepath.Join(dir, l.Key()), Staging: staging, Cmds: []Cmd{{Argv: run}}})
	}
	return out
}

// ContainerConfig is a dev container agent's devcontainer.json as a plan
// wrote it, for `agentyard spec` and tests.
func (p *Plan) ContainerConfig() (map[string]any, error) {
	if p.Container == nil || len(p.Container.Files) == 0 {
		return nil, errors.New("not a dev container agent")
	}
	var m map[string]any
	return m, json.Unmarshal([]byte(p.Container.Files[0].Content), &m)
}

// sandboxCredentials sets a sandbox agent's credentials (a dev container
// or gVisor): the daemon's swap proxy swaps them in, as for an agent
// without isolation, and the sandbox holds placeholders.
func sandboxCredentials(s *Spec, env Env, p *Plan, what string) {
	p.AuthMode = s.Auth.Mode
	var cred Credential
	switch s.Auth.Mode {
	case AuthAPIKey:
		cred = Credential{Env: "ANTHROPIC_API_KEY", Prefix: "sk-ant-api03-", Hosts: []string{claudeAPIHost},
			Source: s.Auth.APIKey.String() + " (from mesh.yaml auth)",
			File:   filepath.Join(env.Dir, "secrets", s.Name+".anthropic-api-key")}
	default:
		if s.Auth.Mode == AuthLogin {
			p.AuthNote = "auth: login is only for agents without isolation so far, so in " + what + " the host login is reused (or set an api_key)"
		}
		p.AuthMode = AuthReuse
		cred = Credential{Env: "AGENTYARD_CLAUDE_TOKEN", Prefix: "sk-ant-oat01-", Hosts: []string{claudeAPIHost},
			Source: "the host's Claude Code login: access token only, never the refresh token; rewritten before it expires",
			File:   filepath.Join(env.Dir, "secrets", "claude-access-token")}
	}
	if s.Auth.Forward {
		p.AuthNote = "this machine's own Claude login, or when it has none, a short-lived access token forwarded by the machine you work on (forward_login there); never a refresh token"
	}
	cred.InVM = "a placeholder (the accessToken in .credentials.json, or ANTHROPIC_API_KEY); the daemon's swap proxy swaps in the secret on requests to " + claudeAPIHost
	p.Credentials = []Credential{cred}
}

// sandboxBinds are a sandbox agent's mounts after /workspace: host,
// guest, "ro" or "".
func sandboxBinds(s *Spec, env Env, state, guestDir string, tools []toollayer.Layer) [][3]string {
	binds := [][3]string{{state, "/state", ""}, {guestDir, GuestMount, "ro"}}
	for _, r := range s.Reads {
		if path, ok := s.ReadPaths[r]; ok {
			binds = append(binds, [3]string{path, "/peers/" + r, "ro"})
		}
	}
	for _, mt := range s.Mounts {
		ro := "ro"
		if mt.Writable {
			ro = ""
		}
		binds = append(binds, [3]string{mt.Path, mt.At, ro})
	}
	if len(tools) > 0 {
		binds = append(binds, [3]string{filepath.Join(env.Dir, toollayer.Dir), toollayer.Mount, "ro"})
	}
	return append(binds, [3]string{ContainerTrustDir(env.Dir), ContainerTrust, "ro"})
}

// sandboxEnv is a sandbox agent's environment: the layers' PATH and env,
// Claude's, git's identity, and the proxy and trust settings that send
// everything through the relay's egress.
func sandboxEnv(s *Spec, env Env, tools []toollayer.Layer, name string) map[string]string {
	cenv := map[string]string{}
	if len(tools) > 0 {
		var dirs []string
		for _, l := range tools {
			dirs = append(dirs, l.PathDirs()...)
			for _, e := range l.GuestEnv() {
				k, v, _ := strings.Cut(e, "=")
				cenv[k] = v
			}
		}
		cenv["PATH"] = strings.Join(dirs, ":") + ":" + toollayer.BasePath
		cenv["AGENTYARD_PATH"] = strings.Join(dirs, ":")
	}
	gitName := s.Address() + " (agentyard)"
	gitEmail := name + "@agentyard.invalid"
	maps.Copy(cenv, map[string]string{
		"CLAUDE_CONFIG_DIR": "/state/claude", "AGENTYARD_AGENT": s.Address(), "TZ": env.TZ,
		"GIT_AUTHOR_NAME": gitName, "GIT_AUTHOR_EMAIL": gitEmail, "GIT_COMMITTER_NAME": gitName, "GIT_COMMITTER_EMAIL": gitEmail,
	})
	for _, e := range claudeEnv {
		k, v, _ := strings.Cut(e, "=")
		cenv[k] = v
	}
	proxy := fmt.Sprintf("http://127.0.0.1:%d", ContainerProxyPort)
	bundle := ContainerTrust + "/bundle.pem"
	maps.Copy(cenv, map[string]string{
		"HTTPS_PROXY": proxy, "https_proxy": proxy, "NO_PROXY": "localhost,127.0.0.1", "no_proxy": "localhost,127.0.0.1",
		"NODE_USE_ENV_PROXY": "1", "NODE_EXTRA_CA_CERTS": ContainerTrust + "/ca.pem",
		"SSL_CERT_FILE": bundle, "REQUESTS_CA_BUNDLE": bundle, "CURL_CA_BUNDLE": bundle, "GIT_SSL_CAINFO": bundle, "CARGO_HTTP_CAINFO": bundle,
	})
	if s.UsesSSH(IsolationContainer) {
		for _, e := range SSHEnv() {
			k, v, _ := strings.Cut(e, "=")
			cenv[k] = v
		}
	}
	return cenv
}

// sandboxRelay is what the daemon's end of a sandbox's relay connects.
func sandboxRelay(s *Spec, env Env, name string) Relay {
	r := Relay{Container: name, Socket: s.SocketPath(env.Dir), Allow: dedupe(append([]string{claudeAPIHost}, s.Egress...)), Ports: s.Ports, ProxyPort: ContainerProxyPort}
	if s.UsesSSH(IsolationContainer) { // gVisor's too: neither is none
		r.SSHSocket = s.SSHSocketPath(env.Dir)
	}
	if r.Ports == nil {
		r.Ports = []config.Port{}
	}
	return r
}

// sandboxRex runs Claude in the sandbox (through exec), after the
// placeholders file.
func sandboxRex(s *Spec, env Env, p *Plan, cenv map[string]string, exec func([]string) []string) {
	cont := s.Session == "resume" && env.HasConversation
	var vars []string
	for k, v := range cenv {
		vars = append(vars, k+"="+v)
	}
	launch := sandboxLaunch(vars, ContainerEnvFile, claudeLaunch(s, cont))
	argv := exec(launch)
	session, window := s.RexSession(), "agent"
	if s.Kind == KindOrchestrator {
		window = s.Name
	}
	p.Rex = RexPlan{
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append([]string{"rex", "new", session, "--window", window, "--json", "--"}, argv...)},
		NewWindow:  Cmd{Argv: append([]string{"rex", "window", "new", "-s", session, window, "--json", "--"}, argv...)},
	}
	if s.Session == "resume" && !cont {
		p.Rex.Note = "no --continue yet: the state dir holds no conversation; it's added once one exists"
	}
}
