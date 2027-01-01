package config

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all" // every adapter
)

// Opt is a value that a config layer may or may not set, so that resolution
// can tell "set to empty" from "not set".
type Opt[T any] struct {
	V   T
	Set bool
}

func some[T any](v T) Opt[T] { return Opt[T]{V: v, Set: true} }

// Layer is one layer of agent settings: the built-in defaults, mesh.yaml
// `defaults:`, a repo's .agentyard.yaml, or a mesh.yaml project entry. The
// resolver (package spec) stacks layers; a key comes from the highest layer
// that sets it, except egress, ports, mcp and init, which union across
// layers (PLAN.md §8 "Spec rules").
type Layer struct {
	// agent (repo spec `agent:`)
	Harness      Opt[string]
	Model        Opt[string]
	Description  Opt[string]
	Permissions  Opt[Permissions]
	Session      Opt[string]
	Land         Opt[string]
	Instructions Opt[string]
	MCP          Opt[map[string]MCPServer]

	// toolchain (repo spec `toolchain:`): the template
	Image          Opt[string]
	Init           Opt[[]string]
	MCPPackages    Opt[[]string]
	HarnessVersion Opt[string]
	// ToolLayers are tool layers (name@version) mounted read-only from
	// <home>/layers instead of built into the template (P13, P14).
	ToolLayers Opt[[]string]

	// resources (repo spec `resources:`): create-time, not in the template
	CPUs   Opt[int]
	Memory Opt[int]

	// access (repo spec `access:`)
	Egress       Opt[[]string]
	EgressRemove Opt[[]string] // a mesh.yaml project or orchestrator entry only
	Ports        Opt[[]Port]
	Reads        Opt[[]string] // mesh.yaml only; see the field table
	Mounts       Opt[[]Mount]  // a mesh.yaml entry only: folders from this machine
	SSH          Opt[SSH]      // a mesh.yaml entry only: the user's SSH keys it may use
	Check        Opt[string]   // a mesh.yaml entry only: the command that says if the project works
	ShellStart   Opt[string]   // a mesh.yaml entry only: commands its shells and harness start with

	// repo spec `windows:`
	Windows Opt[[]Window]

	// Where the project's tabs run (§5 "Tabs run in the VM"): mesh.yaml only
	Rex  Opt[string] // RexHost or RexVM
	Tabs Opt[string] // TabsVM or TabsHost

	// personal policy: mesh.yaml only
	Lifecycle   Opt[string]
	Isolation   Opt[string]        // Isolations; unset: the best the machine has
	Ephemeral   Opt[Ephemeral]     // lifecycle: ephemeral's workers (P10)
	IdleTimeout Opt[time.Duration] // 0 = off
	// Its subagents: how long one is idle before it's stopped (0 = off), and
	// how many of them messages have running at once.
	SubagentIdleTimeout Opt[time.Duration]
	MaxRunningSubagents Opt[int]
	Inbound             Opt[string]
	ApprovalRequired    Opt[bool]
	Auth                Opt[Auth]
}

// Ephemeral configures lifecycle: ephemeral, a fresh worker VM per task
// (PLAN.md §2, P10). Zero values take the defaults.
type Ephemeral struct {
	// MaxParallel is how many of the project's workers may run at once;
	// more tasks queue (default DefaultMaxParallel).
	MaxParallel int `json:"max_parallel"`
	// Base is what each worker's branch starts from: "head" (the current
	// branch's HEAD, the default) or a ref.
	Base string `json:"base"`
	// KeepFailed keeps a failed or cancelled task's worker (VM, clone and
	// state) until agentyard discard removes it.
	KeepFailed bool `json:"keep_failed"`
}

// Ephemeral defaults.
const (
	DefaultMaxParallel = 4
	DefaultMaxWorkers  = 8 // per host, across projects (defaults.max_workers)
	BaseHead           = "head"
)

// Permissions is the agent's permission setting.
type Permissions struct {
	Mode  string   `json:"mode"`            // PermSkip, PermAuto, PermDefault or PermAllow
	Allow []string `json:"allow,omitempty"` // tool rules, for PermAllow
}

