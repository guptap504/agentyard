package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SetHost adds hosts.<h.Name> to mesh.yaml as one line: its url, and the
// agentyard command and home there when set. The rest of the file stays as
// it was. A host that's already there is replaced the same way only when
// its line can be found; otherwise the file is left alone and an error
// says to edit it.
func SetHost(path, home string, h Host) error {
	return lockedEdit(path, func() error { return setHost(path, home, h) })
}

func setHost(path, home string, h Host) error {
	if err := ValidName(h.Name); err != nil {
		return err
	}
	data, was, err := readMesh(path)
	if err != nil {
		return err
	}
	file := AbbrevPath(path, home)
	m, err := ParseMeshAt(path, data, home)
	if err != nil {
		return fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, file)
	}
	if m.NameUsed(h.Name) {
		return fmt.Errorf("%s is already an agent's name; give the host another", h.Name)
	}
	line, err := hostLine(h)
	if err != nil {
		return err
	}
	out, ok := []byte(nil), false
	if old := m.Host(h.Name); old != nil {
		out, ok = replaceLine(data, old.Line, h.Name, line)
		if !ok {
			return fmt.Errorf("hosts.%s is already in %s, over several lines: edit it there", h.Name, file)
		}
	} else if out, ok = insertSectionText(data, "hosts", line); !ok {
		// No hosts: yet (or an empty one): a new section after version:.
		out, ok = newSection(data, "hosts", line)
	}
	if !ok {
		return fmt.Errorf("couldn't add hosts.%s to %s: add it by hand: hosts:\n  %s", h.Name, file, line)
	}
	if _, err := ParseMesh(file, out, home); err != nil {
		return fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", file, err)
	}
	return replaceMesh(path, was, out)
}

// AllowHost lets the computer with id, which calls itself name, link to
// this machine, and returns the name it's known by here: another one if a
// different computer has that already. known: it says it was called name
// here before, so an entry from before ids is its own.
func AllowHost(path, home, name, id string, known bool) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	as := name
	err := lockedEdit(path, func() error {
		data, _, err := readMesh(path)
		if err != nil {
			return err
		}
		m, err := ParseMeshAt(path, data, home)
		if err != nil {
			return fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, AbbrevPath(path, home))
		}
		if id != "" {
			for _, h := range m.Hosts {
				if h.ID == id {
					as = h.Name
					return nil // it's known already
				}
			}
			free := func(n string) bool {
				h := m.Host(n)
				return h == nil && !m.NameUsed(n) || h != nil && h.ID == "" && known && n == name
			}
			for i := 2; !free(as); i++ {
				tail := "-" + strconv.Itoa(i)
				as = strings.TrimRight(name[:min(len(name), 40-len(tail))], "-") + tail
			}
		}
		h := Host{Name: as}
		if was := m.Host(as); was != nil {
			h = *was
		}
		if id != "" {
			h.ID = id
		}
		if was := m.Host(as); was != nil && was.ID == h.ID {
			return nil
		}
		return setHost(path, home, h)
	})
	return as, err
}

// hostLine is "<name>: { url: …, agentyard: … }\n", or "<name>: {}\n" for
// a host that dials in and is never dialled.
func hostLine(h Host) (string, error) {
	if h.URL == "" && h.Agentyard == "" && h.Home == "" && len(h.SSHArgs) == 0 && !h.NoAutostart && !h.ForwardLogin && h.ID == "" && h.As == "" {
		return h.Name + ": {}\n", nil
	}
	var parts []string
	add := func(k, v string) error {
		l, err := flowList([]string{v})
		if err != nil {
			return err
		}
		parts = append(parts, k+": "+l[1:len(l)-1])
		return nil
	}
	if h.URL != "" {
		if err := add("url", h.URL); err != nil {
			return "", err
		}
	}
	if h.Agentyard != "" {
		if err := add("agentyard", h.Agentyard); err != nil {
			return "", err
		}
	}
	if h.Home != "" {
		if err := add("home", h.Home); err != nil {
			return "", err
		}
	}
	if len(h.SSHArgs) > 0 {
		l, err := flowList(h.SSHArgs)
		if err != nil {
			return "", err
		}
		parts = append(parts, "ssh_args: "+l)
	}
	if h.NoAutostart {
		parts = append(parts, "autostart: false")
	}
	if h.ForwardLogin {
		parts = append(parts, "forward_login: true")
	}
	if h.As != "" {
		if err := add("as", h.As); err != nil {
			return "", err
		}
	}
	if h.ID != "" { // quoted: 123456 and 12e456 are ids too
		parts = append(parts, "id: "+strconv.Quote(h.ID))
	}
	return h.Name + ": { " + strings.Join(parts, ", ") + " }\n", nil
}

