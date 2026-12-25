// Package config parses and validates agentyard's two config files: the
// personal mesh config (~/.agentyard/mesh.yaml) and each project's checked-in
// agent spec (<project>/.agentyard.yaml). See PLAN.md §8.
//
// Errors point at file:line:col. Unknown keys are rejected. Peers and auth
// come only from mesh.yaml, never from a repo, so a cloned repo can't grant
// itself access.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/guptap504/agentyard/internal/projectfs"
)

// Mesh is a parsed, validated mesh.yaml.
type Mesh struct {
	File string // as shown in messages
	Home string // the user's home, which ~ expands to
	// Dir is the agentyard home the mesh.yaml is in ("" for one parsed
	// from text): its VMs' names start with VMPrefix of it.
	Dir     string
	Version int
	// Self is this host's name in the mesh: what the other hosts' mesh.yaml
	// call it under hosts:, and what this daemon says it is when it links
	// to them (§7). "" means SelfName's default, the short host name.
	Self       string
	Hosts      []Host
	Defaults   Layer
	Guardrails Guardrails
	// MaxWorkers caps the ephemeral workers running on this host at once,
	// across projects (defaults.max_workers; DefaultMaxWorkers).
	MaxWorkers int
	// ForwardPorts is whether this machine's daemon forwards an agent's
	// listening ports here by itself (defaults.forward_ports):
	// ForwardAuto ("" too) for ports already reachable on the agent's
	// machine, ForwardAsk for none until you forward one in the app.
	ForwardPorts  string
	Projects      []*Project      // in file order
	Orchestrators []*Orchestrator // in file order
	Peers         map[string][]string
	A2A           *A2A // the A2A HTTP endpoint (a2a.go); nil: off
	Warnings      []string
}

// Host is a remote host (§7). With a URL this daemon keeps a link to it
// over ssh; without one (devbox: {}) it only takes the links the host
// opens to it.
type Host struct {
	Name string
	URL  string // ssh://user@host[:port]; "" = accept its links, never dial
	// Agentyard is the agentyard command on the host ("" = agentyard, found
	// on its non-interactive login PATH). An absolute path is safer.
	Agentyard string
	// Home is the host's agentyard home ("" = its default, ~/.agentyard).
	Home string
	// SSHArgs are extra ssh arguments before the target (an identity, a
	// known_hosts file, -F): your ~/.ssh/config applies without them.
	SSHArgs []string
	// NoAutostart: the link doesn't start a daemon on the host when none
	// runs (use it when a systemd unit owns the daemon there).
	NoAutostart bool
	// ForwardLogin: agents on the host use this machine's logins, for the
	// harnesses it has none of its own of, never a refresh token
	// (forward_login: true).
	ForwardLogin bool
	// ID is the id of the computer that links in under this name (ID), so
	// that another of the same name isn't taken for it. "": any.
	ID string
	// As is the name the host knows this one by, where that isn't SelfName:
	// it knew another computer of that name.
	As   string
	Line int
}

// Dials reports whether this daemon keeps a link to the host itself.
func (h Host) Dials() bool { return h.URL != "" }

// Guardrails are per-trace limits (§4.2 Policy & guardrails).
type Guardrails struct {
	MaxHops          int `json:"max_hops"`
	MaxTasksPerTrace int `json:"max_tasks_per_trace"`
	MaxTurnsPerTask  int `json:"max_turns_per_task"`
}

// DefaultGuardrails apply where mesh.yaml doesn't set them.
var DefaultGuardrails = Guardrails{MaxHops: 6, MaxTasksPerTrace: 12, MaxTurnsPerTask: 25}

// Project is one registered project folder.
type Project struct {
	Name      string
	Host      string // "" = local
	Path      string // local: absolute, ~ expanded; remote: as written
	Overrides Layer  // the entry's other keys, which override the repo spec
	Line      int
}