const (
	PermSkip    = "skip"    // no permission prompts (the default in a sandbox)
	PermAuto    = "auto"    // the harness decides what's worth asking about (the default with none)
	PermDefault = "default" // the harness asks for each tool use
	PermAllow   = "allow"   // like default, with these rules pre-approved
)

// MCPServer is an agent-level MCP server, on top of the repo's .mcp.json.
type MCPServer struct {
	Command []string          `json:"command,omitempty"`
	URL     string            `json:"url,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Port forwards a host port to a guest port.
type Port struct {
	Host  int `json:"host"`
	Guest int `json:"guest"`
}

func (p Port) String() string { return fmt.Sprintf("%d:%d", p.Host, p.Guest) }

// Mount shares a folder of the agent's machine into its sandbox (a
// mesh.yaml entry's mounts:): Path on the machine (as written, ~ allowed),
// At inside the sandbox, read-only unless Writable.
type Mount struct {
	Path     string `json:"path"`
	At       string `json:"at"`
	Writable bool   `json:"writable,omitempty"`
}

// SSH lets a sandboxed agent use some of the user's SSH keys, through
// agentyard (the keys never enter the sandbox): Keys by fingerprint
// (SHA256:…), for logins to Hosts only.
type SSH struct {
	Keys  []string `json:"keys"`
	Hosts []string `json:"hosts"`
}

// On reports whether it lets the agent use any key.
func (s SSH) On() bool { return len(s.Keys) > 0 }

// ReservedMountPaths are the sandbox paths agentyard mounts itself, or
// that a folder may not hide: At may not be one of them, or inside the
// agentyard ones (the first eight), or above any. spec checks they match
// its own mounts.
var ReservedMountPaths = slices.Concat(
	[]string{"/workspace", "/state", "/peers", "/out", "/opt/agentyard", "/opt/agentyard-trust", "/opt/layers"},
	[]string{"/agentyard-rex"},
	[]string{"/", "/bin", "/boot", "/dev", "/etc", "/home", "/home/agent", "/lib", "/lib64", "/opt", "/proc", "/root", "/run", "/sbin", "/sys", "/tmp", "/usr", "/var"})

// agentyardMounts is how many of ReservedMountPaths are agentyard's own.
const agentyardMounts = 8

// MountAtProblem says what's wrong with at as a mount's place in the
// sandbox ("" if nothing): it must be an absolute Linux path, and not
// one of ReservedMountPaths (nor inside agentyard's own, nor above one).
func MountAtProblem(at string) string {
	if !strings.HasPrefix(at, "/") {
		return "it must be an absolute path inside the sandbox, such as /data"
	}
	if strings.ContainsAny(at, "\\:\x00") || slices.Contains(strings.Split(at, "/"), "..") {
		return "it can't contain \\, : or .."
	}
	at = path.Clean(at)
	for i, r := range ReservedMountPaths {
		switch {
		case at == r:
			return r + " is the sandbox's own: choose a folder of its own, such as /data or " + path.Join("/home/agent", "data")
		case i < agentyardMounts && strings.HasPrefix(at, r+"/"):
			return "it's inside " + r + ", which agentyard mounts itself"
		case r != "/" && strings.HasPrefix(r, at+"/"):
			return "it would hide " + r
		}
	}
	return ""
}

// Window is a Rex window besides `agent`. An empty Command runs a shell.
type Window struct {
	Name    string   `json:"name"`
	Command []string `json:"command"` // empty: a login shell
	// Host runs it on the Mac, in the project folder, instead of in the
	// project's VM (`host: true`).
	Host bool `json:"host,omitempty"`
}

// Where a project's Rex session lives (rex:).
const (
	RexHost = "host" // on your own Rex server (the default); the daemon keeps its tabs in the VM
	RexVM   = "vm"   // on a Rex server inside the VM (P8): every tab is Linux by construction
)

// Where tabs a person opens in the session run, under rex: host (tabs:).
const (
	TabsVM   = "vm"   // a plain new tab or split is replaced with a VM shell (the default)
	TabsHost = "host" // left as Mac shells
)

// Auth is per-harness auth (§6). A harness with no entry reuses the host's
// login.
type Auth map[string]HarnessAuth

// HarnessAuth is one harness's auth: an explicit API key, or a mode (§6).
// Mode "" means the harness's default (reuse the host login, or for some
// reuse when a fresh host login exists, else login).
type HarnessAuth struct {
	APIKey SecretRef `json:"api_key"`
	Mode   string    `json:"mode,omitempty"` // AuthModes; api_key when APIKey is set
	// Endpoint is the harness's API endpoint, for a harness that takes
	// one (harness.Auth.Endpoint): e.g. a business plan's own.
	Endpoint string `json:"endpoint,omitempty"`
}

// AuthModes are the auth modes a harness entry may name (§6).
var AuthModes = []string{"api_key", "reuse", "login", AuthForward}

// AuthForward: the harness's login on the machine you work on (the one whose
// daemon links to this one), never its refresh token, when this machine has
// none of its own. reuse does the same; forward says it's meant.
const AuthForward = "forward"

// Isolation levels (isolation:). Unset is the best the machine has.
const (
	IsolationVM     = "vm"     // a smolvm microVM
	IsolationGVisor = "gvisor" // a rootless gVisor sandbox (P16)
	// IsolationContainer is a dev container: Docker or Podman, through a
	// devcontainer.json agentyard writes from the spec (P17).
	IsolationContainer = "devcontainer"
	IsolationNone      = "none" // on the host, as the user
)

// Isolations are the values isolation: may take.
var Isolations = []string{IsolationVM, IsolationGVisor, IsolationContainer, IsolationNone}

// SecretRef points at a secret on the host. agentyard reads it at spawn; the
// value never appears in config, command lines, templates or the VM.
type SecretRef struct {
	Scheme string `json:"scheme"` // keychain, env, file or machine
	Name   string `json:"name"`   // keychain service[/account], env var, file path, or machine
}

// RefMachine is the scheme of a key that's kept on the computer that dials
// this machine (machine:<its name>): that one's mesh.yaml has, in the
// agent's entry, where. It's read there and forwarded, as its logins are.
const RefMachine = "machine"

// OnMachine is the computer the secret is kept on ("": this one).
func (r SecretRef) OnMachine() string {
	if r.Scheme == RefMachine {
		return r.Name
	}
	return ""
}

func (r SecretRef) String() string { return r.Scheme + ":" + r.Name }

// Harnesses are the harnesses agentyard has an adapter for: the registry's,
// in its order. One the user doesn't have yet is got for the agent that names
// it.
func Harnesses() []string { return harness.Known() }

var (
	lifecycles = []string{"resident", "on-demand", "ephemeral"}
	inbounds   = []string{"auto", "ask", "queue"}
	sessions   = []string{"resume", "fresh"}
	lands      = []string{"current", "branch"}
	rexModes   = []string{RexHost, RexVM}
	tabModes   = []string{TabsVM, TabsHost}
)

// field is one settable agent key. Every key has one flat name, used in
// mesh.yaml (`defaults:` and project entries), and a section in the repo
// spec (`agent:`, `toolchain:`, `resources:`, `access:`, or top level for
// `windows`).
type field struct {
	key     string
	section string // repo spec section; meshOnly if a repo may not set it
	parse   func(d *decoder, n *yaml.Node, what string, l *Layer)
}

const (
	secAgent     = "agent"
	secToolchain = "toolchain"
	secResources = "resources"
	secAccess    = "access"
	secTop       = ""
	meshOnly     = "-" // mesh.yaml defaults or entries, never a repo
	entryOnly    = "+" // a mesh.yaml project or orchestrator entry only
)

var fields = []field{
	{"harness", secAgent, func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.str(n, w); ok {
			if !contains(Harnesses(), v) {
				d.errorf(n, "%s: %q is not a harness agentyard has an adapter for (%s)", w, v, strings.Join(Harnesses(), ", "))
			} else {
				l.Harness = some(v)
			}
		}
	}},
	{"model", secAgent, strField(func(l *Layer) *Opt[string] { return &l.Model })},
	{"description", secAgent, strField(func(l *Layer) *Opt[string] { return &l.Description })},
	{"permissions", secAgent, parsePermissions},
	{"session", secAgent, enumField(sessions, func(l *Layer) *Opt[string] { return &l.Session })},
	{"land", secAgent, enumField(lands, func(l *Layer) *Opt[string] { return &l.Land })},
	{"instructions", secAgent, strField(func(l *Layer) *Opt[string] { return &l.Instructions })},
	{"mcp", secAgent, parseMCP},

	{"image", secToolchain, strField(func(l *Layer) *Opt[string] { return &l.Image })},
	{"init", secToolchain, listField(func(l *Layer) *Opt[[]string] { return &l.Init })},
	{"mcp_packages", secToolchain, listField(func(l *Layer) *Opt[[]string] { return &l.MCPPackages })},
	{"harness_version", secToolchain, strField(func(l *Layer) *Opt[string] { return &l.HarnessVersion })},
	{"layers", secToolchain, listField(func(l *Layer) *Opt[[]string] { return &l.ToolLayers })},

	{"cpus", secResources, intField(1, func(l *Layer) *Opt[int] { return &l.CPUs })},
	{"memory", secResources, intField(256, func(l *Layer) *Opt[int] { return &l.Memory })},

	{"egress", secAccess, hostsField(func(l *Layer) *Opt[[]string] { return &l.Egress })},
	{"egress_remove", entryOnly, hostsField(func(l *Layer) *Opt[[]string] { return &l.EgressRemove })},
	{"ports", secAccess, parsePorts},
	{"reads", secAccess, parseReads},
	{"mounts", entryOnly, parseMounts},
	{"ssh", entryOnly, parseSSH},
	{"check", entryOnly, strField(func(l *Layer) *Opt[string] { return &l.Check })},
	{"shell_start", entryOnly, strField(func(l *Layer) *Opt[string] { return &l.ShellStart })},

	{"windows", secTop, parseWindows},

	{"lifecycle", meshOnly, func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.enum(n, w, lifecycles...); ok {
			l.Lifecycle = some(v)
		}
	}},
	{"ephemeral", meshOnly, parseEphemeral},
	{"isolation", meshOnly, enumField(Isolations, func(l *Layer) *Opt[string] { return &l.Isolation })},
	{"idle_timeout", meshOnly, idleField(func(l *Layer) *Opt[time.Duration] { return &l.IdleTimeout })},
	{"subagent_idle_timeout", meshOnly, idleField(func(l *Layer) *Opt[time.Duration] { return &l.SubagentIdleTimeout })},
	{"max_running_subagents", meshOnly, intField(1, func(l *Layer) *Opt[int] { return &l.MaxRunningSubagents })},
	{"inbound", meshOnly, enumField(inbounds, func(l *Layer) *Opt[string] { return &l.Inbound })},
	{"approval_required", meshOnly, func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.bool(n, w); ok {
			l.ApprovalRequired = some(v)
		}
	}},
	{"auth", meshOnly, parseAuth},
	{"rex", meshOnly, enumField(rexModes, func(l *Layer) *Opt[string] { return &l.Rex })},
	{"tabs", meshOnly, enumField(tabModes, func(l *Layer) *Opt[string] { return &l.Tabs })},
}

// RepoKeys are the keys a repo's .agentyard.yaml may set.
func RepoKeys() []string {
	var out []string
	for _, f := range fields {
		if f.section != meshOnly && f.section != entryOnly {
			out = append(out, f.key)
		}
	}
	return out
}

func fieldByKey(key string) *field {
	for i := range fields {
		if fields[i].key == key {
			return &fields[i]
		}
	}
	return nil
}

func strField(get func(*Layer) *Opt[string]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.str(n, w); ok {
			*get(l) = some(v)
		}
	}
}

func enumField(allowed []string, get func(*Layer) *Opt[string]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.enum(n, w, allowed...); ok {
			*get(l) = some(v)
		}
	}
}

func intField(min int, get func(*Layer) *Opt[int]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.int(n, w, min); ok {
			*get(l) = some(v)
		}
	}
}

func listField(get func(*Layer) *Opt[[]string]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		if v, ok := d.strList(n, w); ok {
			*get(l) = some(v)
		}
	}
}

// permissions: skip | auto | default | { allow: [rule, …] }
func parsePermissions(d *decoder, n *yaml.Node, w string, l *Layer) {
	n = resolve(n)
	if n.Kind == yaml.ScalarNode && !isNull(n) {
		switch n.Value {
		case PermSkip, PermAuto, PermDefault:
			l.Permissions = some(Permissions{Mode: n.Value})
		default:
			d.errorf(n, "%s: %q is not one of skip, auto, default, or a mapping {allow: [rules]}", w, n.Value)
		}
		return
	}
	var p Permissions
	ok := true
	d.mapping(n, w, func(key string, k, v *yaml.Node) {
		switch key {
		case "allow":
			rules, good := d.strList(v, w+".allow")
			if good && len(rules) == 0 {
				d.errorf(v, "%s.allow: needs at least one rule (or use permissions: default)", w)
				good = false
			}
			ok = ok && good
			p.Allow = rules
		default:
			d.unknownKey(k, w, []string{"allow"}, "")
			ok = false
		}
	})
	if isNull(n) || (ok && p.Allow == nil) {
		d.errorf(n, "%s: expected skip, auto, default, or {allow: [rules]}", w)
		return
	}
	if ok {
		p.Mode = PermAllow
		l.Permissions = some(p)
	}
}

// mcp: { name: { command: [argv…] } | { url: https://… }, … }
func parseMCP(d *decoder, n *yaml.Node, w string, l *Layer) {
	servers := map[string]MCPServer{}
	d.mapping(n, w, func(name string, k, v *yaml.Node) {
		what := w + "." + name
		if name == "agentyard" {
			d.errorf(k, "%s: the name agentyard is reserved for the mesh's own MCP server", what)
			return
		}
		var s MCPServer
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch key {
			case "command":
				if argv, ok := d.strList(vv, what+".command"); ok {
					if len(argv) == 0 {
						d.errorf(vv, "%s.command: must not be empty", what)
					}
					s.Command = argv
				}
			case "url":
				if u, ok := d.str(vv, what+".url"); ok {
					if pu, err := url.Parse(u); err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
						d.errorf(vv, "%s.url: %q is not an http(s) URL", what, u)
					}
					s.URL = u
				}
			case "env":
				s.Env = map[string]string{}
				d.mapping(vv, what+".env", func(ek string, _, ev *yaml.Node) {
					if val, ok := d.str(ev, what+".env."+ek); ok {
						s.Env[ek] = val
					}
				})
			default:
				d.unknownKey(kk, what, []string{"command", "url", "env"}, "")
			}
		})
		switch {
		case s.Command == nil && s.URL == "":
			d.errorf(v, "%s: needs command or url", what)
		case s.Command != nil && s.URL != "":
			d.errorf(v, "%s: has both command and url; pick one", what)
		}
		servers[name] = s
	})
	l.MCP = some(servers)
}

// egress, egress_remove: [host, …]. Hosts only: no schemes, paths or ports.
func hostsField(get func(*Layer) *Opt[[]string]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		hosts, ok := d.strList(n, w)
		if !ok {
			return
		}
		for i, h := range hosts {
			if !validHost(h) {
				d.errorf(resolve(n).Content[i], "%s[%d]: %q is not a host name (write github.com, not a URL)", w, i, h)
				ok = false
			}
		}
		if ok {
			*get(l) = some(hosts)
		}
	}
}

// ValidHost says whether h can be a host in egress and ssh.hosts.
func ValidHost(h string) bool { return validHost(h) }

func validHost(h string) bool {
	if h == "" || len(h) > 253 || h[0] == '-' || strings.ContainsFunc(h, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune(`/:@"'`+"`"+`\\,;|&<>(){}[]$!?#%=+^~`, r) || r > 0x7f && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	}) {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" {
			return false
		}
	}
	return true
}

