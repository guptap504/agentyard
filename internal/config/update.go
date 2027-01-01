package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ProjectUpdate is a change to the keys of one local project's mesh.yaml
// entry. A nil field leaves its key alone; a pointer to the zero value (""
// / 0 / an empty list) removes the key, so the repo spec or the mesh
// default applies again. Values are validated by the mesh parser, so a bad
// one (lifecycle: sometimes, idle_timeout: 30) is refused with its error.
type ProjectUpdate struct {
	Path        *string // path: of the project's folder, on this machine
	Harness     *string // harness: one of Harnesses()
	Model       *string // model:
	Description *string // description: (the agent card's)
	Lifecycle   *string // lifecycle: resident | on-demand | ephemeral
	Isolation   *string // isolation: vm | gvisor | none ("" removes it: the best the machine has)
	// Auth sets auth.<harness> for each harness named: a mode, or an
	// api_key reference; an empty HarnessAuth removes the harness's entry.
	Auth        map[string]HarnessAuth
	Inbound     *string // inbound: auto | ask | queue
	IdleTimeout *string // idle_timeout: off or a duration as written, e.g. "30m"
	// Its subagents'.
	SubagentIdleTimeout *string // subagent_idle_timeout: as idle_timeout
	MaxRunningSubagents *int    // max_running_subagents: (at least 1)
	Check               *string // check: the command that says if the project works
	ShellStart          *string // shell_start: commands its shells and harness start with, a line each

	ApprovalRequired *bool // approval_required: true | false
	// ClearApprovalRequired removes approval_required:. It can't be
	// combined with ApprovalRequired.
	ClearApprovalRequired bool

	CPUs   *int // cpus: (at least 1)
	Memory *int // memory: in MiB (at least 256)

	Egress *[]string // egress: host names, added to the spec's (written as [a, b])
	Init   *[]string // init: commands, added to the spec's (one per line)
	Layers *[]string // layers: tool layers (name@version), written as [a, b]

	Coordinates  *[]string // coordinates: an orchestrator's projects
	Scratch      *bool     // makes an orchestrator a scratch agent, or that an orchestrator
	Reads        *[]string // reads: projects mounted read-only at /peers/<name>
	Mounts       *[]Mount  // mounts: this machine's folders in the sandbox
	SSH          *SSH      // ssh: keys and hosts; no keys removes it
	Ports        *[]string // ports: "host:guest" or "port", written as [a, b]
	Instructions *string   // instructions: added to the agent's brief
	// Permissions: skip | auto | default, or allow with rules; Mode "" removes it.
	Permissions *Permissions
	// MCP: agent-level MCP servers by name, on top of the repo's .mcp.json;
	// empty removes mcp:.
	MCP *map[string]MCPServer
}

// ProjectFields is what a project's mesh.yaml entry itself sets for the
// keys ProjectUpdate edits: the values as written there, not the resolved
// spec. "" / 0 / nil mean the entry doesn't set the key.
type ProjectFields struct {
	Path string // path: as written, e.g. ~/code/backend
	Host string // host: ("" = this host)

	Harness, Model, Description, Lifecycle, Inbound string
	Isolation                                       string
	Auth                                            Auth
	IdleTimeout                                     string // as written: "off", "30m"
	SubagentIdleTimeout                             string // likewise
	MaxRunningSubagents                             int
	Check, ShellStart                               string
	ApprovalRequired                                *bool
	CPUs, Memory                                    int
	Egress, Init, Layers                            []string // empty but not nil: set to []

	Coordinates  []string // an orchestrator's projects (nil: it isn't one)
	Scratch      bool     // it's a scratch agent
	Reads, Ports []string
	Mounts       []Mount
	SSH          SSH
	Instructions string
	Permissions  *Permissions // nil: not set (skip applies)
	MCP          map[string]MCPServer

	// Other lists the entry's other keys (reads, ports, windows…), in file
	// order: ProjectUpdate doesn't edit them.
	Other []string
}

// entryWidth is the widest a one-line "<name>: { … }" entry may get
// (indentation included) before UpdateProject writes it as a block.
const entryWidth = 80