// Address is the project's mesh address.
func (p *Project) Address() Address { return Address{Name: p.Name, Host: p.Host} }

// Orchestrator is an agent with no project of its own (§2).
type Orchestrator struct {
	Name        string
	Coordinates []string // addresses
	Overrides   Layer
	Line        int
}

// ReadMeshFile reads the mesh.yaml at path, unless it's a folder, a pipe or
// far too large to be one.
func ReadMeshFile(path string) ([]byte, error) { return projectfs.ReadSmallAt(path, 16<<20) }

// LoadMesh reads and validates a mesh.yaml. A missing file is an empty mesh.
func LoadMesh(path, home string) (*Mesh, error) {
	data, err := ReadMeshFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Mesh{File: AbbrevPath(path, home), Home: home, Dir: meshDir(path), Version: 1, Guardrails: DefaultGuardrails, MaxWorkers: DefaultMaxWorkers, Peers: map[string][]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseMeshAt(path, data, home)
}

// ParseMeshAt parses data, the text of the mesh.yaml at path: the mesh
// knows its agentyard home (Dir), which its VMs' names start with.
func ParseMeshAt(path string, data []byte, home string) (*Mesh, error) {
	m, err := ParseMesh(AbbrevPath(path, home), data, home)
	if m != nil {
		m.Dir = meshDir(path)
	}
	return m, err
}

func meshDir(path string) string {
	dir := filepath.Dir(path)
	if a, err := filepath.Abs(dir); err == nil {
		return a
	}
	return dir
}

// ParseMesh parses and validates the text of a mesh.yaml.
func ParseMesh(file string, data []byte, home string) (*Mesh, error) {
	root, err := parseDoc(file, data)
	if err != nil {
		return nil, err
	}
	m := &Mesh{File: file, Home: home, Version: 1, Guardrails: DefaultGuardrails, MaxWorkers: DefaultMaxWorkers, Peers: map[string][]string{}}
	d := &decoder{file: file}

	// Collect the top-level sections first, then parse them in dependency
	// order: hosts before projects, agents before peers.
	sections := map[string]*yaml.Node{}
	top := []string{"version", "self", "hosts", "defaults", "projects", "orchestrator", "peers", "a2a"}
	d.mapping(root, "mesh", func(key string, k, v *yaml.Node) {
		if !contains(top, key) {
			hint := ""
			if fieldByKey(key) != nil {
				hint = key + " goes under defaults: or a project's entry"
			}
			d.unknownKey(k, "mesh", top, hint)
			return
		}
		sections[key] = v
	})
	if v := sections["version"]; v != nil {
		if ver, ok := d.int(v, "version", 1); ok && ver != 1 {
			d.errorf(v, "version: %d is not supported (expected 1)", ver)
		}
	}
	m.parseHosts(d, sections["hosts"])
	m.parseSelf(d, sections["self"])
	m.parseDefaults(d, sections["defaults"])
	m.parseProjects(d, sections["projects"])
	m.parseOrchestrators(d, sections["orchestrator"])
	m.checkReads(d, sections["projects"])
	m.parsePeers(d, sections["peers"])
	m.parseA2A(d, sections["a2a"])
	for _, p := range m.Projects {
		if m.Host(p.Name) != nil {
			d.warnf(nil, "projects.%s has a machine's name (hosts.%s): addresses like %s@%s mix the two up, so rename one", p.Name, p.Name, p.Name, p.Name)
		}
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	m.Warnings = d.warns
	return m, nil
}

func (m *Mesh) parseHosts(d *decoder, n *yaml.Node) {
	keys := []string{"url", "agentyard", "home", "ssh_args", "autostart", "forward_login", "id", "as"}
	d.mapping(n, "hosts", func(name string, k, v *yaml.Node) {
		what := "hosts." + name
		if name == LocalHost {
			d.errorf(k, "%s: %q is reserved for this machine", what, name)
			return
		}
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		h := Host{Name: name, Line: k.Line}
		checkURL := func(v *yaml.Node, s string) {
			u, err := url.Parse(s)
			if err != nil || u.Scheme != "ssh" || u.Host == "" {
				d.errorf(v, "%s: %q is not an ssh:// URL like ssh://me@devbox", what, s)
				return
			}
			h.URL = s
		}
		if rv := resolve(v); rv != nil && rv.Kind == yaml.MappingNode {
			d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
				switch key {
				case "url":
					if s, ok := d.str(vv, what+".url"); ok {
						checkURL(vv, s)
					}
				case "agentyard":
					if s, ok := d.str(vv, what+".agentyard"); ok {
						h.Agentyard = s
					}
				case "home":
					if s, ok := d.str(vv, what+".home"); ok {
						h.Home = s
					}
				case "ssh_args":
					if list, ok := d.strList(vv, what+".ssh_args"); ok {
						h.SSHArgs = list
					}
				case "autostart":
					if b, ok := d.bool(vv, what+".autostart"); ok {
						h.NoAutostart = !b
					}
				case "forward_login":
					if b, ok := d.bool(vv, what+".forward_login"); ok {
						h.ForwardLogin = b
					}
				case "id":
					if s, ok := d.str(vv, what+".id"); ok {
						if h.ID = s; !ValidID(s) {
							d.errorf(vv, "%s.id: %q isn't an agentyard id", what, s)
						}
					}
				case "as":
					if s, ok := d.str(vv, what+".as"); ok {
						h.As = s
						if err := ValidName(s); err != nil {
							d.errorf(vv, "%s.as: %v", what, err)
						}
					}
				default:
					d.unknownKey(kk, what, keys, "")
				}
			})
		} else if !isNull(v) {
			s, ok := d.str(v, what)
			if !ok {
				return
			}
			checkURL(v, s)
		}
		for _, s := range []string{h.Agentyard, h.Home} {
			if IsWindowsPath(s) {
				// A Windows machine's: cmd.exe quotes it with double quotes.
				if strings.ContainsAny(s, "\"%\n") {
					d.errorf(v, "%s: %q can't hold double quotes, %% or newlines (it's part of the remote command line)", what, s)
				}
				continue
			}
			if strings.ContainsAny(s, "'\\\n") {
				d.errorf(v, "%s: %q can't hold quotes, backslashes or newlines (it's part of the remote command line)", what, s)
			}
		}
		m.Hosts = append(m.Hosts, h)
	})
}