// ports: ["8080:80", 3000, …]. A single number forwards the same port.
func parsePorts(d *decoder, n *yaml.Node, w string, l *Layer) {
	n = resolve(n)
	if isNull(n) {
		l.Ports = some([]Port{})
		return
	}
	if n.Kind != yaml.SequenceNode {
		d.errorf(n, "%s: expected a list, got %s", w, kindName(n))
		return
	}
	ports := []Port{}
	for i, item := range n.Content {
		what := fmt.Sprintf("%s[%d]", w, i)
		s, ok := d.str(item, what)
		if !ok {
			continue
		}
		hs, gs, pair := strings.Cut(s, ":")
		if !pair {
			gs = hs
		}
		h, err1 := strconv.Atoi(hs)
		g, err2 := strconv.Atoi(gs)
		if err1 != nil || err2 != nil || h < 1 || h > 65535 || g < 1 || g > 65535 {
			d.errorf(item, "%s: %q is not a port or host:guest pair (1–65535)", what, s)
			continue
		}
		ports = append(ports, Port{Host: h, Guest: g})
	}
	l.Ports = some(ports)
}

// reads: [project, …]. Cross-references are checked by the mesh loader.
func parseReads(d *decoder, n *yaml.Node, w string, l *Layer) {
	if v, ok := d.strList(n, w); ok {
		l.Reads = some(v)
	}
}

