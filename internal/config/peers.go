package config

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// PeerChange is one direction of a peer edit.
type PeerChange struct {
	From, To string
	Changed  bool // false: it was already that way
}

func (c PeerChange) String() string { return c.From + " → " + c.To }

// Peer lets a message b (and b message a, unless oneWay) by adding to the
// peers: section of the mesh file at path. Names are agent names or
// addresses (name@host).
//
// A peers list written as one flow sequence (`frontend: [backend]`) is
// changed in place as text, and a new list is added as one line after the
// last one, so the rest of the file stays byte for byte as it was.
// Otherwise the edit goes through the node tree, which keeps comments.
func Peer(path, home, a, b string, oneWay bool) ([]PeerChange, error) {
	if ch, ok, err := orchestratorLink(path, home, a, b, oneWay, true); ok {
		return ch, err
	}
	return editPeers(path, home, a, b, oneWay, true)
}

// Unpeer takes b out of a's peers (and a out of b's, unless oneWay). A
// list left empty is removed.
func Unpeer(path, home, a, b string, oneWay bool) ([]PeerChange, error) {
	if ch, ok, err := orchestratorLink(path, home, a, b, oneWay, false); ok {
		return ch, err
	}
	return editPeers(path, home, a, b, oneWay, false)
}

// orchestratorLink is Peer and Unpeer with an orchestrator at either end:
// a link from one is its coordinates list. One goes only one way (an
// orchestrator takes tasks from you alone), so a both-ways link is the
// orchestrator's way, and a link to one from a project is refused. ok is
// false when neither end is an orchestrator.
func orchestratorLink(path, home, a, b string, oneWay, add bool) (ch []PeerChange, ok bool, err error) {
	m, lerr := LoadMesh(path, home)
	if lerr != nil {
		return nil, false, nil // editPeers says what's wrong
	}
	return m.orchestratorLink(a, b, oneWay, add, func(orch, project string) (bool, error) {
		return Coordinate(path, home, orch, project, add)
	})
}

func (m *Mesh) orchestratorLink(a, b string, oneWay, add bool, coordinate func(orch, project string) (bool, error)) (ch []PeerChange, ok bool, err error) {
	orch, project := a, b
	switch {
	case m.Orchestrator(a) != nil && m.Orchestrator(b) != nil:
		return nil, true, fmt.Errorf("%s and %s are both orchestrators: an orchestrator coordinates projects", a, b)
	case m.Orchestrator(a) != nil:
	case m.Orchestrator(b) != nil:
		if oneWay && add {
			return nil, true, fmt.Errorf("%s is an orchestrator: it takes tasks only from you, so %s can't send it any (link %s to %s instead)", b, a, b, a)
		}
		orch, project = b, a
	default:
		return nil, false, nil
	}
	changed, err := coordinate(orch, project)
	if err != nil {
		return nil, true, err
	}
	to := project
	if addrs, err := m.coordinateAddresses([]string{project}); err == nil {
		to = addrs[0]
	}
	return []PeerChange{{From: orch, To: to, Changed: changed}}, true, nil
}

func editPeers(path, home, a, b string, oneWay, add bool) (ch []PeerChange, err error) {
	err = lockedEdit(path, func() error {
		ch, err = editPeersLocked(path, home, a, b, oneWay, add)
		return err
	})
	return ch, err
}

func editPeersLocked(path, home, a, b string, oneWay, add bool) ([]PeerChange, error) {
	data, err := readEdited(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no mesh yet (%s doesn't exist): agentyard add <path> first", AbbrevPath(path, home))
	}
	if err != nil {
		return nil, err
	}
	was, file := data, AbbrevPath(path, home)
	m, err := ParseMeshAt(path, data, home)
	if err != nil {
		return nil, fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, file)
	}
	from, err := m.peerAddress(a)
	if err != nil {
		return nil, err
	}
	to, err := m.peerAddress(b)
	if err != nil {
		return nil, err
	}
	if from == to {
		return nil, fmt.Errorf("an agent can't be its own peer")
	}
	pairs := [][2]string{{from, to}}
	if !oneWay {
		pairs = append(pairs, [2]string{to, from})
	}
	var changes []PeerChange
	for _, p := range pairs {
		has := contains(m.Peers[p[0]], p[1])
		changes = append(changes, PeerChange{From: p[0], To: p[1], Changed: has != add})
	}
	for _, c := range changes {
		if !c.Changed {
			continue
		}
		list := m.Peers[c.From]
		if add {
			list = append(append([]string{}, list...), c.To)
		} else {
			list = without(list, c.To)
		}
		out, ok := setPeersText(data, c.From, list)
		if ok {
			if m2, err := ParseMesh(file, out, home); err == nil && equalStrings(m2.Peers[c.From], list) {
				data, m = out, m2
				continue
			}
		}
		if data, err = editPeersNode(file, home, data, c.From, list); err != nil {
			return nil, err
		}
		if m, err = ParseMeshAt(path, data, home); err != nil {
			return nil, fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", file, err)
		}
	}
	for _, c := range changes {
		if c.Changed {
			return changes, replaceMesh(path, was, data)
		}
	}
	return changes, nil
}