// updateKeys are the entry keys ProjectUpdate edits.
var updateKeys = []string{"harness", "model", "description", "lifecycle", "inbound", "idle_timeout", "subagent_idle_timeout", "max_running_subagents", "check", "shell_start", "approval_required", "cpus", "memory", "egress", "init", "layers", "reads", "mounts", "ssh", "ports", "instructions", "permissions", "mcp"}

// UpdateProject applies u to the mesh.yaml entry of the local project name
// (name or name@local), or of an orchestrator. It refuses an unknown name and a
// project on another host (that host's mesh.yaml configures it).
//
// The edit goes through the node tree, so comments and key order survive,
// and only the entry's own lines are rewritten: the rest of the file stays
// byte for byte as it was (when the entry's text can't be replaced on its
// own, the whole file is re-encoded, which normalises spacing). A one-line
// entry stays one line unless it would pass 80 columns or gains init:, and
// a block entry left with only path: becomes "<name>: { path: … }" again.
// An update that changes nothing doesn't write the file.
func UpdateProject(path, home, name string, u ProjectUpdate) error {
	return lockedEdit(path, func() error { return updateProject(path, home, name, u) })
}

// SetKeptKey says where this machine keeps the API key of harness for name,
// an agent on another host that has api_key: machine:<this machine>; a zero
// ref takes that out. The agent's other settings are its host's.
func SetKeptKey(path, home, name, harness string, ref SecretRef) error {
	if ref.OnMachine() != "" {
		return fmt.Errorf("%s is about a key on another machine: say where it's kept on this one", ref)
	}
	return lockedEdit(path, func() error {
		return editEntry(path, home, name, ProjectUpdate{Auth: map[string]HarnessAuth{harness: {APIKey: ref}}}, true)
	})
}

func updateProject(path, home, name string, u ProjectUpdate) error {
	return editEntry(path, home, name, u, false)
}