// parseSelf reads self:, this host's name in the mesh.
func (m *Mesh) parseSelf(d *decoder, n *yaml.Node) {
	if n == nil || isNull(n) {
		return
	}
	s, ok := d.str(n, "self")
	if !ok {
		return
	}
	switch err := ValidName(s); {
	case err != nil:
		d.errorf(n, "self: %v", err)
	case s == LocalHost:
		d.errorf(n, "self: %q is reserved; name this host as the other hosts' mesh.yaml do", s)
	case m.Host(s) != nil:
		d.errorf(n, "self: %q is also under hosts:, so it would link to itself", s)
	default:
		m.Self = s
	}
}

// SelfName is this host's name in the mesh: self: from mesh.yaml, else the
// machine's short host name as a valid name ("mac" for mac.local).
func (m *Mesh) SelfName() string {
	if m.Self != "" {
		return m.Self
	}
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	if n := SanitizeName(h); n != "" && ValidName(n) == nil && n != LocalHost {
		return n
	}
	return "host"
}

// NameOn is what host knows this computer by.
func (m *Mesh) NameOn(host string) string {
	if h := m.Host(host); h != nil && h.As != "" {
		return h.As
	}
	return m.SelfName()
}

// Host returns the named host, or nil.
func (m *Mesh) Host(name string) *Host {
	for i := range m.Hosts {
		if m.Hosts[i].Name == name {
			return &m.Hosts[i]
		}
	}
	return nil
}