// peerAddress checks that s names an agent that may have a peers entry.
func (m *Mesh) peerAddress(s string) (string, error) {
	a, err := m.lookupAddress(s)
	if err != nil {
		if strings.HasPrefix(err.Error(), "unknown agent") {
			return "", m.NoAgent(s)
		}
		return "", err
	}
	if a.Host == "" && m.Orchestrator(a.Name) != nil {
		return "", fmt.Errorf("%s is an orchestrator: it may message the projects in its coordinates list (edit orchestrator.%s.coordinates in %s)", a.Name, a.Name, m.File)
	}
	return a.String(), nil
}

// setPeersText sets peers.<from> to list by editing text: a one-line flow
// sequence is rewritten in place (its line is removed when list is empty
// and nothing else is on it); a missing key is added as one line after the
// last peers entry.
func setPeersText(data []byte, from string, list []string) ([]byte, bool) {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil, false
	}
	peers := resolve(mapValue(doc.Content[0], "peers"))
	if peers == nil || isNull(peers) {
		if len(list) == 0 {
			return data, true
		}
		if mapValue(doc.Content[0], "peers") != nil {
			return nil, false // "peers:" with no value: let the node edit fill it
		}
		text := string(data)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return []byte(text + "peers:\n  " + flowLine(from, list)), true
	}
	if peers.Kind != yaml.MappingNode {
		return nil, false
	}
	var key, val *yaml.Node
	for i := 0; i+1 < len(peers.Content); i += 2 {
		if peers.Content[i].Value == from {
			key, val = peers.Content[i], peers.Content[i+1]
		}
	}
	if key == nil {
		if len(list) == 0 {
			return data, true
		}
		return insertSectionText(data, "peers", flowLine(from, list))
	}
	if val.Kind != yaml.SequenceNode || val.Style&yaml.FlowStyle == 0 {
		return nil, false
	}
	lines := strings.SplitAfter(string(data), "\n")
	i := val.Line - 1
	if i < 0 || i >= len(lines) {
		return nil, false
	}
	line := lines[i]
	open := val.Column - 1
	if open >= len(line) || line[open] != '[' {
		return nil, false
	}
	closeAt := strings.IndexByte(line[open:], ']')
	if closeAt < 0 {
		return nil, false // the sequence spans lines
	}
	closeAt += open
	if len(list) == 0 && key.Line == val.Line && strings.TrimSpace(line[closeAt+1:]) == "" {
		lines[i] = "" // the whole line was "  from: [x]"
	} else {
		items := make([]string, len(list))
		for j, it := range list {
			items[j] = yamlScalar(it)
		}
		lines[i] = line[:open] + "[" + strings.Join(items, ", ") + "]" + line[closeAt+1:]
	}
	return []byte(strings.Join(lines, "")), true
}

func flowLine(key string, list []string) string {
	items := make([]string, len(list))
	for i, it := range list {
		items[i] = yamlScalar(it)
	}
	return yamlScalar(key) + ": [" + strings.Join(items, ", ") + "]\n"
}

// yamlScalar is s as a YAML scalar, quoted only when it has to be.
func yamlScalar(s string) string {
	b, err := yaml.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%q", s)
	}
	return strings.TrimSpace(string(b))
}

// editPeersNode sets peers.<from> to list through the node tree.
func editPeersNode(file, home string, data []byte, from string, list []string) ([]byte, error) {
	var out []byte
	err := editNodes(file, home, data, func(root *yaml.Node) error {
		peers := mapValue(root, "peers")
		if peers == nil || isNull(peers) {
			peers = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(root, "peers", peers)
		}
		peers = resolve(peers)
		if len(list) == 0 {
			deleteMapKey(peers, from)
			return nil
		}
		if v := mapValue(peers, from); v != nil && resolve(v).Kind == yaml.SequenceNode {
			seq := resolve(v)
			old := seq.Content // the items that stay keep their comments
			seq.Content = nil
			for _, it := range seqNode(list, 0).Content {
				for _, o := range old {
					if resolve(o).Value == it.Value {
						it = o
						break
					}
				}
				seq.Content = append(seq.Content, it)
			}
			return nil
		}
		setMapValue(peers, from, seqNode(list, yaml.FlowStyle))
		return nil
	}, &out)
	return out, err
}

