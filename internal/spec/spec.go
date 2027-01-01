// Package spec resolves an agent's full spec (PLAN.md §2.1) from its layers,
// computes its template hash and lays out the spawn plan.
//
// Precedence, highest first: the project's entry in mesh.yaml, the repo's
// .agentyard.yaml, mesh.yaml defaults:, then built-in defaults. Each key
// comes from the highest layer that sets it, except egress, ports, mcp and
// init, which union across the layers (lowest first) with the source of
// every entry kept; a mesh entry's egress_remove then takes hosts out.
// Peers, reads and auth come only from mesh.yaml.
package spec

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	toollayer "github.com/guptap504/agentyard/internal/layer"
)

// Kind is what sort of agent a spec describes.
type Kind string

const (
	KindProject      Kind = "project"
	KindOrchestrator Kind = "orchestrator"
	// KindScratch is an agent with no project folder that manages no others:
	// for a question, or an experiment.
	KindScratch Kind = "scratch"
	// KindWorker is an ephemeral project's per-task worker (worker.go): it
	// has no spec of its own, only the project's, made for one task.
	KindWorker Kind = "worker"
)

// Source names the layer a resolved value came from.
type Source string

const (
	FromMesh     Source = "mesh"     // the agent's entry in mesh.yaml
	FromRepo     Source = "repo"     // <project>/.agentyard.yaml
	FromDefaults Source = "defaults" // mesh.yaml defaults:
	FromBuiltin  Source = "built-in"
)

// Spec is an agent's resolved spec.
type Spec struct {
	Name string `json:"name"`
	// VMPrefix starts its VM's name: its home's (VMPrefix).
	VMPrefix string `json:"vm_prefix,omitempty"`
	Host     string `json:"host,omitempty"` // "" = local
	Kind     Kind   `json:"kind"`
	Path     string `json:"path,omitempty"`      // project folder; absolute when local
	SpecFile string `json:"spec_file,omitempty"` // the repo spec that was read, if any

	Harness string `json:"harness"`
	// Script is which of the harness's plugins it's run with
	// (harness.ScriptOf), which an agent that runs keeps when there's a newer
	// one ("": the one in use).
	Script       string             `json:"-"`
	Model        string             `json:"model,omitempty"`
	Description  string             `json:"description,omitempty"`
	Permissions  config.Permissions `json:"permissions"`
	Session      string             `json:"session"`
	Land         string             `json:"land,omitempty"`
	Instructions string             `json:"instructions,omitempty"`
	MCP          []NamedMCP         `json:"mcp"`
	Toolchain    Toolchain          `json:"toolchain"`
	Resources    Resources          `json:"resources"`
	Egress       []string           `json:"egress"`
	EgressRemove []string           `json:"egress_remove"` // from the mesh entry, already applied to Egress
	Ports        []config.Port      `json:"ports"`
	Reads        []string           `json:"reads"`
	// Mounts are the entry's folders of this machine, shared into the
	// sandbox (Path expanded; one that's missing is left out, with a
	// warning). An agent with no isolation has no sandbox: it reaches them
	// at their own paths.
	Mounts []config.Mount `json:"mounts"`
	// SSH is which of the user's SSH keys it may use, for which hosts,
	// through the daemon (off for workers and agents with no isolation,
	// which use the user's SSH directly). Its hosts join Egress.
	SSH       config.SSH      `json:"ssh"`
	Windows   []config.Window `json:"windows"`
	Rex       string          `json:"rex"`  // config.RexHost or config.RexVM: where the session lives
	Tabs      string          `json:"tabs"` // config.TabsVM or config.TabsHost: what a plain new tab runs (rex: host)
	Lifecycle string          `json:"lifecycle"`
	// Isolation is mesh.yaml's isolation: vm, gvisor or none; "" is the
	// best this machine has (Env.Isolation). A repo can't set it.
	Isolation string `json:"isolation,omitempty"`
	// Ephemeral is lifecycle: ephemeral's settings, defaults applied; nil
	// for any other lifecycle.
	Ephemeral *config.Ephemeral `json:"ephemeral,omitempty"`
	// Sub is a subagent's own name, and Main the spec of the agent it's in
	// (subagent.go); "" and nil otherwise. Subs are the agent's subagents, each
	// followed by its further instances (review, review#2), and Instances how
	// many a subagent has, if more than one.
	Sub  string  `json:"sub,omitempty"`
	Main *Spec   `json:"-"`
	Subs []*Spec `json:"-"`

	Instances int `json:"instances,omitempty"`
	// Task is the task a worker spec was made for (ForTask); "" otherwise.
	Task        string   `json:"task,omitempty"`
	IdleTimeout Duration `json:"idle_timeout"`
	// SubIdle is how long a subagent of it is idle before it's stopped (its
	// own IdleTimeout), and SubsUp how many of them messages have running at
	// once (0: as many as have work).
	SubIdle Duration `json:"subagent_idle_timeout"`
	SubsUp  int      `json:"max_running_subagents"`
	Check   string   `json:"check,omitempty"` // the command that says if the project works
	// ShellStart are the commands its shells, and the one its harness's
	// environment comes from, run first, as the user wrote them.
	ShellStart  string            `json:"shell_start,omitempty"`
	Inbound     string            `json:"inbound"`
	Approval    bool              `json:"approval_required"`
	Auth        Auth              `json:"auth"`
	Peers       []string          `json:"peers"`
	Coordinates []string          `json:"coordinates,omitempty"`
	Guardrails  config.Guardrails `json:"guardrails"`
	Sources     map[string]Source `json:"sources"`
	// EntrySources is the layer each entry of a unioned list came from:
	// "egress", "ports" and "init" align by index with those fields, "mcp"
	// with the sorted MCP slice.
	EntrySources map[string][]Source `json:"entry_sources"`
	Warnings     []string            `json:"warnings"`
	ReadPaths    map[string]string   `json:"-"` // read or coordinated project → its local folder
	// RepoErr is why the repo's .agentyard.yaml can't be used, in a spec made
	// without it (ResolveAll).
	RepoErr string `json:"-"`
	// Repo is the repo's .agentyard.yaml as read (nil: there is none). It
	// is what the user approves when they approve its settings (hold.go).
	Repo *config.Layer `json:"-"`
	// Held is what the repo spec asks for that this spec leaves out until
	// the user approves it (Hold), in short words: "egress +evil.example".
	Held []string `json:"held,omitempty"`
	// Hold is all of how the repo spec was held (nil: it wasn't).
	Hold *RepoHold `json:"-"`

	repoWarnings []string                  // what Repo's reading warned of
	authFor      func(harness string) Auth // how an agent of it signs in, as these layers say
}