// flowList is "[a, b]" on one line: what YAML would read as something else
// in there is quoted.
func flowList(list []string) (string, error) {
	q := make([]string, len(list))
	for i, v := range list {
		var back []any
		if plain.MatchString(v) && yaml.Unmarshal([]byte("["+v+"]"), &back) == nil && len(back) == 1 && back[0] == any(v) {
			q[i] = v
			continue
		}
		b, err := json.Marshal(v) // which is YAML's double-quoted style too
		if err != nil {
			return "", err
		}
		q[i] = string(b)
	}
	return "[" + strings.Join(q, ", ") + "]", nil
}

var plain = regexp.MustCompile(`^[\w~/.@+=:%-]+$`)

// entryEnd is where the { … } in line ends, -1 when that isn't on it.
func entryEnd(line string) int {
	depth, quote := 0, byte(0)
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case quote == '"' && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && i > 0 && strings.IndexByte(" [{,", line[i-1]) >= 0:
			quote = c
		case c == '#' && i > 0 && line[i-1] == ' ':
			return -1
		case c == '{':
			depth++
		case c == '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// replaceLine swaps line n (1-based) for "<indent>" + text when it's a
// one-line "name: …" entry.
func replaceLine(data []byte, n int, name, text string) ([]byte, bool) {
	lines := strings.SplitAfter(string(data), "\n")
	if n < 1 || n > len(lines) {
		return nil, false
	}
	l := lines[n-1]
	trim := strings.TrimLeft(l, " ")
	end := entryEnd(trim)
	if !strings.HasPrefix(trim, name+":") || end < 0 {
		return nil, false
	}
	lines[n-1] = l[:len(l)-len(trim)] + strings.TrimSuffix(text, "\n") + trim[end:] // a comment behind it stays
	return []byte(strings.Join(lines, "")), true
}

// newSection inserts "<section>:\n  <line>" after the version: line (or
// at the top), followed by a blank line. A section that's there but empty
// ("projects: {}", as removing the last one leaves it, or "projects:") is
// filled instead.
func newSection(data []byte, section, line string) ([]byte, bool) {
	if out, ok := fillEmptySection(data, section, line); ok {
		return out, true
	}
	text := string(data)
	at := 0
	if i := strings.Index(text, "version:"); i == 0 || (i > 0 && text[i-1] == '\n') {
		if j := strings.IndexByte(text[i:], '\n'); j >= 0 {
			at = i + j + 1
		}
	}
	out := text[:at] + section + ":\n  " + line + "\n" + text[at:]
	if _, err := ParseMesh("mesh.yaml", []byte(out), "/"); err != nil {
		return nil, false
	}
	return []byte(out), true
}

// HostNameTaken says why an agent can't be called name: it's a machine's
// name in hosts: ("" = it isn't). civo@civo reads as one thing, and a name
// that means both a machine and an agent is a mix-up waiting to happen.
func (m *Mesh) HostNameTaken(name string) string {
	if m.Host(name) == nil {
		return ""
	}
	return fmt.Sprintf("%s is a machine's name in %s (hosts:): give the agent another, such as %s-app", name, m.File, name)
}

// fillEmptySection turns "<section>: {}" (or "<section>:" with nothing
// under it) into "<section>:\n  <line>", keeping a comment on that line.
// ok is false when the section isn't there or isn't empty.
func fillEmptySection(data []byte, section, line string) ([]byte, bool) {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, false
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Value != section || k.Column != 1 {
			continue
		}
		empty := (v.Kind == yaml.MappingNode && len(v.Content) == 0) || (v.Kind == yaml.ScalarNode && v.Tag == "!!null" && v.Value == "")
		if !empty || (v.Kind == yaml.MappingNode && v.Line != k.Line) {
			return nil, false
		}
		lines := strings.SplitAfter(string(data), "\n")
		comment := ""
		if v.LineComment != "" {
			comment = " " + v.LineComment
		} else if k.LineComment != "" {
			comment = " " + k.LineComment
		}
		lines[k.Line-1] = section + ":" + comment + "\n  " + line
		out := []byte(strings.Join(lines, ""))
		if _, err := ParseMesh("mesh.yaml", out, "/"); err != nil {
			return nil, false
		}
		return out, true
	}
	return nil, false
}