func (m *Mesh) parseDefaults(d *decoder, n *yaml.Node) {
	var allowed []string
	for _, f := range fields {
		if f.key != "description" && f.key != "reads" && f.section != entryOnly {
			allowed = append(allowed, f.key)
		}
	}
	allowed = append(allowed, "guardrails", "max_workers", "forward_ports")
	d.mapping(n, "defaults", func(key string, k, v *yaml.Node) {
		what := "defaults." + key
		switch {
		case key == "guardrails":
			m.parseGuardrails(d, v)
		case key == "max_workers":
			if i, ok := d.int(v, what, 1); ok {
				m.MaxWorkers = i
			}
		case key == "forward_ports":
			if s, ok := d.enum(v, what, ForwardAuto, ForwardAsk); ok {
				m.ForwardPorts = s
			}
		case contains(allowed, key):
			fieldByKey(key).parse(d, v, what, &m.Defaults)
		case key == "description" || key == "reads" || (fieldByKey(key) != nil && fieldByKey(key).section == entryOnly):
			d.unknownKey(k, "defaults", allowed, key+" is per project; set it in the project's entry")
		default:
			d.unknownKey(k, "defaults", allowed, "")
		}
	})
}

func (m *Mesh) parseGuardrails(d *decoder, n *yaml.Node) {
	keys := []string{"max_hops", "max_tasks_per_trace", "max_turns_per_task"}
	d.mapping(n, "defaults.guardrails", func(key string, k, v *yaml.Node) {
		what := "defaults.guardrails." + key
		var dst *int
		switch key {
		case "max_hops":
			dst = &m.Guardrails.MaxHops
		case "max_tasks_per_trace":
			dst = &m.Guardrails.MaxTasksPerTrace
		case "max_turns_per_task":
			dst = &m.Guardrails.MaxTurnsPerTask
		default:
			d.unknownKey(k, "defaults.guardrails", keys, "")
			return
		}
		if v, ok := d.int(v, what, 1); ok {
			*dst = v
		}
	})
}

func (m *Mesh) parseProjects(d *decoder, n *yaml.Node) {
	allowed := []string{"path", "host"}
	for _, f := range fields {
		allowed = append(allowed, f.key)
	}
	d.mapping(n, "projects", func(name string, k, v *yaml.Node) {
		what := "projects." + name
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		p := &Project{Name: name, Line: k.Line}
		var pathNode *yaml.Node
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch key {
			case "path":
				pathNode = vv
			case "host":
				if h, ok := d.str(vv, what+".host"); ok {
					if h == LocalHost {
						break // same as no host
					}
					if m.Host(h) == nil {
						d.errorf(vv, "%s.host: unknown host %q (define it under hosts:)", what, h)
						break
					}
					p.Host = h
				}
			default:
				if f := fieldByKey(key); f != nil {
					f.parse(d, vv, what+"."+key, &p.Overrides)
				} else {
					d.unknownKey(kk, what, allowed, "")
				}
			}
		})
		if pathNode == nil {
			if p.Host == "" {
				d.errorf(k, "%s: missing path", what)
			} // a remote project's folder is its own host's business
		} else if s, ok := d.str(pathNode, what+".path"); ok {
			if p.Host != "" {
				// The other machine's path, by its rules (Unix or Windows),
				// kept as written: ~ is the remote user's home.
				if err := CheckRemotePath(s); err != nil {
					d.errorf(pathNode, "%s.path: %v", what, err)
				} else {
					p.Path = s
				}
			} else if abs, err := ExpandPath(s, m.Home); err != nil {
				d.errorf(pathNode, "%s.path: %v", what, err)
			} else {
				p.Path = abs
			}
		}
		if m.agentNamed(name) {
			d.errorf(k, "%s: the name %q is already used by another agent", what, name)
			return
		}
		m.Projects = append(m.Projects, p)
	})
}

