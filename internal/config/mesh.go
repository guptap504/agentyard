// Package config parses and validates agentyard's two config files: the
// personal mesh config (~/.agentyard/mesh.yaml) and each project's checked-in
// agent spec (<project>/.agentyard.yaml). See PLAN.md §8.
//
// Errors point at file:line:col. Unknown keys are rejected. Peers and auth
// come only from mesh.yaml, never from a repo, so a cloned repo can't grant
// itself access.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/sys"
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
	ForwardPorts string
	Projects     []*Project    // in file order
	Folderless   []*Folderless // in file order
	Peers        map[string][]string
	A2A          *A2A // the A2A HTTP endpoint (a2a.go); nil: off
	Warnings     []string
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

// Project is one registered project folder. A name is unique on its
// machine: two machines may each have a project called web, and this
// machine's own is the one a bare name means.
type Project struct {
	Name string
	Host string // "" = local
	// Key is the entry's key in mesh.yaml as written: the name, or
	// name@host for another machine's (which "name: { host: h }" also says).
	Key       string
	Path      string // local: absolute, ~ expanded; remote: as written
	Overrides Layer  // the entry's other keys, which override the repo spec
	Subagents []*Subagent
	Line      int
}

// Address is the project's mesh address.
func (p *Project) Address() Address { return Address{Name: p.Name, Host: p.Host} }

// Folderless is an agent with no project folder: an orchestrator (§2), which
// manages agentyard and the agents it coordinates, or a scratch agent, which
// manages none and is any other agent's peer like a project's.
type Folderless struct {
	Name        string
	Scratch     bool
	Coordinates []string // addresses; a scratch agent's are nil
	Overrides   Layer
	Subagents   []*Subagent
	Line        int
}