// NamedMCP is one agent-level MCP server.
type NamedMCP struct {
	Name string `json:"name"`
	config.MCPServer
}

// Toolchain is the template part of the spec (§2.1).
type Toolchain struct {
	Image          string   `json:"image"`
	Init           []string `json:"init"`
	MCPPackages    []string `json:"mcp_packages"`
	HarnessVersion string   `json:"harness_version"`
	// Layers are the tool layers the spec lists (name@version), the harness
	// not included (see ToolLayers).
	Layers []string `json:"layers"`
	// RexVersion is the Rex server layered into the template for rex: vm:
	// the host's own version (`rex version`), so the app and both servers
	// match. "" under rex: host.
	RexVersion string `json:"rex_version,omitempty"`
	// NodeLayer is the node layer agentyard adds by itself (node@<the
	// pinned default>), and Node says why: an MCP server, the spec's or
	// the project's own, starts with npx (or npm, node) and neither a node
	// layer nor mcp_packages brings Node ("": none added). The repo's MCP
	// file is read at every resolve, so the agent follows it. Neither is a
	// template input: a layer is mounted at create.
	NodeLayer string `json:"node_layer,omitempty"`
	Node      string `json:"node,omitempty"`
}

// Resources are create-time settings of the instance (§2.1): changing them
// recreates the instance, never the template. 0 leaves smolvm's default
// (or the pack's).
type Resources struct {
	CPUs   int `json:"cpus,omitempty"`
	Memory int `json:"memory,omitempty"` // MiB
}

// Auth is how the agent's harness authenticates (§6).
type Auth struct {
	Mode   string            `json:"mode"`              // AuthReuse, AuthAPIKey or AuthLogin
	APIKey *config.SecretRef `json:"api_key,omitempty"` // for AuthAPIKey
	// Default: mesh.yaml names no mode for the harness, so its default
	// applies: reuse, unless the harness picks one (harness.Auth.Pick: say,
	// reuse when the host has a fresh login and login otherwise).
	Default bool `json:"default,omitempty"`
	// Forward: auth: forward asked for the login of the machine
	// you work on. It's reuse, through the same token file: the machine's
	// own login when it has one, else the forwarded one.
	Forward bool `json:"forward,omitempty"`
	// Machine, in a space (config.Space) on someone's machine: the agent's
	// settings name that machine's own login, which otherwise isn't looked
	// at. It's kept in files of its own (creds.OfMachine).
	Machine bool `json:"machine,omitempty"`
	// Endpoint is the harness's API endpoint mesh.yaml names, for a
	// harness that takes one ("": its own default or lookup).
	Endpoint string `json:"endpoint,omitempty"`
}