// RemoveHost takes hosts.<name> out of mesh.yaml, with everything here
// that names the agents there: their entries (x: { host: name }), peers
// lists and orchestrators' coordinates. It returns those places, besides
// hosts:. The other machine and its agents are left as they are.
func RemoveHost(path, home, name string) ([]string, error) {
	var refs []string
	err := editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		if m.Host(name) == nil {
			return fmt.Errorf("%s has no host named %s", m.File, name)
		}
		there := func(addr string) bool { return strings.HasSuffix(addr, "@"+name) }
		for _, o := range m.Orchestrators {
			if len(o.Coordinates) > 0 && !slices.ContainsFunc(o.Coordinates, func(a string) bool { return !there(a) }) {
				return fmt.Errorf("orchestrator %s coordinates only agents on %s: remove or change %s first", o.Name, name, o.Name)
			}
		}
		projects := resolve(mapValue(root, "projects"))
		for _, p := range m.Projects {
			if p.Host == name && deleteMapKey(projects, p.Key) {
				refs = append(refs, "projects."+p.Key)
			}
		}
		if orch := resolve(mapValue(root, "orchestrator")); orch != nil && orch.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(orch.Content); i += 2 {
				if removeFromSeqFunc(mapValue(orch.Content[i+1], "coordinates"), there) {
					refs = append(refs, "orchestrator."+orch.Content[i].Value+".coordinates")
				}
			}
		}
		if peers := resolve(mapValue(root, "peers")); peers != nil && peers.Kind == yaml.MappingNode {
			kept := peers.Content[:0]
			for i := 0; i+1 < len(peers.Content); i += 2 {
				k, v := peers.Content[i], peers.Content[i+1]
				if there(k.Value) {
					refs = append(refs, "peers."+k.Value)
					continue
				}
				if removeFromSeqFunc(v, there) {
					refs = append(refs, "peers."+k.Value)
				}
				kept = append(kept, k, v)
			}
			peers.Content = kept
		}
		hosts := resolve(mapValue(root, "hosts"))
		deleteMapKey(hosts, name)
		if hosts != nil && len(hosts.Content) == 0 {
			deleteMapKey(root, "hosts")
		}
		return nil
	})
	return refs, err
}

// removeFromSeqFunc drops the items of a sequence that match.
func removeFromSeqFunc(n *yaml.Node, match func(string) bool) bool {
	n = resolve(n)
	if n == nil || n.Kind != yaml.SequenceNode {
		return false
	}
	before := len(n.Content)
	n.Content = slices.DeleteFunc(n.Content, func(item *yaml.Node) bool { return match(resolve(item).Value) })
	return len(n.Content) != before
}

// AddRemoteProject declares an agent that runs on host, in its own
// mesh.yaml there, so this machine shows it and can reach it as name@host.
// It's written "<name>: { host: <host> }" under projects:, as it always
// was, unless another entry there has that key (this machine's own project
// of that name, or a third machine's): then "<name>@<host>: {}", which says
// the same. So a file changes its shape only when two agents share a name.
func AddRemoteProject(path, home, name, host string) error {
	return lockedEdit(path, func() error { return addRemoteProject(path, home, name, host) })
}

func addRemoteProject(path, home, name, host string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	data, was, err := readMesh(path)
	if err != nil {
		return err
	}
	file := AbbrevPath(path, home)
	m, err := ParseMeshAt(path, data, home)
	if err != nil {
		return fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, file)
	}
	at := Address{Name: name, Host: host}
	switch {
	case m.Host(host) == nil:
		return fmt.Errorf("%s has no host named %s", file, host)
	case m.ProjectAt(at) != nil:
		return nil // already declared
	case m.HostNameTaken(name) != "":
		return errors.New(m.HostNameTaken(name))
	}
	line := name + ": { host: " + host + " }\n"
	if m.keyed(name) != nil {
		line = at.String() + ": {}\n"
	}
	out, ok := insertSectionText(data, "projects", line)
	if !ok {
		out, ok = newSection(data, "projects", line)
	}
	if !ok {
		return fmt.Errorf("couldn't add %s to %s: add it by hand under projects:\n  %s", at, file, line)
	}
	if _, err := ParseMesh(file, out, home); err != nil {
		return fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", file, err)
	}
	return replaceMesh(path, was, out)
}

// rekeyLine gives the projects: entry on line (1-based) the key to in place
// of from, changing nothing else of the file: for the entry of another
// machine's project that has the bare key this machine's own project of
// that name needs. ok is false when the key isn't written plainly there.
func rekeyLine(data []byte, line int, from, to string) ([]byte, bool) {
	lines := strings.SplitAfter(string(data), "\n")
	if line < 1 || line > len(lines) {
		return nil, false
	}
	l := lines[line-1]
	body := strings.TrimLeft(l, " ")
	if !strings.HasPrefix(body, from+":") {
		return nil, false
	}
	lines[line-1] = l[:len(l)-len(body)] + to + body[len(from):]
	return []byte(strings.Join(lines, "")), true
}