// mounts: [{ path: ~/data, at: /data, writable: true }, …]: folders of
// this machine, shared into the sandbox, read-only unless writable.
func parseMounts(d *decoder, n *yaml.Node, w string, l *Layer) {
	n = resolve(n)
	if isNull(n) {
		l.Mounts = some([]Mount{})
		return
	}
	if n.Kind != yaml.SequenceNode {
		d.errorf(n, "%s: expected a list of { path, at, writable }, got %s", w, kindName(n))
		return
	}
	mounts, ok := []Mount{}, true
	seen := map[string]bool{}
	for i, item := range n.Content {
		what := fmt.Sprintf("%s[%d]", w, i)
		m := Mount{}
		d.mapping(item, what, func(key string, k, v *yaml.Node) {
			switch key {
			case "path":
				if s, good := d.str(v, what+".path"); good && s != "" {
					m.Path = s
				} else {
					d.errorf(v, "%s.path: a folder on this machine, such as ~/data", what)
					ok = false
				}
			case "at":
				s, good := d.str(v, what+".at")
				if why := MountAtProblem(s); good && why != "" {
					d.errorf(v, "%s.at: %q: %s", what, s, why)
					ok = false
				} else if good {
					m.At = path.Clean(s)
				} else {
					ok = false
				}
			case "writable":
				if b, good := d.bool(v, what+".writable"); good {
					m.Writable = b
				} else {
					ok = false
				}
			default:
				d.unknownKey(k, what, []string{"path", "at", "writable"}, "")
				ok = false
			}
		})
		switch {
		case !ok:
		case m.Path == "" || m.At == "":
			d.errorf(item, "%s: needs both path (the folder on this machine) and at (where it appears in the sandbox)", what)
			ok = false
		case seen[m.At]:
			d.errorf(item, "%s: two folders are mounted at %s", what, m.At)
			ok = false
		default:
			seen[m.At] = true
			mounts = append(mounts, m)
		}
	}
	if ok {
		l.Mounts = some(mounts)
	}
}