func editEntry(path, home, name string, u ProjectUpdate, remote bool) error {
	if u.ApprovalRequired != nil && u.ClearApprovalRequired {
		return errors.New("approval_required: set it or clear it, not both")
	}
	data, was, m, err := readMeshForEdit(path, home)
	if err != nil {
		return err
	}
	e, err := m.entryOf(name)
	if err != nil {
		return err
	}
	if e.host != "" && !remote {
		return fmt.Errorf("%s runs on host %s: change its settings in the mesh.yaml on %s", Address{Name: e.name, Host: e.host}, e.host, e.host)
	}
	section := e.section
	if e.section != "projects" {
		if u.Scratch != nil {
			section = sectionOf(*u.Scratch)
		}
		switch {
		case u.Path != nil || u.Reads != nil && len(*u.Reads) > 0:
			return fmt.Errorf("%s is under %s: in %s: it has no project folder, and reads no other's", name, e.section, m.File)
		case u.Isolation != nil && *u.Isolation == "none" && section == "scratch":
			return fmt.Errorf("%s is a scratch agent: with no folder to work in, it always has a sandbox", name)
		case u.Isolation != nil && *u.Isolation == "none":
			return fmt.Errorf("%s is an orchestrator: it manages agentyard for you, so it always has a sandbox", name)
		}
	} else if u.Scratch != nil {
		return fmt.Errorf("%s has a project folder: it can't become an agent without one", name)
	}
	if section == "scratch" && u.Coordinates != nil && len(*u.Coordinates) == 0 {
		u.Coordinates = nil
	}
	if u.Coordinates != nil {
		if section != "orchestrator" {
			return fmt.Errorf("%s isn't an orchestrator: only an orchestrator coordinates others", name)
		}
		of, err := m.coordinateAddresses(*u.Coordinates)
		if err != nil {
			return err
		}
		u.Coordinates = &of
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	root := resolve(doc.Content[0])
	projects := resolve(mapValue(root, e.section))
	idx := keyIndex(projects, e.key)
	if idx < 0 {
		return m.NoAgent(name) // can't happen: the parser found it
	}
	key, entry := projects.Content[idx], projects.Content[idx+1]
	if entry.Kind != yaml.MappingNode || entry.Anchor != "" {
		return fmt.Errorf("%s.%s in %s is an alias or anchor: edit it by hand", e.section, e.key, m.File)
	}
	moves := section != e.section
	if !u.apply(entry) && !moves {
		return nil
	}
	restyleEntry(key, entry, key.Column-1)

	if moves {
		// What it may do changes, so who it works with is said anew.
		k, v := takeFolderless(root, e.key, e.section == "scratch")
		if section == "scratch" {
			deleteMapKey(v, "coordinates")
		} else {
			dropLinks(root, e.name)
			if u.Coordinates == nil {
				setMapValue(v, "coordinates", seqNode(nil, yaml.FlowStyle))
			}
		}
		in := folderlessSection(root, section == "scratch")
		in.Content = append(in.Content, k, v)
	}

	nodeOut, err := encodeDoc(&doc)
	if err != nil {
		return err
	}
	out := nodeOut
	if moves {
		// The whole file is written anew.
	} else if spliced, ok := spliceEntry(data, root, projects, idx); ok && sameYAML(spliced, nodeOut) {
		out = spliced
	}
	if _, err := ParseMesh(m.File, out, home); err != nil {
		return fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", m.File, err)
	}
	return replaceMesh(path, was, out)
}

// ProjectEntry returns what the mesh.yaml entry of name, a project or an
// orchestrator, sets, as
// written, so a form can show it. A project on another host is returned
// too (Host set), though UpdateProject won't edit it.
func ProjectEntry(path, home, name string) (ProjectFields, error) {
	data, _, m, err := readMeshForEdit(path, home)
	if err != nil {
		return ProjectFields{}, err
	}
	e, err := m.entryOf(name)
	if err != nil {
		return ProjectFields{}, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return ProjectFields{}, err
	}
	entry := resolve(mapValue(resolve(mapValue(doc.Content[0], e.section)), e.key))
	o := e.overrides
	f := ProjectFields{
		Host:                e.host,
		Coordinates:         e.coordinates,
		Scratch:             e.section == "scratch",
		Harness:             o.Harness.V,
		Model:               o.Model.V,
		Description:         o.Description.V,
		Lifecycle:           o.Lifecycle.V,
		Isolation:           o.Isolation.V,
		Auth:                o.Auth.V,
		Inbound:             o.Inbound.V,
		Check:               o.Check.V,
		ShellStart:          o.ShellStart.V,
		CPUs:                o.CPUs.V,
		MaxRunningSubagents: o.MaxRunningSubagents.V,
		Memory:              o.Memory.V,
	}
	if v := resolve(mapValue(entry, "path")); v != nil {
		f.Path = v.Value
	}
	if v := resolve(mapValue(entry, "idle_timeout")); v != nil {
		f.IdleTimeout = v.Value
	}
	if v := resolve(mapValue(entry, "subagent_idle_timeout")); v != nil {
		f.SubagentIdleTimeout = v.Value
	}
	if o.ApprovalRequired.Set {
		b := o.ApprovalRequired.V
		f.ApprovalRequired = &b
	}
	if o.Egress.Set {
		f.Egress = append([]string{}, o.Egress.V...)
	}
	if o.Init.Set {
		f.Init = append([]string{}, o.Init.V...)
	}
	if o.ToolLayers.Set {
		f.Layers = append([]string{}, o.ToolLayers.V...)
	}
	if o.Reads.Set {
		f.Reads = append([]string{}, o.Reads.V...)
	}
	if o.Mounts.Set {
		f.Mounts = append([]Mount{}, o.Mounts.V...)
	}
	if o.SSH.Set {
		f.SSH = o.SSH.V
	}
	if o.Ports.Set {
		for _, pt := range o.Ports.V {
			if pt.Host == pt.Guest {
				f.Ports = append(f.Ports, strconv.Itoa(pt.Host))
			} else {
				f.Ports = append(f.Ports, pt.String())
			}
		}
	}
	f.Instructions = o.Instructions.V
	if o.Permissions.Set {
		p := o.Permissions.V
		f.Permissions = &p
	}
	if o.MCP.Set {
		f.MCP = o.MCP.V
	}
	if entry != nil {
		for i := 0; i+1 < len(entry.Content); i += 2 {
			k := entry.Content[i].Value
			if k != "path" && k != "host" && k != "coordinates" && k != subagentsKey && !slices.Contains(updateKeys, k) {
				f.Other = append(f.Other, k)
			}
		}
	}
	return f, nil
}

// readMeshForEdit reads and parses the mesh file (a missing one is empty),
// refusing an invalid one.
func readMeshForEdit(path, home string) (data, was []byte, m *Mesh, err error) {
	data, was, err = readMesh(path)
	if err != nil {
		return nil, nil, nil, err
	}
	file := AbbrevPath(path, home)
	m, err = ParseMeshAt(path, data, home)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, file)
	}
	return data, was, m, nil
}