// editNodes applies fn to data's node tree and returns the re-encoded text
// (not written; the caller validates and writes).
func editNodes(file, home string, data []byte, fn func(root *yaml.Node) error, out *[]byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || isNull(doc.Content[0]) {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if err := fn(resolve(doc.Content[0])); err != nil {
		return err
	}
	b, err := encodeDoc(&doc)
	if err != nil {
		return err
	}
	*out = b
	return nil
}

// SetEntryLists replaces the toolchain lists (init and layers, when init
// is true) and the egress list of project name's entry in the mesh file
// (an empty list removes the key), with optional comments as in Entry. A one-line flow entry becomes a
// block entry. The edit goes through the node tree, so comments survive
// but spacing inside flow mappings is normalised.
func SetEntryLists(path, home, name string, e Entry, init, egress bool) error {
	return editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		p := m.Project(name)
		if p == nil {
			return m.NoAgent(name)
		}
		entry := resolve(mapValue(resolve(mapValue(root, "projects")), p.Key))
		if entry == nil || entry.Kind != yaml.MappingNode {
			return fmt.Errorf("projects.%s in %s isn't a mapping", name, m.File)
		}
		set := func(key string, items []string, style yaml.Style, head, line string) {
			if len(items) == 0 {
				deleteMapKey(entry, key)
				return
			}
			v := seqNode(items, style)
			v.LineComment = line
			for i := 0; i+1 < len(entry.Content); i += 2 {
				if entry.Content[i].Value == key {
					if head != "" {
						entry.Content[i].HeadComment = head
					}
					entry.Content[i+1] = v
					return
				}
			}
			k := scalar(key)
			k.HeadComment = head
			entry.Content = append(entry.Content, k, v)
		}
		if init {
			set("init", e.Init, 0, e.InitComment, "")
			set("layers", e.Layers, yaml.FlowStyle, e.LayersComment, "")
		}
		if egress {
			set("egress", e.Egress, yaml.FlowStyle, "", e.EgressComment)
		}
		if mapValue(entry, "init") != nil {
			entry.Style = 0 // a block list can't live in a flow mapping
		}
		return nil
	})
}

// CheckAgent returns nil if s names an agent in the mesh (written with the
// right host), else an error that lists the agents there are.
func (m *Mesh) CheckAgent(s string) error {
	if a, err := ParseAddress(s); err == nil && a.Sub != "" {
		// Another machine's subagents are in its mesh.yaml, not in this one.
		if m.Subagent(a) == nil && (a.Host == "" || m.ProjectAt(a.Main()) == nil) {
			return m.NoAgent(s)
		}
		return nil
	}
	if _, err := m.lookupAddress(s); err != nil {
		if strings.HasPrefix(err.Error(), "unknown agent") {
			return m.NoAgent(s)
		}
		return fmt.Errorf("no agent %q: %v", s, err)
	}
	return nil
}

// NoAgent is the error for a name that isn't in the mesh: it lists the
// agents there are, and suggests the closest one.
func (m *Mesh) NoAgent(name string) error {
	var names []string
	for _, p := range m.Projects {
		names = append(names, p.Address().String())
		names = append(names, m.subAddresses(p.Address().String())...)
	}
	for _, o := range m.Folderless {
		names = append(append(names, o.Name), m.subAddresses(o.Name)...)
	}
	slices.Sort(names)
	if len(names) == 0 {
		return fmt.Errorf("no agent %q: the mesh is empty (add one with agentyard add <path>)", name)
	}
	msg := fmt.Sprintf("no agent %q (agents: %s; see agentyard list)", name, strings.Join(names, ", "))
	base, _, _ := strings.Cut(name, "@")
	if c := closest(base, names); c != "" && c != name {
		msg += fmt.Sprintf("\ndid you mean %s?", c)
	}
	return errors.New(msg)
}

func without(list []string, s string) []string {
	var out []string
	for _, v := range list {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// AllowThere is what another machine's mesh.yaml must say for it to allow
// links with this one's agents, by lines: a task between two machines
// needs both to. self is this machine's name there; each link is from an
// address to another, one of them on host. An agent of this machine is
// listed there as "name: { host: self }", or as "name@self: {}" where that
// machine has an agent of the same name, whose key that is: theirs are the
// agents it's known to have, besides those in links.
func AllowThere(self, host string, theirs []string, links ...[2]string) string {
	there := func(addr string) string { return AddressThere(self, host, addr) }
	var ours, froms []string
	to := map[string][]string{}
	for _, l := range links {
		for _, addr := range l {
			switch a, err := ParseAddress(addr); {
			case err != nil:
			case a.Host == "" && !slices.Contains(ours, a.Name):
				ours = append(ours, a.Name)
			case a.Host == host:
				theirs = append(theirs, a.Name)
			}
		}
		from := there(l[0])
		if to[from] == nil {
			froms = append(froms, from)
		}
		to[from] = append(to[from], there(l[1]))
	}
	for i, n := range ours {
		if slices.Contains(theirs, n) {
			ours[i] = n + "@" + self + ": {}"
		} else {
			ours[i] = n + ": { host: " + self + " }"
		}
	}
	for i, f := range froms {
		froms[i] = f + ": [" + strings.Join(to[f], ", ") + "]"
	}
	var out []string
	if len(ours) > 0 {
		out = append(out, "projects: { "+strings.Join(ours, ", ")+" }")
	}
	return strings.Join(append(out, "peers: { "+strings.Join(froms, ", ")+" }"), "\n")
}

// AddressThere is what host calls the agent that's addr here, with self
// this machine's name there.
func AddressThere(self, host, addr string) string {
	a, err := ParseAddress(addr)
	switch {
	case err != nil:
		return addr
	case a.Host == host:
		a.Host = ""
		return a.String()
	case a.Host == "":
		a.Host = self
		return a.String()
	}
	return addr
}