// ssh: { keys: [SHA256:…], hosts: [github.com] }; null or {} is off.
func parseSSH(d *decoder, n *yaml.Node, w string, l *Layer) {
	if isNull(resolve(n)) {
		l.SSH = some(SSH{})
		return
	}
	s, ok := SSH{}, true
	d.mapping(n, w, func(key string, k, v *yaml.Node) {
		what := w + "." + key
		switch key {
		case "keys":
			keys, good := d.strList(v, what)
			for i, fp := range keys {
				if !strings.HasPrefix(fp, "SHA256:") || len(fp) < 20 || strings.ContainsAny(fp, " \t") {
					d.errorf(resolve(v).Content[i], "%s[%d]: %q is not a key fingerprint (SHA256:…, as ssh-add -l shows)", what, i, fp)
					good = false
				}
			}
			s.Keys, ok = keys, ok && good
		case "hosts":
			hosts, good := d.strList(v, what)
			for i, h := range hosts {
				if !validHost(h) {
					d.errorf(resolve(v).Content[i], "%s[%d]: %q is not a host name (write github.com, not a URL)", what, i, h)
					good = false
				}
			}
			s.Hosts, ok = hosts, ok && good
		default:
			d.unknownKey(k, w, []string{"keys", "hosts"}, "")
			ok = false
		}
	})
	if ok && len(s.Keys) > 0 && len(s.Hosts) == 0 {
		d.errorf(n, "%s: hosts: which servers it may log in to with them, such as [github.com]", w)
		ok = false
	}
	if ok {
		l.SSH = some(s)
	}
}