// agentEntry is where an agent's settings are in mesh.yaml, and what they
// are.
type agentEntry struct {
	section, key string // projects, orchestrator or scratch, and its key there
	name, host   string // its address
	overrides    Layer
	coordinates  []string // an orchestrator's
}

// entryOf finds the agent whose mesh.yaml entry name means: a project's
// address, or its name as FindProject reads one, or an orchestrator's name.
func (m *Mesh) entryOf(name string) (agentEntry, error) {
	p, err := m.FindProject(name)
	if err != nil {
		return agentEntry{}, err
	}
	if p != nil {
		return agentEntry{section: "projects", key: p.Key, name: p.Name, host: p.Host, overrides: p.Overrides}, nil
	}
	if o := m.WithoutFolder(name); o != nil {
		return agentEntry{section: sectionOf(o.Scratch), key: o.Name, name: o.Name, overrides: o.Overrides, coordinates: slices.Clone(o.Coordinates)}, nil
	}
	return agentEntry{}, m.NoAgent(name)
}

// apply makes u's changes to entry and reports whether anything changed.
func (u ProjectUpdate) apply(entry *yaml.Node) bool {
	changed := false
	str := func(key string, v *string) {
		switch {
		case v == nil:
		case *v == "":
			changed = deleteMapKey(entry, key) || changed
		default:
			changed = setScalar(entry, key, "!!str", *v) || changed
		}
	}
	num := func(key string, v *int) {
		switch {
		case v == nil:
		case *v == 0:
			changed = deleteMapKey(entry, key) || changed
		default:
			changed = setScalar(entry, key, "!!int", strconv.Itoa(*v)) || changed
		}
	}
	list := func(key string, v *[]string, style yaml.Style) {
		switch {
		case v == nil:
		case len(*v) == 0:
			changed = deleteMapKey(entry, key) || changed
		default:
			changed = setSeq(entry, key, *v, style) || changed
		}
	}
	if u.Path != nil && *u.Path != "" {
		str("path", u.Path)
	}
	str("harness", u.Harness)
	str("model", u.Model)
	str("description", u.Description)
	str("lifecycle", u.Lifecycle)
	str("isolation", u.Isolation)
	if len(u.Auth) > 0 {
		changed = setAuth(entry, u.Auth) || changed
	}
	str("inbound", u.Inbound)
	str("idle_timeout", u.IdleTimeout)
	str("subagent_idle_timeout", u.SubagentIdleTimeout)
	num("max_running_subagents", u.MaxRunningSubagents)
	str("check", u.Check)
	str("shell_start", u.ShellStart)
	if u.ApprovalRequired != nil {
		changed = setScalar(entry, "approval_required", "!!bool", strconv.FormatBool(*u.ApprovalRequired)) || changed
	} else if u.ClearApprovalRequired {
		changed = deleteMapKey(entry, "approval_required") || changed
	}
	num("cpus", u.CPUs)
	num("memory", u.Memory)
	list("egress", u.Egress, yaml.FlowStyle)
	list("init", u.Init, 0)
	list("layers", u.Layers, yaml.FlowStyle)
	list("reads", u.Reads, yaml.FlowStyle)
	list("coordinates", u.Coordinates, yaml.FlowStyle)
	if u.Mounts != nil {
		if len(*u.Mounts) == 0 {
			changed = deleteMapKey(entry, "mounts") || changed
		} else {
			changed = setNode(entry, "mounts", mountsNode(*u.Mounts)) || changed
		}
	}
	if u.SSH != nil {
		if !u.SSH.On() {
			changed = deleteMapKey(entry, "ssh") || changed
		} else {
			m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, scalar("keys"), seqNode(u.SSH.Keys, 0), scalar("hosts"), seqNode(u.SSH.Hosts, yaml.FlowStyle))
			changed = setNode(entry, "ssh", m) || changed
		}
	}
	if u.Ports != nil {
		if len(*u.Ports) == 0 {
			changed = deleteMapKey(entry, "ports") || changed
		} else {
			changed = setNode(entry, "ports", portsNode(*u.Ports)) || changed
		}
	}
	str("instructions", u.Instructions)
	if p := u.Permissions; p != nil {
		switch p.Mode {
		case "":
			changed = deleteMapKey(entry, "permissions") || changed
		case PermSkip, PermAuto, PermDefault:
			changed = setScalar(entry, "permissions", "!!str", p.Mode) || changed
		default: // allow
			m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, scalar("allow"), seqNode(p.Allow, yaml.FlowStyle))
			changed = setNode(entry, "permissions", m) || changed
		}
	}
	if u.MCP != nil {
		if len(*u.MCP) == 0 {
			changed = deleteMapKey(entry, "mcp") || changed
		} else {
			changed = setNode(entry, "mcp", mcpNode(*u.MCP)) || changed
		}
	}
	return changed
}