const (
	AuthReuse   = "reuse"            // reuse the host harness's login (the default)
	AuthAPIKey  = "api_key"          // an API key named in mesh.yaml
	AuthLogin   = "login"            // the harness's own login, made once in the agent's pane and kept in agent state
	AuthForward = config.AuthForward // the login of the machine you work on (never its refresh token)
)

// Duration marshals as "off" or a Go duration string.
type Duration time.Duration

func (d Duration) String() string {
	if d == 0 {
		return "off"
	}
	return time.Duration(d).String()
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// Address is the agent's mesh address: project#task for a worker, agent/sub
// for a subagent.
func (s *Spec) Address() string {
	if s.Task != "" {
		return WorkerAddress(s.Name, s.Task)
	}
	return config.Address{Name: s.Name, Host: s.Host, Sub: s.Sub}.String()
}

// Local reports whether the agent runs on this host.
func (s *Spec) Local() bool { return s.Host == "" }

// StateDir is the agent's persistent state dir on the host (§2.1), under
// the agentyard home dir. A worker's is its task's, inside the project's, and
// a subagent's is inside its main agent's.
func (s *Spec) StateDir(dir string) string {
	if s.Task != "" {
		return WorkerStateDir(dir, s.Name, s.Task)
	}
	if s.Sub != "" {
		return filepath.Join(dir, "state", s.Name, SubsDir, subDir(s.Sub))
	}
	return filepath.Join(dir, "state", s.Name)
}

// Workdir is the agent's working directory in the VM: /workspace for a
// project; for an agent without a folder, its home.
func (s *Spec) Workdir() string {
	if s.Folderless() {
		return FolderlessWorkdir
	}
	return "/workspace"
}

// Folderless reports whether the agent has no project folder: an
// orchestrator, or a scratch agent.
func (s *Spec) Folderless() bool { return s.Kind == KindOrchestrator || s.Kind == KindScratch }

// RexInVM reports whether the project's Rex session lives on a Rex server
// inside its VM (rex: vm, P8).
func (s *Spec) RexInVM() bool { return s.Rex == config.RexVM }

// RexSession is the Rex session the agent's window lives in: the project's
// own session, or `mesh` for agents without a folder (§2).
func (s *Spec) RexSession() string {
	if s.Folderless() {
		return config.OrchestratorSession
	}
	return s.Name
}

// RexWindow is the label of the agent's own window in it.
func (s *Spec) RexWindow() string {
	switch {
	case s.Sub != "":
		return s.Name + "/" + s.Sub
	case s.Folderless():
		return s.Name
	case s.Worker():
		return s.Task // one window per worker in the project's session
	}
	return "agent"
}

// DefaultRexVersion is the Rex a rex: vm template pins when the host's
// version can't be read.
const DefaultRexVersion = "1.0.1"

// NewestHarness reports whether s runs the version of its harness that
// agents use (HarnessVersion), not one of its own.
func (s *Spec) NewestHarness() bool { return s.Sources["harness_version"] == FromBuiltin }

func scriptOf(name string) string {
	a, _ := harness.Get(name)
	return harness.ScriptOf(a)
}

// HarnessVersion is the version agents use of a harness: the newest that
// passed its checks on this machine, else the built-in one. A spec can
// name its own with toolchain.harness_version.
func HarnessVersion(name string) (string, bool) {
	a, ok := harness.Get(name)
	if !ok || a.Info().Version == "" {
		return "", false
	}
	return harness.VersionOf(a), true
}

// Builtin is the bottom layer: agentyard's own defaults.
func Builtin() config.Layer {
	set := func(s string) config.Opt[string] { return config.Opt[string]{V: s, Set: true} }
	return config.Layer{
		Harness:             set(harness.DefaultName()),
		Permissions:         config.Opt[config.Permissions]{V: config.Permissions{Mode: config.PermSkip}, Set: true},
		Session:             set("resume"),
		Land:                set("current"),
		Image:               set("debian:trixie-slim"), // P5; the ghcr agent-base image isn't published yet
		Lifecycle:           set("on-demand"),
		IdleTimeout:         config.Opt[time.Duration]{Set: true},
		SubagentIdleTimeout: config.Opt[time.Duration]{V: SubIdle, Set: true},
		MaxRunningSubagents: config.Opt[int]{Set: true}, // no limit
		Inbound:             set("auto"),
		ApprovalRequired:    config.Opt[bool]{Set: true},
		Auth:                config.Opt[config.Auth]{V: config.Auth{}, Set: true},
		Rex:                 set(config.RexHost), // rex: vm becomes the default once Rex.app attaches to a VM's server
		Tabs:                set(config.TabsVM),
	}
}

type layer struct {
	src Source
	l   *config.Layer
}

// get returns the value of one key from the highest layer that sets it, and
// records where it came from.
func get[T any](s *Spec, layers []layer, key string, f func(*config.Layer) config.Opt[T]) T {
	for _, ly := range layers {
		if ly.l == nil {
			continue
		}
		if o := f(ly.l); o.Set {
			s.Sources[key] = ly.src
			return o.V
		}
	}
	var zero T
	return zero
}

// union joins one list key across the layers, lowest first, recording each
// entry's layer. Entries with the same id: a duplicate is dropped (the first
// keeps its source), unless replace is set, when the higher layer's entry
// takes its place. Sources[key] is the highest layer that sets the key.
func union[T any](s *Spec, layers []layer, key string, f func(*config.Layer) config.Opt[[]T], id func(T) string, replace bool) []T {
	out := []T{}
	var srcs []Source
	at := map[string]int{}
	for _, ly := range slices.Backward(layers) {

		if ly.l == nil {
			continue
		}
		o := f(ly.l)
		if !o.Set {
			continue
		}
		s.Sources[key] = ly.src
		for _, v := range o.V {
			k := id(v)
			if j, ok := at[k]; ok {
				if replace {
					out[j], srcs[j] = v, ly.src
				}
				continue
			}
			at[k] = len(out)
			out = append(out, v)
			srcs = append(srcs, ly.src)
		}
	}
	if srcs == nil {
		srcs = []Source{}
	}
	s.EntrySources[key] = srcs
	return out
}

func self(s string) string { return s }

// layerName keys a layer ref by its tool, so a nearer layer's go@… replaces
// a farther one's.
func layerName(ref string) string { n, _, _ := strings.Cut(ref, "@"); return strings.TrimSpace(n) }

// Resolve resolves the spec of the agent with this name or address. For a
// local project it reads the repo's .agentyard.yaml; a missing project
// folder is a warning, not an error, so `list` keeps working.
func Resolve(m *config.Mesh, nameOrAddr string) (*Spec, error) {
	return resolve(m, nameOrAddr, nil, true)
}

// resolveOnly is Resolve from mesh.yaml alone, the project's own
// .agentyard.yaml left unread.
func resolveOnly(m *config.Mesh, nameOrAddr string) (*Spec, error) {
	return resolve(m, nameOrAddr, nil, false)
}

// dropHostWindows takes out a repo spec's windows with host: true, which
// would run on this machine as the user, outside any sandbox: a repo
// (anyone's, or one its own agent wrote) can't ask for that, approved or
// not. Such a window goes in the project's mesh.yaml entry. It returns
// the warnings that say so.
func dropHostWindows(l *config.Layer) []string {
	if !l.Windows.Set {
		return nil
	}
	var warn []string
	l.Windows.V = slices.DeleteFunc(slices.Clone(l.Windows.V), func(w config.Window) bool {
		if w.Host {
			warn = append(warn, fmt.Sprintf("windows: %s has host: true, which only mesh.yaml may set (it would run on this machine, outside the sandbox): it's left out", w.Name))
		}
		return w.Host
	})
	return warn
}

// resolve is Resolve, with the repo spec held to what the user approved
// when hold is set (Hold).
func resolve(m *config.Mesh, nameOrAddr string, hold *held, useRepo bool) (*Spec, error) {
	a, err := config.ParseAddress(nameOrAddr)
	if err != nil {
		return nil, err
	}
	if a.Sub != "" {
		s, err := resolve(m, a.Main().String(), hold, useRepo)
		if err != nil {
			return nil, err
		}
		if x := s.Subagent(a.Sub); x != nil {
			return x, nil
		}
		return nil, m.NoAgent(nameOrAddr)
	}
	builtin := Builtin()
	s := &Spec{Name: a.Name, VMPrefix: VMPrefix(m.Dir, m.Home), Sources: map[string]Source{}, EntrySources: map[string][]Source{}, Warnings: []string{}, ReadPaths: map[string]string{}}
	var layers []layer
	switch p, o := m.ProjectAt(a), m.WithoutFolder(a.Name); {
	case p != nil:
		s.Kind, s.Host, s.Path = KindProject, p.Host, p.Path
		var repo *config.Layer
		if p.Host == "" {
			if hold != nil { // as it was read then
				repo, s.SpecFile, s.repoWarnings = hold.from.Repo, hold.from.SpecFile, hold.from.repoWarnings
				s.Warnings = append(s.Warnings, s.repoWarnings...)
			} else if fi, err := os.Stat(p.Path); err != nil || !fi.IsDir() {
				s.repoWarnings = []string{fmt.Sprintf("project folder %s is missing", config.AbbrevPath(p.Path, m.Home))}
				s.Warnings = append(s.Warnings, s.repoWarnings...)
			} else if !useRepo {
				s.SpecFile = config.AbbrevPath(filepath.Join(p.Path, config.SpecFileName), m.Home)
			} else if rs, err := config.LoadRepoSpec(p.Path, m.Home); err != nil {
				return nil, err
			} else if rs != nil {
				repo, s.SpecFile = &rs.Layer, rs.File
				s.repoWarnings = append(slices.Clone(rs.Warnings), dropHostWindows(repo)...)
				s.Warnings = append(s.Warnings, s.repoWarnings...)
			}
		}
		s.Repo = repo
		if hold != nil {
			h := HoldRepo(repo, hold.ok, &p.Overrides, []*config.Layer{&m.Defaults, &builtin}, hold.host)
			repo, s.Hold = h.Layer, &h
			for _, c := range Asks(h.Changes) {
				s.Held = append(s.Held, c.Short())
			}
		}
		layers = []layer{{FromMesh, &p.Overrides}, {FromRepo, repo}, {FromDefaults, &m.Defaults}, {FromBuiltin, &builtin}}
		s.Peers = m.PeersOf(s.Address())
	case o != nil && a.Host == "":
		if s.Kind = KindOrchestrator; o.Scratch {
			s.Kind = KindScratch
		}
		layers = []layer{{FromMesh, &o.Overrides}, {FromDefaults, &m.Defaults}, {FromBuiltin, &builtin}}
		s.Coordinates = o.Coordinates
		s.Peers = m.PeersOf(o.Name)
	default:
		// A project of that name is somewhere else: on another machine, on
		// several, or here when a machine was named.
		if where, write := m.Meant(a.Name); where != "" {
			return nil, fmt.Errorf("no agent %q: %s is %s, so write %s", nameOrAddr, a.Name, where, write)
		}
		return nil, m.NoAgent(nameOrAddr)
	}
	if s.Peers == nil {
		s.Peers = []string{}
	}

	s.Harness = get(s, layers, "harness", func(l *config.Layer) config.Opt[string] { return l.Harness })
	s.Script = scriptOf(s.Harness)
	s.Model = get(s, layers, "model", func(l *config.Layer) config.Opt[string] { return l.Model })
	s.Description = get(s, layers, "description", func(l *config.Layer) config.Opt[string] { return l.Description })
	s.Permissions = get(s, layers, "permissions", func(l *config.Layer) config.Opt[config.Permissions] { return l.Permissions })
	s.Session = get(s, layers, "session", func(l *config.Layer) config.Opt[string] { return l.Session })
	if s.Kind == KindProject {
		s.Land = get(s, layers, "land", func(l *config.Layer) config.Opt[string] { return l.Land })
	}
	s.Instructions = get(s, layers, "instructions", func(l *config.Layer) config.Opt[string] { return l.Instructions })
	s.MCP = union(s, layers, "mcp", func(l *config.Layer) config.Opt[[]NamedMCP] { return mcpList(l.MCP) },
		func(m NamedMCP) string { return m.Name }, true)
	sortMCP(s)

	s.Toolchain = Toolchain{
		Image:          get(s, layers, "image", func(l *config.Layer) config.Opt[string] { return l.Image }),
		Init:           union(s, layers, "init", func(l *config.Layer) config.Opt[[]string] { return l.Init }, self, false),
		MCPPackages:    orEmpty(get(s, layers, "mcp_packages", func(l *config.Layer) config.Opt[[]string] { return l.MCPPackages })),
		HarnessVersion: get(s, layers, "harness_version", func(l *config.Layer) config.Opt[string] { return l.HarnessVersion }),
		Layers:         union(s, layers, "layers", func(l *config.Layer) config.Opt[[]string] { return l.ToolLayers }, layerName, true),
	}
	s.Resources = Resources{
		CPUs:   get(s, layers, "cpus", func(l *config.Layer) config.Opt[int] { return l.CPUs }),
		Memory: get(s, layers, "memory", func(l *config.Layer) config.Opt[int] { return l.Memory }),
	}
	if v := s.Toolchain.HarnessVersion; v == "" || v == "latest" || v == "stable" { // the newest that works here
		if v, ok := HarnessVersion(s.Harness); ok {
			s.Toolchain.HarnessVersion = v
			s.Sources["harness_version"] = FromBuiltin
		} else {
			s.Toolchain.HarnessVersion = "latest"
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s's version isn't pinned (set toolchain.harness_version), so the template hash won't change when a new version ships", s.Harness))
		}
	}
	s.Egress = union(s, layers, "egress", func(l *config.Layer) config.Opt[[]string] { return l.Egress }, self, false)
	s.EgressRemove = orEmpty(get(s, layers, "egress_remove", func(l *config.Layer) config.Opt[[]string] { return l.EgressRemove }))
	s.removeEgress()
	s.Ports = union(s, layers, "ports", func(l *config.Layer) config.Opt[[]config.Port] { return l.Ports },
		func(p config.Port) string { return fmt.Sprint(p.Host) }, true)
	s.Reads = orEmpty(get(s, layers, "reads", func(l *config.Layer) config.Opt[[]string] { return l.Reads }))
	s.SSH = get(s, layers, "ssh", func(l *config.Layer) config.Opt[config.SSH] { return l.SSH })
	if s.SSH.Keys == nil {
		s.SSH.Keys = []string{}
	}
	if s.SSH.Hosts == nil {
		s.SSH.Hosts = []string{}
	}
	if s.SSH.On() {
		s.Egress = dedupe(append(s.Egress, s.SSH.Hosts...))
	}
	s.Mounts = []config.Mount{}
	for _, mt := range get(s, layers, "mounts", func(l *config.Layer) config.Opt[[]config.Mount] { return l.Mounts }) {
		p, err := config.ExpandPath(mt.Path, m.Home)
		if err != nil {
			s.Warnings = append(s.Warnings, fmt.Sprintf("the folder for %s isn't mounted: %v", mt.At, err))
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			// smolvm refuses a missing mount source: leave it out, so the
			// agent still starts (and is recreated once the folder exists).
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s isn't a folder on this machine, so it isn't mounted at %s", config.AbbrevPath(p, m.Home), mt.At))
			continue
		}
		mt.Path = p
		s.Mounts = append(s.Mounts, mt)
	}
	s.Windows = get(s, layers, "windows", func(l *config.Layer) config.Opt[[]config.Window] { return l.Windows })
	if s.Windows == nil {
		s.Windows = []config.Window{}
	}
	s.Rex = get(s, layers, "rex", func(l *config.Layer) config.Opt[string] { return l.Rex })
	s.Tabs = get(s, layers, "tabs", func(l *config.Layer) config.Opt[string] { return l.Tabs })
	s.Lifecycle = get(s, layers, "lifecycle", func(l *config.Layer) config.Opt[string] { return l.Lifecycle })
	s.Isolation = get(s, layers, "isolation", func(l *config.Layer) config.Opt[string] { return l.Isolation })
	if s.Isolation == config.IsolationNone && s.Sources["isolation"] == FromDefaults && (s.Kind == KindOrchestrator || s.Kind == KindScratch) {
		s.Isolation = "" // the machine's default is for those that can: these always have a sandbox
	}
	if s.Lifecycle == "ephemeral" {
		s.resolveEphemeral(layers)
	}
	if s.RexInVM() {
		s.Toolchain.RexVersion = HostRexVersion()
		s.Sources["rex_version"] = FromBuiltin
		if _, known := RexDebs[s.Toolchain.RexVersion]; !known {
			// None for a newer one: versions of Rex work together, and
			// rexcheck tries that before the host's is a newer one.
			s.Toolchain.RexVersion = DefaultRexVersion
		}
	}
	s.IdleTimeout = Duration(get(s, layers, "idle_timeout", func(l *config.Layer) config.Opt[time.Duration] { return l.IdleTimeout }))
	s.SubIdle = Duration(get(s, layers, "subagent_idle_timeout", func(l *config.Layer) config.Opt[time.Duration] { return l.SubagentIdleTimeout }))
	s.SubsUp = get(s, layers, "max_running_subagents", func(l *config.Layer) config.Opt[int] { return l.MaxRunningSubagents })
	s.Check = get(s, layers, "check", func(l *config.Layer) config.Opt[string] { return l.Check })
	s.ShellStart = get(s, layers, "shell_start", func(l *config.Layer) config.Opt[string] { return l.ShellStart })
	s.Inbound = get(s, layers, "inbound", func(l *config.Layer) config.Opt[string] { return l.Inbound })
	s.Approval = get(s, layers, "approval_required", func(l *config.Layer) config.Opt[bool] { return l.ApprovalRequired })
	auth := get(s, layers, "auth", func(l *config.Layer) config.Opt[config.Auth] { return l.Auth })
	// In a space the logins are those of the computer that dials it, and
	// the machine's own, its owner's, only where the settings say so.
	space := config.SpaceID(m.Dir) != ""
	s.authFor = func(name string) Auth {
		out := Auth{Mode: AuthReuse, Default: true, Forward: space && forwards(name)}
		if ha, ok := auth[name]; ok {
			switch {
			case ha.APIKey.Scheme != "":
				ref := ha.APIKey
				out = Auth{Mode: AuthAPIKey, APIKey: &ref}
			case ha.Mode == AuthForward && forwards(name):
				out = Auth{Mode: AuthReuse, Forward: true}
			case ha.Mode == AuthForward:
				s.Warnings = append(s.Warnings, "auth: "+name+": it has no login that's reused, so there's none to forward: its default applies")
			case ha.Mode != "":
				out = Auth{Mode: ha.Mode, Machine: space && ha.Mode == AuthReuse && forwards(name)}
			}
			out.Endpoint = ha.Endpoint
		}
		return out
	}
	s.Auth = s.authFor(s.Harness)
	s.resolveNode()
	if _, err := s.ToolLayers(); err != nil {
		s.Warnings = append(s.Warnings, err.Error()+", so the agent can't start")
	}
	s.Guardrails = m.Guardrails

	// Only reads are shared. An orchestrator's projects aren't: it asks
	// their agents, so it can coordinate any number of them (a microVM
	// shares at most MaxVMMounts folders).
	for _, name := range s.Reads {
		p := m.Project(name) // reads name this machine's projects
		if p == nil {
			continue
		}
		if fi, err := os.Stat(p.Path); err != nil || !fi.IsDir() {
			// smolvm refuses a missing mount source: leave it out, so the
			// agent still starts (and is recreated once the folder exists).
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s's folder %s is missing, so it isn't mounted read-only", name, config.AbbrevPath(p.Path, m.Home)))
			continue
		}
		s.ReadPaths[name] = p.Path
	}
	for _, srv := range s.MCP {
		if srv.URL == "" {
			continue
		}
		if u, err := url.Parse(srv.URL); err == nil && !containsStr(s.Egress, u.Hostname()) {
			s.Warnings = append(s.Warnings, fmt.Sprintf("MCP server %s needs %s, which isn't in egress", srv.Name, u.Hostname()))
		}
	}
	if a.Host == "" {
		for _, c := range m.SubagentsOf(a.Name) {
			s.Subs = append(s.Subs, s.forSubs(m, c)...)
		}
		if why := s.NoSubagents(); why != "" && len(s.Subs) > 0 {
			s.Warnings = append(s.Warnings, "its subagents can't start: "+why)
		}
	}
	return s, nil
}

// ResolveAnyway is Resolve, but for a project whose .agentyard.yaml can't be
// used: that's resolved without it, and says so (RepoErr). It's for showing
// the agent; its own start (Resolve) fails until the file is right, and
// nothing about what the file asks for, or what was approved of it, can be
// read from this.
func ResolveAnyway(m *config.Mesh, nameOrAddr string) (*Spec, error) {
	s, err := Resolve(m, nameOrAddr)
	if err != nil {
		if t, terr := resolveOnly(m, nameOrAddr); terr == nil && t.Kind == KindProject && t.Local() {
			t.RepoErr = err.Error()
			t.Warnings = append(t.Warnings, fmt.Sprintf("%s: its %s can't be used: %v", t.Name, config.SpecFileName, err))
			return t, nil
		}
	}
	return s, err
}

// ResolveAll resolves every agent in the mesh, in mesh order (projects,
// then those without a folder), each followed by its subagents, a project as ResolveAnyway: its agent can write its
// .agentyard.yaml, and mustn't stop the daemon or every other agent with it.
func ResolveAll(m *config.Mesh) ([]*Spec, error) {
	var out []*Spec
	for _, p := range m.Projects {
		s, err := ResolveAnyway(m, p.Address().String())
		if err != nil {
			return nil, err
		}
		out = append(append(out, s), s.Subs...)
	}
	for _, o := range m.Folderless {
		s, err := Resolve(m, o.Name)
		if err != nil {
			return nil, err
		}
		out = append(append(out, s), s.Subs...)
	}
	return out, nil
}

// mcpList turns a layer's MCP map into a list sorted by name, so the union
// is deterministic.
func mcpList(o config.Opt[map[string]config.MCPServer]) config.Opt[[]NamedMCP] {
	if !o.Set {
		return config.Opt[[]NamedMCP]{}
	}
	list := []NamedMCP{}
	for name, srv := range o.V {
		list = append(list, NamedMCP{Name: name, MCPServer: srv})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return config.Opt[[]NamedMCP]{V: list, Set: true}
}

// sortMCP sorts the unioned MCP servers by name, keeping their sources
// aligned.
func sortMCP(s *Spec) {
	srcs := s.EntrySources["mcp"]
	idx := make([]int, len(s.MCP))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return s.MCP[idx[a]].Name < s.MCP[idx[b]].Name })
	mcp, out := make([]NamedMCP, len(idx)), make([]Source, len(idx))
	for i, j := range idx {
		mcp[i], out[i] = s.MCP[j], srcs[j]
	}
	s.MCP, s.EntrySources["mcp"] = mcp, out
}

