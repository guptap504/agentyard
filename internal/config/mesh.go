// Package config parses and validates smolmesh's two config files: the
// personal mesh config (~/.smolmesh/mesh.yaml) and each project's checked-in
// agent spec (<project>/.smolmesh.yaml). See PLAN.md §8.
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
	"sort"

	"go.yaml.in/yaml/v3"
)

// Mesh is a parsed, validated mesh.yaml.
type Mesh struct {
	File          string // as shown in messages
	Home          string // the user's home, which ~ expands to
	Version       int
	Hosts         []Host
	Defaults      Layer
	Guardrails    Guardrails
	Projects      []*Project      // in file order
	Orchestrators []*Orchestrator // in file order
	Peers         map[string][]string
	Warnings      []string
}

// Host is a remote host (§7).
type Host struct {
	Name string
	URL  string // ssh://user@host[:port]
}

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

// LoadMesh reads and validates a mesh.yaml. A missing file is an empty mesh.
func LoadMesh(path, home string) (*Mesh, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Mesh{File: AbbrevPath(path, home), Home: home, Version: 1, Guardrails: DefaultGuardrails, Peers: map[string][]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseMesh(AbbrevPath(path, home), data, home)
}

// ParseMesh parses and validates the text of a mesh.yaml.
func ParseMesh(file string, data []byte, home string) (*Mesh, error) {
	root, err := parseDoc(file, data)
	if err != nil {
		return nil, err
	}
	m := &Mesh{File: file, Home: home, Version: 1, Guardrails: DefaultGuardrails, Peers: map[string][]string{}}
	d := &decoder{file: file}

	// Collect the top-level sections first, then parse them in dependency
	// order: hosts before projects, agents before peers.
	sections := map[string]*yaml.Node{}
	top := []string{"version", "hosts", "defaults", "projects", "orchestrator", "peers"}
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
	m.parseDefaults(d, sections["defaults"])
	m.parseProjects(d, sections["projects"])
	m.parseOrchestrators(d, sections["orchestrator"])
	m.checkReads(d, sections["projects"])
	m.parsePeers(d, sections["peers"])
	if err := d.err(); err != nil {
		return nil, err
	}
	m.Warnings = d.warns
	return m, nil
}

func (m *Mesh) parseHosts(d *decoder, n *yaml.Node) {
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
		s, ok := d.str(v, what)
		if !ok {
			return
		}
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "ssh" || u.Host == "" {
			d.errorf(v, "%s: %q is not an ssh:// URL like ssh://me@devbox", what, s)
			return
		}
		m.Hosts = append(m.Hosts, Host{Name: name, URL: s})
	})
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
	allowed = append(allowed, "guardrails")
	d.mapping(n, "defaults", func(key string, k, v *yaml.Node) {
		what := "defaults." + key
		switch {
		case key == "guardrails":
			m.parseGuardrails(d, v)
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
			d.errorf(k, "%s: missing path", what)
		} else if s, ok := d.str(pathNode, what+".path"); ok {
			home := m.Home
			if p.Host != "" {
				home = "/remote-home" // syntax check only: ~ is the remote user's home
			}
			abs, err := ExpandPath(s, home)
			switch {
			case err != nil:
				d.errorf(pathNode, "%s.path: %v", what, err)
			case p.Host != "":
				p.Path = s
			default:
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