// portsNode writes ports: as [8080, "5433:5432"]: a lone port as a number,
// a pair quoted (YAML 1.1 would read 5433:5432 as a base-60 number).
func portsNode(ports []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, p := range ports {
		if _, err := strconv.Atoi(p); err == nil {
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: p})
		} else {
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: p, Style: yaml.DoubleQuotedStyle})
		}
	}
	return n
}

// mountsNode writes mounts: one { path, at[, writable] } per line.
func mountsNode(mounts []Mount) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, m := range mounts {
		e := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		e.Content = append(e.Content, scalar("path"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: m.Path, Style: yaml.DoubleQuotedStyle},
			scalar("at"), scalar(m.At))
		if m.Writable {
			e.Content = append(e.Content, scalar("writable"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		}
		n.Content = append(n.Content, e)
	}
	return n
}

// mcpNode writes mcp: servers sorted by name, each {command: [argv]} or
// {url: …}, with its env.
func mcpNode(servers map[string]MCPServer) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		sv := servers[name]
		v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if len(sv.Command) > 0 {
			v.Content = append(v.Content, scalar("command"), seqNode(sv.Command, yaml.FlowStyle))
		}
		if sv.URL != "" {
			v.Content = append(v.Content, scalar("url"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: sv.URL})
		}
		if len(sv.Env) > 0 {
			env := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			for _, k := range slices.Sorted(maps.Keys(sv.Env)) {
				env.Content = append(env.Content, scalar(k), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: sv.Env[k]})
			}
			v.Content = append(v.Content, scalar("env"), env)
		}
		m.Content = append(m.Content, scalar(name), v)
	}
	return m
}

// setNode sets key to the node n, unless the value there already reads as
// the same YAML. It keeps the old value's comments, and reports whether
// anything changed.
func setNode(entry *yaml.Node, key string, n *yaml.Node) bool {
	i := keyIndex(entry, key)
	if i < 0 {
		entry.Content = append(entry.Content, scalar(key), n)
		return true
	}
	old := entry.Content[i+1]
	a, errA := yaml.Marshal(resolve(old))
	b, errB := yaml.Marshal(n)
	if errA == nil && errB == nil && sameYAML(a, b) {
		return false
	}
	keepComments(n, old)
	entry.Content[i+1] = n
	return true
}

// setScalar sets key to a scalar with this tag and value, keeping an
// existing value's comments (and quoting, for a string). It reports
// whether anything changed. An aliased or anchored value is replaced, never
// changed in place, so other uses of the anchor aren't edited with it.
func setScalar(entry *yaml.Node, key, tag, value string) bool {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
	i := keyIndex(entry, key)
	if i < 0 {
		entry.Content = append(entry.Content, scalar(key), n)
		return true
	}
	old := entry.Content[i+1]
	if old.Kind == yaml.ScalarNode && old.Tag == tag && old.Value == value {
		return false
	}
	if old.Kind == yaml.ScalarNode && old.Tag == "!!str" && tag == "!!str" {
		n.Style = old.Style &^ yaml.TaggedStyle
	}
	keepComments(n, old)
	entry.Content[i+1] = n
	return true
}

// setSeq sets key to a list of strings in this style, keeping an existing
// list's comments. It reports whether the items changed.
func setSeq(entry *yaml.Node, key string, items []string, style yaml.Style) bool {
	n := seqNode(items, style)
	i := keyIndex(entry, key)
	if i < 0 {
		entry.Content = append(entry.Content, scalar(key), n)
		return true
	}
	old := entry.Content[i+1]
	if old.Kind == yaml.SequenceNode && len(old.Content) == len(items) {
		same := true
		for j, it := range old.Content {
			if r := resolve(it); r.Kind != yaml.ScalarNode || r.Value != items[j] {
				same = false
			}
		}
		if same {
			return false
		}
	}
	keepComments(n, old)
	entry.Content[i+1] = n
	return true
}