func (m *Mesh) parseOrchestrators(d *decoder, n *yaml.Node) {
	allowed := []string{"coordinates"}
	for _, f := range fields {
		if f.key != "reads" && f.key != "land" {
			allowed = append(allowed, f.key)
		}
	}
	d.mapping(n, "orchestrator", func(name string, k, v *yaml.Node) {
		what := "orchestrator." + name
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		o := &Orchestrator{Name: name, Line: k.Line}
		var coordNode *yaml.Node
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch {
			case key == "coordinates":
				coordNode = vv
			case key == "reads":
				d.unknownKey(kk, what, allowed, "an orchestrator reads the projects in its coordinates list (mounted read-only)")
			case key == "land":
				d.unknownKey(kk, what, allowed, "an orchestrator has no project of its own to land changes in")
			case fieldByKey(key) != nil:
				fieldByKey(key).parse(d, vv, what+"."+key, &o.Overrides)
			default:
				d.unknownKey(kk, what, allowed, "")
			}
		})
		if coordNode == nil {
			d.errorf(k, "%s: missing coordinates (the projects it coordinates)", what)
		} else if list, ok := d.strList(coordNode, what+".coordinates"); ok {
			if len(list) == 0 {
				d.errorf(coordNode, "%s.coordinates: must name at least one project", what)
			}
			for i, s := range list {
				item := resolve(coordNode).Content[i]
				a, err := m.lookupAddress(s)
				switch {
				case err != nil:
					d.errorf(item, "%s.coordinates[%d]: %v", what, i, err)
				case m.Project(a.Name) == nil:
					d.errorf(item, "%s.coordinates[%d]: %q is not a project", what, i, s)
				default:
					o.Coordinates = append(o.Coordinates, a.String())
				}
			}
		}
		if m.agentNamed(name) {
			d.errorf(k, "%s: the name %q is already used by another agent", what, name)
			return
		}
		m.Orchestrators = append(m.Orchestrators, o)
	})
}

// checkReads validates every project's reads list once all projects are
// known: each entry must be another local project.
func (m *Mesh) checkReads(d *decoder, n *yaml.Node) {
	d.mapping(n, "projects", func(name string, _, v *yaml.Node) {
		p := m.Project(name)
		if p == nil || !p.Overrides.Reads.Set {
			return
		}
		readsNode := mapValue(v, "reads")
		for i, r := range p.Overrides.Reads.V {
			item := resolve(readsNode).Content[i]
			what := fmt.Sprintf("projects.%s.reads[%d]", name, i)
			a, err := m.lookupAddress(r)
			switch {
			case err != nil:
				d.errorf(item, "%s: %v", what, err)
			case m.Project(a.Name) == nil:
				d.errorf(item, "%s: %q is not a project", what, r)
			case a.Name == name:
				d.errorf(item, "%s: a project can't read itself (it's already /workspace)", what)
			case a.Host != "" || p.Host != "":
				d.errorf(item, "%s: read-only mounts work only between projects on the same host", what)
			}
		}
	})
}

func (m *Mesh) parsePeers(d *decoder, n *yaml.Node) {
	d.mapping(n, "peers", func(from string, k, v *yaml.Node) {
		what := "peers." + from
		a, err := m.lookupAddress(from)
		if err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		if m.Orchestrator(a.Name) != nil {
			d.errorf(k, "%s: an orchestrator's peers are its coordinates list; don't list it here", what)
			return
		}
		list, ok := d.strList(v, what)
		if !ok {
			return
		}
		var out []string
		for i, to := range list {
			item := resolve(v).Content[i]
			b, err := m.lookupAddress(to)
			switch {
			case err != nil:
				d.errorf(item, "%s[%d]: %v", what, i, err)
			case b == a:
				d.errorf(item, "%s[%d]: an agent can't be its own peer", what, i)
			case contains(out, b.String()):
				d.errorf(item, "%s[%d]: %q is listed twice", what, i, to)
			default:
				out = append(out, b.String())
			}
		}
		m.Peers[a.String()] = out
	})
}