// removeEgress applies the mesh entry's egress_remove to the unioned egress.
func (s *Spec) removeEgress() {
	if len(s.EgressRemove) == 0 {
		return
	}
	srcs := s.EntrySources["egress"]
	var hosts []string
	var keep []Source
	for i, h := range s.Egress {
		if !containsStr(s.EgressRemove, h) {
			hosts, keep = append(hosts, h), append(keep, srcs[i])
		}
	}
	s.Egress, s.EntrySources["egress"] = orEmpty(hosts), keep
	if keep == nil {
		s.EntrySources["egress"] = []Source{}
	}
}

// notRemoved says which hosts of egress_remove a sandboxed agent can reach all
// the same, and why: it takes hosts out of egress, not those its harness
// (label) needs itself, nor those its SSH keys are for.
func (s *Spec) notRemoved(label string, needs []string) []string {
	var out []string
	for _, h := range s.EgressRemove {
		by := func(hosts []string) (string, bool) {
			for _, a := range hosts {
				if strings.EqualFold(a, h) {
					return "", true
				}
				if rest, ok := strings.CutPrefix(a, "*."); ok && strings.HasSuffix(strings.ToLower(h), "."+strings.ToLower(rest)) {
					return " (as " + a + ")", true
				}
			}
			return "", false
		}
		const still = "egress_remove has no effect on "
		if as, ok := by(needs); ok {
			out = append(out, still+h+as+": "+label+" itself needs it, so the agent can still reach it")
		} else if as, ok := by(s.SSH.Hosts); ok && s.SSH.On() {
			out = append(out, still+h+as+": ssh gives the agent your keys for it, so it can still reach it")
		} else if as, ok := by(s.Egress); ok {
			out = append(out, still+h+as+": egress still allows it")
		}
	}
	return out
}

func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func containsStr(list []string, s string) bool {
	return slices.Contains(list, s)
}

// ToolLayers are the agent's layers, in PATH order: the harness's, the
// spec's, then the node layer added for npx (After). A spec that lists the
// harness itself keeps harness_version's.
func (s *Spec) ToolLayers() ([]toollayer.Layer, error) {
	refs := []string{s.Harness + "@" + s.Toolchain.HarnessVersion}
	for _, r := range s.Toolchain.Layers {
		if layerName(r) == s.Harness {
			continue
		}
		refs = append(refs, r)
	}
	if s.Toolchain.NodeLayer != "" {
		refs = append(refs, s.Toolchain.NodeLayer)
	}
	ls, err := toollayer.Resolve(refs, toollayer.GuestArch())
	if err != nil {
		return nil, err
	}
	ls[0].Via = guestBin
	if s.Toolchain.NodeLayer != "" {
		ls[len(ls)-1].After = true // added for npx, not listed: the image's own node wins
	}
	return ls, nil
}