func keepComments(n, old *yaml.Node) {
	n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
}

func keyIndex(n *yaml.Node, key string) int {
	if n == nil || n.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// restyleEntry picks an edited entry's style: a one-line entry stays one
// line while it fits in entryWidth columns at this indent (its comment
// aside) and has no block-style lists (init:) or comments inside; a block entry left with
// only path: (and no comments) goes back to one line.
func restyleEntry(key, entry *yaml.Node, indent int) {
	if entry.Style&yaml.FlowStyle != 0 {
		line, ok := flowEntryLine(key, entry)
		if ok && entry.LineComment != "" {
			line = strings.TrimSuffix(line, " "+entry.LineComment) // the width is the entry's, not its comment's
		}
		if !ok || indent+len(line) > entryWidth {
			entry.Style &^= yaml.FlowStyle
			if key.LineComment == "" {
				// "k: { … } # c" becomes "k: # c": the encoder puts a block
				// mapping's own line comment after its next key.
				key.LineComment, entry.LineComment = entry.LineComment, ""
			}
		}
		return
	}
	if len(entry.Content) == 2 && entry.Content[0].Value == "path" && !hasComments(entry) && key.LineComment == "" && key.FootComment == "" {
		if _, ok := flowEntryLine(key, entry); ok {
			entry.Style |= yaml.FlowStyle
		}
	}
}

// flowEntryLine renders "<name>: { k: v, … }" with any comment after it,
// the way AddProject writes an entry (the encoder would write {k: v}). ok
// is false when the entry can't be one line: a value spans lines, or a key
// or value carries a comment.
func flowEntryLine(key, entry *yaml.Node) (string, bool) {
	if key.LineComment != "" || key.FootComment != "" || entry.HeadComment != "" || entry.FootComment != "" {
		return "", false
	}
	parts := make([]string, 0, len(entry.Content)/2)
	for i := 0; i+1 < len(entry.Content); i += 2 {
		k, v := entry.Content[i], entry.Content[i+1]
		if hasComments(k) || hasComments(v) {
			return "", false
		}
		kt, ok1 := inlineYAML(k)
		vt, ok2 := inlineYAML(v)
		if !ok1 || !ok2 {
			return "", false
		}
		parts = append(parts, kt+": "+vt)
	}
	line := yamlScalar(key.Value) + ": { " + strings.Join(parts, ", ") + " }"
	if len(parts) == 0 {
		line = yamlScalar(key.Value) + ": {}" // as another machine's project is listed (web@orb: {})
	}
	if c := entry.LineComment; c != "" {
		line += " " + c
	}
	return line, true
}

// inlineYAML is n encoded on one line; ok is false if it takes more.
func inlineYAML(n *yaml.Node) (string, bool) {
	if n.Kind == yaml.AliasNode {
		return "*" + n.Value, true
	}
	if (n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode) && n.Style&yaml.FlowStyle == 0 && len(n.Content) > 0 {
		return "", false // a block list, even of one item ("- x")
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if err := enc.Encode(n); err != nil {
		return "", false
	}
	if err := enc.Close(); err != nil {
		return "", false
	}
	s := strings.TrimSuffix(buf.String(), "\n")
	if s == "" || strings.Contains(s, "\n") {
		return "", false
	}
	return s, true
}

func hasComments(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.HeadComment != "" || n.LineComment != "" || n.FootComment != "" {
		return true
	}
	for _, c := range n.Content {
		if hasComments(c) {
			return true
		}
	}
	return false
}

// spliceEntry rewrites only the lines of projects.Content[idx]'s entry in
// data, from its edited nodes: the key's line up to the next project (or
// the next top-level key), less the blank lines and comments at the
// project keys' indentation or less just before it, which belong to what
// follows. ok is false when projects: isn't a block mapping laid out that
// way.
func spliceEntry(data []byte, root, projects *yaml.Node, idx int) ([]byte, bool) {
	if projects.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	key, entry := projects.Content[idx], projects.Content[idx+1]
	text := string(data)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	lines := strings.SplitAfter(text, "\n")
	lines = lines[:len(lines)-1]
	start, end, indent := key.Line-1, len(lines), key.Column-1
	if idx+2 < len(projects.Content) {
		end = projects.Content[idx+2].Line - 1
	} else {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if resolve(root.Content[i+1]) == projects && i+2 < len(root.Content) {
				end = root.Content[i+2].Line - 1
			}
		}
	}
	if start < 0 || start >= end || end > len(lines) || indent < 0 || indent > len(lines[start]) || strings.TrimLeft(lines[start][:indent], " ") != "" {
		return nil, false
	}
	for end > start+1 {
		l := lines[end-1]
		trimmed := strings.TrimLeft(l, " ")
		if strings.TrimSpace(l) != "" && !(strings.HasPrefix(trimmed, "#") && len(l)-len(trimmed) <= indent) {
			break
		}
		end--
	}
	var fragment string
	if entry.Style&yaml.FlowStyle != 0 {
		line, ok := flowEntryLine(key, entry)
		if !ok {
			return nil, false
		}
		fragment = line + "\n"
	} else {
		k := *key
		k.HeadComment, k.FootComment = "", "" // the head comment's lines are kept as they are
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if enc.Encode(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{&k, entry}}) != nil || enc.Close() != nil {
			return nil, false
		}
		fragment = buf.String()
	}
	var b strings.Builder
	b.WriteString(strings.Join(lines[:start], ""))
	pad := strings.Repeat(" ", indent)
	for _, l := range strings.SplitAfter(fragment, "\n") {
		if strings.TrimSpace(l) != "" {
			b.WriteString(pad)
		}
		b.WriteString(l)
	}
	b.WriteString(strings.Join(lines[end:], ""))
	return []byte(b.String()), true
}