// lookupAddress parses an address and checks that it names an agent in this
// mesh, written with the right host.
func (m *Mesh) lookupAddress(s string) (Address, error) {
	a, err := ParseAddress(s)
	if err != nil {
		return Address{}, err
	}
	if p := m.Project(a.Name); p != nil {
		switch {
		case p.Host == a.Host:
			return a, nil
		case p.Host == "":
			return Address{}, fmt.Errorf("%q is a local project: write %s", s, p.Name)
		default:
			return Address{}, fmt.Errorf("%q: %s is on host %s: write %s@%s", s, p.Name, p.Host, p.Name, p.Host)
		}
	}
	if o := m.Orchestrator(a.Name); o != nil && a.Host == "" {
		return a, nil
	}
	return Address{}, fmt.Errorf("unknown agent %q", s)
}

func (m *Mesh) agentNamed(name string) bool {
	return m.Project(name) != nil || m.Orchestrator(name) != nil
}

// Project returns the named project, or nil.
func (m *Mesh) Project(name string) *Project {
	for _, p := range m.Projects {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// Orchestrator returns the named orchestrator, or nil.
func (m *Mesh) Orchestrator(name string) *Orchestrator {
	for _, o := range m.Orchestrators {
		if o.Name == name {
			return o
		}
	}
	return nil
}

// Names lists every agent's name, sorted.
func (m *Mesh) Names() []string {
	var out []string
	for _, p := range m.Projects {
		out = append(out, p.Name)
	}
	for _, o := range m.Orchestrators {
		out = append(out, o.Name)
	}
	sort.Strings(out)
	return out
}

// PeersOf is who the agent at addr may message: its peers entry, or for an
// orchestrator, its coordinates.
func (m *Mesh) PeersOf(addr string) []string {
	if o := m.Orchestrator(addr); o != nil {
		return o.Coordinates
	}
	return m.Peers[addr]
}

// mapValue returns the value node for key in a mapping node, or nil.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	n = resolve(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// IsWindowsPath reports whether p is a Windows path (C:\…): another
// machine's, in hosts: (agentyard, home).
func IsWindowsPath(p string) bool {
	return len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') && ('a' <= p[0]|0x20 && p[0]|0x20 <= 'z')
}

// defaults.forward_ports values.
const (
	// ForwardAuto: a port an agent's programs listen on that its own
	// machine can already reach (an unisolated agent's, or a sandbox's
	// that its ports setting publishes) is forwarded here when the agent
	// runs on another machine, as VS Code does. A port only inside a
	// sandbox is never forwarded by itself: that opens a way in that
	// isn't in the agent's settings, so it's your click.
	ForwardAuto = "auto"
	// ForwardAsk: nothing is forwarded until you forward it.
	ForwardAsk = "ask"
)

// AutoForward says whether forward_ports is auto (the default).
func (m *Mesh) AutoForward() bool { return m == nil || m.ForwardPorts != ForwardAsk }

// SetForwardPorts writes defaults.forward_ports (ForwardAuto or
// ForwardAsk) into the mesh file.
func SetForwardPorts(path, home, mode string) error {
	if mode != ForwardAuto && mode != ForwardAsk {
		return fmt.Errorf("forward_ports: %q is not one of %s, %s", mode, ForwardAuto, ForwardAsk)
	}
	return editMesh(path, home, func(_ *Mesh, root *yaml.Node) error {
		var defs *yaml.Node
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "defaults" {
				defs = resolve(root.Content[i+1])
			}
		}
		if defs == nil || defs.Kind != yaml.MappingNode {
			defs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(root, "defaults", defs)
		}
		setMapValue(defs, "forward_ports", scalar(mode))
		return nil
	})
}