// ReadMeshFile reads the mesh.yaml at path, unless it's a folder, a pipe or
// far too large to be one. The app, the daemon and commands each replace it.
func ReadMeshFile(path string) ([]byte, error) {
	return sys.WhileFree(path, func() ([]byte, error) { return projectfs.ReadSmallAt(path, 16<<20) })
}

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
	top := []string{"version", "self", "hosts", "defaults", "projects", "scratch", "orchestrator", "peers", "a2a"}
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
	m.parseFolderless(d, sections["scratch"], true) // orchestrators coordinate these too
	m.parseFolderless(d, sections["orchestrator"], false)
	m.checkReads(d, sections["projects"])
	m.parsePeers(d, sections["peers"])
	m.parseA2A(d, sections["a2a"])
	for _, p := range m.Projects {
		if m.Host(p.Name) != nil {
			d.warnf(nil, "projects.%s has a machine's name (hosts.%s): addresses like %s@%s mix the two up, so rename one", p.Key, p.Name, p.Name, p.Name)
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
	allowed = append(allowed, subagentsKey)
	d.mapping(n, "projects", func(key string, k, v *yaml.Node) {
		what := "projects." + key
		// name, or name@host for a project on another machine.
		name, keyHost, onHost := strings.Cut(key, "@")
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		switch {
		case !onHost:
		case keyHost == LocalHost:
			d.errorf(k, "%s: this machine's project is written %s", what, name)
			return
		case ValidName(keyHost) != nil:
			d.errorf(k, "%s: %q is not a machine's name: the key is the project's name, or name@machine", what, keyHost)
			return
		case m.Host(keyHost) == nil:
			d.errorf(k, "%s: unknown host %q (define it under hosts:)", what, keyHost)
			return
		}
		hostSaid := false
		p := &Project{Name: name, Host: keyHost, Key: key, Line: k.Line}
		var pathNode, subsNode *yaml.Node
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch key {
			case "path":
				pathNode = vv
			case subagentsKey:
				subsNode = vv
				p.Subagents = d.subagents(vv, what+"."+key)
			case "host":
				if h, ok := d.str(vv, what+".host"); ok {
					if h == LocalHost {
						h = "" // same as no host
					}
					switch {
					case onHost && h != keyHost:
						d.errorf(vv, "%s.host: the key says %s, and host: says %s", what, keyHost, cmp.Or(h, LocalHost))
						hostSaid = true
					case h != "" && m.Host(h) == nil:
						d.errorf(vv, "%s.host: unknown host %q (define it under hosts:)", what, h)
					default:
						p.Host = h
					}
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
		if hostSaid {
			return
		}
		if p.Host != "" && subsNode != nil {
			d.errorf(subsNode, "%s.subagents: %s runs on host %s, and its subagents are in the mesh.yaml there", what, name, p.Host)
			return
		}
		if o := m.ProjectAt(p.Address()); o != nil {
			d.errorf(k, "%s: %s is listed twice (projects.%s too, line %d)", what, p.Address(), o.Key, o.Line)
			return
		}
		m.Projects = append(m.Projects, p)
	})
}

func (m *Mesh) parseFolderless(d *decoder, n *yaml.Node, scratch bool) {
	section, a, allowed := sectionOf(scratch), "an orchestrator", []string{"coordinates"}
	if scratch {
		a, allowed = "a scratch agent", nil
	}
	for _, f := range fields {
		if f.key != "reads" && f.key != "land" {
			allowed = append(allowed, f.key)
		}
	}
	allowed = append(allowed, subagentsKey)
	d.mapping(n, section, func(name string, k, v *yaml.Node) {
		what := section + "." + name
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		o := &Folderless{Name: name, Scratch: scratch, Line: k.Line}
		if !scratch {
			o.Coordinates = []string{} // none is a list too: another agent's is nil
		}
		var coordNode *yaml.Node
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch {
			case key == "coordinates" && scratch:
				d.unknownKey(kk, what, allowed, "only an orchestrator coordinates other agents: write it under orchestrator:")
			case key == "coordinates":
				coordNode = vv
			case key == "reads" && scratch:
				d.unknownKey(kk, what, allowed, "a scratch agent reads folders you share with it (mounts)")
			case key == "path":
				d.unknownKey(kk, what, allowed, a+" has no folder: write one that has under projects:")
			case key == "reads":
				d.unknownKey(kk, what, allowed, "an orchestrator reads the projects in its coordinates list (mounted read-only)")
			case key == "land":
				d.unknownKey(kk, what, allowed, a+" has no project of its own to land changes in")
			case key == subagentsKey:
				o.Subagents = d.subagents(vv, what+"."+key)
			case fieldByKey(key) != nil:
				fieldByKey(key).parse(d, vv, what+"."+key, &o.Overrides)
			default:
				d.unknownKey(kk, what, allowed, "")
			}
		})
		if coordNode == nil {
			// None yet: it may add projects itself.
		} else if list, ok := d.strList(coordNode, what+".coordinates"); ok {
			for i, s := range list {
				item := resolve(coordNode).Content[i]
				a, err := m.lookupAddress(s)
				switch {
				case err != nil:
					d.errorf(item, "%s.coordinates[%d]: %v", what, i, err)
				case !m.coordinable(a):
					d.errorf(item, "%s.coordinates[%d]: %q is not a project or a scratch agent", what, i, s)
				default:
					o.Coordinates = append(o.Coordinates, a.String())
				}
			}
		}
		if m.agentNamed(name) {
			d.errorf(k, "%s: the name %q is already used by another agent", what, name)
			return
		}
		m.Folderless = append(m.Folderless, o)
	})
}

// checkReads validates every project's reads list once all projects are
// known: each entry must be another local project.
func (m *Mesh) checkReads(d *decoder, n *yaml.Node) {
	d.mapping(n, "projects", func(key string, _, v *yaml.Node) {
		p := m.keyed(key)
		if p == nil || !p.Overrides.Reads.Set {
			return
		}
		name := p.Key
		readsNode := mapValue(v, "reads")
		for i, r := range p.Overrides.Reads.V {
			item := resolve(readsNode).Content[i]
			what := fmt.Sprintf("projects.%s.reads[%d]", name, i)
			a, err := m.lookupAddress(r)
			switch {
			case err != nil:
				d.errorf(item, "%s: %v", what, err)
			case m.ProjectAt(a) == nil:
				d.errorf(item, "%s: %q is not a project", what, r)
			case a == p.Address():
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
		if a.Host == "" && m.Orchestrator(a.Name) != nil {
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
	if a.Sub != "" { // links and reads are the whole agent's
		return Address{}, errSubagent(a)
	}
	if m.ProjectAt(a) != nil || a.Host == "" && m.WithoutFolder(a.Name) != nil {
		return a, nil
	}
	switch where, write := m.Meant(a.Name); {
	case where == "":
		return Address{}, fmt.Errorf("unknown agent %q", s)
	case where == localProject:
		return Address{}, fmt.Errorf("%q is %s: write %s", s, where, write)
	default:
		return Address{}, fmt.Errorf("%q: %s is %s: write %s", s, a.Name, where, write)
	}
}

const localProject = "a local project"

// Meant is what a name that wasn't found as it was written may have meant:
// where the projects called name are ("a local project", "on host orb",
// "on orb and wtt", "here and on orb") and what to write for one of them
// ("web", "web@orb", "web@orb or web@wtt"). Both are "" when no project has
// the name.
func (m *Mesh) Meant(name string) (where, write string) {
	at := m.Addresses(name)
	switch {
	case len(at) == 0:
		return "", ""
	case len(at) == 1 && at[0].Host == "":
		return localProject, name
	case len(at) == 1:
		return "on host " + at[0].Host, at[0].String()
	}
	return whereText(at), orText(at)
}

// NamesOn are the names of the projects that host has, as listed here.
func (m *Mesh) NamesOn(host string) []string {
	var out []string
	for _, p := range m.Projects {
		if p.Host == host {
			out = append(out, p.Name)
		}
	}
	return out
}

// Addresses is every project called name, this machine's first and then
// the other machines' as mesh.yaml lists them: what a name that isn't
// found where it was looked for may have meant.
func (m *Mesh) Addresses(name string) []Address {
	var out []Address
	if m.Project(name) != nil {
		out = append(out, Address{Name: name})
	}
	for _, p := range m.Projects {
		if p.Name == name && p.Host != "" {
			out = append(out, p.Address())
		}
	}
	return out
}

// whereText is "here and on orb", "on orb and wtt".
func whereText(at []Address) string {
	var hosts []string
	here := ""
	for _, a := range at {
		if a.Host == "" {
			here = "here"
		} else {
			hosts = append(hosts, a.Host)
		}
	}
	on := ""
	if len(hosts) > 0 {
		on = "on " + andText(hosts)
	}
	if here != "" && on != "" {
		return here + " and " + on
	}
	return here + on
}

// orText is "web@orb or web@wtt".
func orText(at []Address) string {
	list := make([]string, len(at))
	for i, a := range at {
		list[i] = a.String()
	}
	if len(list) < 3 {
		return strings.Join(list, " or ")
	}
	return strings.Join(list[:len(list)-1], ", ") + " or " + list[len(list)-1]
}

func andText(list []string) string {
	if len(list) < 3 {
		return strings.Join(list, " and ")
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

// agentNamed says whether one of this machine's own agents is called name:
// they share a state folder, a socket and a bare address.
func (m *Mesh) agentNamed(name string) bool {
	return m.Project(name) != nil || m.WithoutFolder(name) != nil
}

// NameUsed says whether any agent listed, on any machine, is called name:
// what a machine can't be called.
func (m *Mesh) NameUsed(name string) bool {
	return m.WithoutFolder(name) != nil || slices.ContainsFunc(m.Projects, func(p *Project) bool { return p.Name == name })
}

// Project returns this machine's project called name, or nil. Another
// machine's project of that name is ProjectAt's.
func (m *Mesh) Project(name string) *Project {
	return m.ProjectAt(Address{Name: name})
}

// ProjectAt returns the project at address a, on this machine or another,
// or nil.
func (m *Mesh) ProjectAt(a Address) *Project {
	for _, p := range m.Projects {
		if p.Name == a.Name && p.Host == a.Host {
			return p
		}
	}
	return nil
}

// FindProject is the project someone means by s, a name or an address they
// typed: name@host is that machine's; a bare name is this machine's agent,
// and where it has none of that name, the one other machine's project
// called that. With several it's an error that names them, never a guess;
// nil with no error when there's none (the name is one without a folder, or
// isn't a name).
func (m *Mesh) FindProject(s string) (*Project, error) {
	a, err := ParseAddress(s)
	if err != nil {
		return nil, nil
	}
	if a.Sub != "" {
		return nil, errSubagent(a)
	}
	if p := m.ProjectAt(a); p != nil || a.Host != "" || m.WithoutFolder(a.Name) != nil {
		return p, nil
	}
	switch at := m.Addresses(a.Name); len(at) {
	case 0:
		return nil, nil
	case 1:
		return m.ProjectAt(at[0]), nil
	default:
		return nil, fmt.Errorf("%s is %s: write %s", a.Name, whereText(at), orText(at))
	}
}

// EntryFor is the projects: entry that lists host's project name in this
// mesh.yaml: "web: { host: orb }", or "web@orb: {}" where the key web is
// another project's.
func (m *Mesh) EntryFor(name, host string) string {
	if m.keyed(name) != nil {
		return name + "@" + host + ": {}"
	}
	return name + ": { host: " + host + " }"
}

// keyed returns the project whose mesh.yaml entry has this key, or nil.
func (m *Mesh) keyed(key string) *Project {
	for _, p := range m.Projects {
		if p.Key == key {
			return p
		}
	}
	return nil
}

// Orchestrator returns the named orchestrator, or nil.
func (m *Mesh) Orchestrator(name string) *Folderless {
	if o := m.WithoutFolder(name); o != nil && !o.Scratch {
		return o
	}
	return nil
}

// coordinable says whether an orchestrator may coordinate the agent at a.
func (m *Mesh) coordinable(a Address) bool {
	o := m.WithoutFolder(a.Name)
	return m.ProjectAt(a) != nil || a.Host == "" && o != nil && o.Scratch
}

// WithoutFolder returns the orchestrator or scratch agent called name, or nil.
func (m *Mesh) WithoutFolder(name string) *Folderless {
	for _, o := range m.Folderless {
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
	for _, o := range m.Folderless {
		out = append(out, o.Name)
	}
	sort.Strings(out)
	return out
}

// linked is who the agent at addr is linked to: its peers entry, or for an
// orchestrator, its coordinates.
func (m *Mesh) linked(addr string) []string {
	if o := m.Orchestrator(addr); o != nil {
		return o.Coordinates
	}
	return m.Peers[addr]
}

// PeersOf is who the agent at addr may message: its own subagents, or for one
// its main agent and the others; then every agent it's linked to, each with
// its subagents (those of another machine's agents only that machine knows;
// MayMessage lets them through).
func (m *Mesh) PeersOf(addr string) []string {
	main, self := MainOf(addr), FirstOf(addr)
	links := m.linked(main)
	var out []string
	if main != addr {
		out = append(out, main)
	}
	for _, s := range m.subAddresses(main) {
		if s != self {
			out = append(out, s)
		}
	}
	for _, l := range links {
		out = append(append(out, l), m.subAddresses(l)...)
	}
	if out == nil {
		return links // nil or empty, as it was
	}
	return out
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
	return setDefault(path, home, "forward_ports", mode)
}

// SetDefaultIsolation writes defaults.isolation, what this machine's agents run
// in whose own settings don't say: "" leaves it to the machine (its best).
func SetDefaultIsolation(path, home, isolation string) error {
	switch isolation {
	case "", IsolationVM, IsolationGVisor, IsolationContainer, IsolationNone:
		return setDefault(path, home, "isolation", isolation)
	}
	return fmt.Errorf("isolation: %q is none of vm, gvisor, devcontainer and none", isolation)
}

// setDefault writes a key of defaults: into the mesh file; "" takes it out.
func setDefault(path, home, key, value string) error {
	return editMesh(path, home, func(_ *Mesh, root *yaml.Node) error {
		var defs *yaml.Node
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "defaults" {
				defs = resolve(root.Content[i+1])
			}
		}
		if defs == nil || defs.Kind != yaml.MappingNode {
			if value == "" {
				return nil
			}
			defs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(root, "defaults", defs)
		}
		if value == "" {
			deleteMapKey(defs, key)
			return nil
		}
		setMapValue(defs, key, scalar(value))
		return nil
	})
}