// windows: { name: [argv…] | {} | null | { host: true, cmd: [argv…] }, … }.
// {} or null runs a login shell. Every window runs in the project's VM
// unless it says host: true, which runs it on the Mac in the project
// folder.
func parseWindows(d *decoder, n *yaml.Node, w string, l *Layer) {
	wins := []Window{}
	d.mapping(n, w, func(name string, k, v *yaml.Node) {
		what := w + "." + name
		if name == "agent" {
			d.errorf(k, "%s: the window name agent is reserved for the agent itself", what)
			return
		}
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		win := Window{Name: name, Command: []string{}}
		v = resolve(v)
		switch {
		case isNull(v):
		case v.Kind == yaml.SequenceNode:
			if argv, ok := d.strList(v, what); ok {
				win.Command = argv
			}
		case v.Kind == yaml.MappingNode:
			good := true
			d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
				switch key {
				case "host":
					if b, ok := d.bool(vv, what+".host"); ok {
						win.Host = b
					} else {
						good = false
					}
				case "cmd", "command":
					if argv, ok := d.strList(vv, what+"."+key); ok {
						win.Command = argv
					} else {
						good = false
					}
				default:
					d.unknownKey(kk, what, []string{"host", "cmd"}, "")
					good = false
				}
			})
			if !good {
				return
			}
		default:
			d.errorf(v, "%s: expected a command list like [nvim, .], {} for a shell, or { host: true, cmd: [...] }", what)
			return
		}
		wins = append(wins, win)
	})
	l.Windows = some(wins)
}