// sameYAML reports whether a and b are the same YAML, comments included,
// once both are re-encoded: the check that a text edit did what the node
// edit did.
func sameYAML(a, b []byte) bool {
	norm := func(data []byte) ([]byte, bool) {
		var doc yaml.Node
		if yaml.Unmarshal(data, &doc) != nil {
			return nil, false
		}
		out, err := encodeDoc(&doc)
		return out, err == nil
	}
	na, ok1 := norm(a)
	nb, ok2 := norm(b)
	return ok1 && ok2 && bytes.Equal(na, nb)
}

// setAuth writes auth.<harness> for each harness in want, keeping the
// entry's other harnesses; an empty HarnessAuth removes one, and auth:
// goes when none is left.
func setAuth(entry *yaml.Node, want map[string]HarnessAuth) bool {
	cur := Auth{}
	if n := resolve(mapValue(entry, "auth")); n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			h, v := n.Content[i].Value, resolve(n.Content[i+1])
			var ha HarnessAuth
			if m := resolve(mapValue(v, "mode")); m != nil {
				ha.Mode = m.Value
			}
			if k := resolve(mapValue(v, "api_key")); k != nil {
				if ref, err := parseSecretRef(k.Value); err == nil {
					ha.APIKey = ref
				}
			}
			if e := resolve(mapValue(v, "endpoint")); e != nil {
				ha.Endpoint = e.Value
			}
			cur[h] = ha
		}
	}
	for h, ha := range want {
		if ha.Mode == "" && ha.APIKey.Scheme == "" {
			delete(cur, h)
		} else {
			if ha.Endpoint == "" {
				ha.Endpoint = cur[h].Endpoint // the app doesn't set it: keep the file's
			}
			cur[h] = ha
		}
	}
	if len(cur) == 0 {
		return deleteMapKey(entry, "auth")
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	for _, h := range slices.Sorted(maps.Keys(cur)) {
		ha := cur[h]
		v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		if ha.APIKey.Scheme != "" {
			v.Content = append(v.Content, scalar("api_key"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ha.APIKey.String()})
		} else if ha.Mode != "" {
			v.Content = append(v.Content, scalar("mode"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ha.Mode})
		}
		if ha.Endpoint != "" {
			v.Content = append(v.Content, scalar("endpoint"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ha.Endpoint})
		}
		m.Content = append(m.Content, scalar(h), v)
	}
	return setNode(entry, "auth", m)
}