// ephemeral: { max_parallel: N, base: head | <ref>, keep_failed: bool }
func parseEphemeral(d *decoder, n *yaml.Node, w string, l *Layer) {
	keys := []string{"max_parallel", "base", "keep_failed"}
	e := Ephemeral{}
	ok := true
	d.mapping(n, w, func(key string, k, v *yaml.Node) {
		what := w + "." + key
		switch key {
		case "max_parallel":
			if i, good := d.int(v, what, 1); good {
				e.MaxParallel = i
			} else {
				ok = false
			}
		case "base":
			s, good := d.str(v, what)
			switch {
			case !good:
				ok = false
			case s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\n~^:?*[\\") || strings.Contains(s, ".."):
				d.errorf(v, "%s: %q is not head or a git ref name", what, s)
				ok = false
			default:
				e.Base = s
			}
		case "keep_failed":
			if b, good := d.bool(v, what); good {
				e.KeepFailed = b
			} else {
				ok = false
			}
		default:
			d.unknownKey(k, w, keys, "")
			ok = false
		}
	})
	if ok {
		l.Ephemeral = some(e)
	}
}

// idleField is off | <duration> (e.g. 30m)
func idleField(get func(*Layer) *Opt[time.Duration]) func(*decoder, *yaml.Node, string, *Layer) {
	return func(d *decoder, n *yaml.Node, w string, l *Layer) {
		s, ok := d.str(n, w)
		if !ok {
			return
		}
		if s == "off" || s == "false" {
			*get(l) = some(time.Duration(0))
			return
		}
		dur, err := time.ParseDuration(s)
		if err != nil || dur <= 0 {
			d.errorf(n, "%s: %q is not off or a positive duration like 30m", w, s)
			return
		}
		*get(l) = some(dur)
	}
}

// auth: {} (each harness's default) | { <harness>: { api_key: <scheme>:<name> } | { mode: reuse|login } }
// (either may have an endpoint: beside it, for a harness that takes one)
func parseAuth(d *decoder, n *yaml.Node, w string, l *Layer) {
	auth := Auth{}
	d.mapping(n, w, func(h string, k, v *yaml.Node) {
		what := w + "." + h
		if !contains(Harnesses(), h) {
			d.unknownKey(k, w, Harnesses(), "")
			return
		}
		var ha HarnessAuth
		set := false
		var modeNode *yaml.Node
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch key {
			case "api_key":
				s, ok := d.str(vv, what+".api_key")
				if !ok {
					return
				}
				ref, err := parseSecretRef(s)
				if err != nil {
					d.errorf(vv, "%s.api_key: %v", what, err)
					return
				}
				ha.APIKey, set = ref, true
			case "mode":
				s, ok := d.str(vv, what+".mode")
				if !ok {
					return
				}
				if !contains(AuthModes, s) {
					d.errorf(vv, "%s.mode: %q is not one of %s", what, s, strings.Join(AuthModes, ", "))
					return
				}
				ha.Mode, modeNode, set = s, vv, true
			case "endpoint":
				s, ok := d.str(vv, what+".endpoint")
				if !ok {
					return
				}
				a, _ := harness.Get(h)
				switch check := a.Auth().Endpoint; {
				case check == nil:
					d.errorf(vv, "%s.endpoint: %s takes no endpoint", what, h)
				case check(s) != nil:
					d.errorf(vv, "%s.endpoint: %v", what, check(s))
				default:
					ha.Endpoint, set = s, true
				}
			default:
				d.unknownKey(kk, what, []string{"api_key", "mode", "endpoint"}, "")
			}
		})
		switch {
		case ha.Mode == "api_key" && ha.APIKey.Scheme == "":
			d.errorf(modeNode, "%s.mode: api_key needs api_key: keychain:<service> (or env:/file:) beside it", what)
		case ha.Mode != "" && ha.Mode != "api_key" && ha.APIKey.Scheme != "":
			d.errorf(modeNode, "%s.mode: %s and an api_key together: drop one (an api_key means mode api_key)", what, ha.Mode)
		case set:
			if ha.APIKey.Scheme != "" {
				ha.Mode = "api_key"
			}
			auth[h] = ha
		case isNull(v) || len(resolve(v).Content) == 0:
			d.errorf(v, "%s: expected {api_key: keychain:<service>} or {mode: reuse|login|forward}; leave the harness out for its default", what)
		}
	})
	l.Auth = some(auth)
}

// parseSecretRef parses keychain:<service[/account]>, env:<VAR> or
// file:<path>. A bare value is refused, so a key can't be pasted inline.
func parseSecretRef(s string) (SecretRef, error) {
	scheme, name, ok := strings.Cut(s, ":")
	if !ok || name == "" {
		return SecretRef{}, fmt.Errorf("%q is not a secret reference: write keychain:<service>, env:<VAR> or file:<path> (never the key itself)", redact(s))
	}
	switch scheme {
	case "keychain", "env", "file":
		return SecretRef{Scheme: scheme, Name: name}, nil
	case RefMachine:
		if err := ValidName(name); err != nil {
			return SecretRef{}, fmt.Errorf("machine: names the computer that dials this one and keeps the key: %w", err)
		}
		return SecretRef{Scheme: scheme, Name: name}, nil
	}
	return SecretRef{}, fmt.Errorf("unknown secret scheme %q: use keychain:, env: or file: (or machine:<name> for a key kept on the computer that dials this one)", scheme)
}

// redact keeps an accidentally pasted secret out of error messages.
func redact(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:4] + "…"
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ParseSecretRef is parseSecretRef for callers outside the parser.
func ParseSecretRef(s string) (SecretRef, error) { return parseSecretRef(s) }
