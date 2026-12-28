package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

// Edits to mesh.yaml go through yaml.v3 nodes, so comments and the order of
// keys survive. Spacing inside flow mappings is normalised and indentation
// becomes two spaces. Every edit is validated before it's written, and the
// write is atomic (temp file + rename), so a failed edit leaves the file as
// it was.

// AddProject registers the folder dir as project name in the mesh file at
// path, creating the file if it doesn't exist. dir must be absolute.
//
// When projects: is an ordinary block mapping, the new entry is inserted as
// one line of text after the last project, so the rest of the file stays
// byte for byte as it was. Otherwise the edit goes through the node tree.
func AddProject(path, home, name, dir string) error {
	return AddProjectEntry(path, home, name, dir, Entry{})
}

// SameFolder says whether two paths of this machine are one folder: written
// the same, or by another case or a symlink.
func SameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// Entry is what AddProjectEntry writes into a new project's entry besides
// its path: list keys that add to the repo spec's (PLAN.md §8 "Spec
// rules"), each with an optional comment ("# …" lines above the key, a
// line comment after the value).
type Entry struct {
	Harness       string // harness: (empty = the mesh default)
	Model         string // model: (empty = the harness default)
	Init          []string
	InitComment   string   // above init:, e.g. "# toolchain detected by agentyard add"
	Layers        []string // layers: tool layers (name@version)
	LayersComment string   // above layers:
	Egress        []string
	EgressComment string // after the egress list, e.g. "# runtime: Go module downloads"
	Isolation     string // isolation: (empty = the machine's best)
	// Auth is auth.<harness>.mode for the entry's harness (claude when
	// Harness is empty); empty = its default.
	Auth string
}

func (e Entry) empty() bool {
	return e.Harness == "" && e.Model == "" && len(e.Init) == 0 && len(e.Layers) == 0 && len(e.Egress) == 0 && e.Isolation == "" && e.Auth == ""
}

// node is the entry as a mapping: { path: … } in flow style when it has
// nothing else, else a block mapping.
func (e Entry) node(shown string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar("path"), scalar(shown)}}
	if e.empty() {
		n.Style = yaml.FlowStyle
		return n
	}
	if e.Harness != "" {
		n.Content = append(n.Content, scalar("harness"), scalar(e.Harness))
	}
	if e.Model != "" {
		n.Content = append(n.Content, scalar("model"), scalar(e.Model))
	}
	if e.Isolation != "" {
		n.Content = append(n.Content, scalar("isolation"), scalar(e.Isolation))
	}
	if e.Auth != "" {
		h := e.Harness
		if h == "" {
			h = harness.DefaultName()
		}
		mode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: []*yaml.Node{scalar("mode"), scalar(e.Auth)}}
		auth := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: []*yaml.Node{scalar(h), mode}}
		n.Content = append(n.Content, scalar("auth"), auth)
	}
	if len(e.Init) > 0 {
		k := scalar("init")
		k.HeadComment = e.InitComment
		n.Content = append(n.Content, k, seqNode(e.Init, 0))
	}
	if len(e.Layers) > 0 {
		k := scalar("layers")
		k.HeadComment = e.LayersComment
		n.Content = append(n.Content, k, seqNode(e.Layers, yaml.FlowStyle))
	}
	if len(e.Egress) > 0 {
		v := seqNode(e.Egress, yaml.FlowStyle)
		v.LineComment = e.EgressComment
		n.Content = append(n.Content, scalar("egress"), v)
	}
	return n
}

func seqNode(items []string, style yaml.Style) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: style}
	for _, it := range items {
		n.Content = append(n.Content, scalar(it))
	}
	return n
}

// entryText renders "<name>: <entry>" as unindented YAML text.
func entryText(name string, entry *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	doc := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar(name), entry}}
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// AddProjectEntry is AddProject with more keys in the new entry. With an
// empty Entry it writes the one-line "<name>: { path: … }"; otherwise a
// block entry, inserted as text the same way.
func AddProjectEntry(path, home, name, dir string, e Entry) error {
	return lockedEdit(path, func() error { return addProjectEntry(path, home, name, dir, e) })
}

// AddPeeredProject is AddProjectEntry, with links both ways to peers: all of
// it, or nothing when some of it can't be.
func AddPeeredProject(path, home, name, dir string, e Entry, peers []string) error {
	return batch(path, func() error {
		if err := addProjectEntry(path, home, name, dir, e); err != nil {
			return err
		}
		for _, p := range peers {
			data, err := readEdited(path)
			if err != nil {
				return err
			}
			m, err := ParseMeshAt(path, data, home)
			if err != nil {
				return err
			}
			_, linked, err := m.orchestratorLink(name, p, false, true, func(orch, project string) (changed bool, err error) {
				return changed, editMeshLocked(path, home, coordinate(orch, project, true, &changed))
			})
			if !linked {
				_, err = editPeersLocked(path, home, name, p, false, true)
			}
			if err != nil {
				return fmt.Errorf("nothing was added, since %s can't be peered with %s: %w", name, p, err)
			}
		}
		return nil
	})
}

func addProjectEntry(path, home, name, dir string, e Entry) error {
	if err := NewName(name); err != nil {
		return err
	}
	check := func(m *Mesh) error {
		if m.agentNamed(name) { // on this machine: another's may have the name
			return fmt.Errorf("%s is already an agent on this machine (pick another name with --name)", name)
		}
		if why := m.HostNameTaken(name); why != "" {
			return errors.New(why)
		}
		for _, p := range m.Projects {
			if p.Host == "" && SameFolder(p.Path, dir) {
				return fmt.Errorf("%s is already registered as %s", AbbrevPath(dir, home), p.Name)
			}
		}
		return nil
	}
	shown := AbbrevPath(dir, home)
	fragment := ""
	if !e.empty() {
		var err error
		if fragment, err = entryText(name, e.node(shown)); err != nil {
			return err
		}
	}
	insert := func(data []byte) ([]byte, bool) {
		if fragment == "" {
			return insertProjectLine(data, name, shown)
		}
		return insertSectionText(data, "projects", fragment)
	}
	data, err := readEdited(path)
	if errors.Is(err, fs.ErrNotExist) {
		data = []byte("version: 1\nprojects:\n")
		out, ok := projectLine(data, len(data), "  ", name, shown)
		if fragment != "" {
			out, ok = insertText(data, len(data), "  ", fragment)
		}
		if ok {
			return replaceMesh(path, nil, out)
		}
	}
	if err == nil {
		file := AbbrevPath(path, home)
		if m, err := ParseMeshAt(path, data, home); err == nil {
			if err := check(m); err != nil {
				return err
			}
			// Another machine's project written "name: { host: h }" has the
			// key this one needs: it becomes name@h, which says the same.
			text, ok := data, true
			if q := m.keyed(name); q != nil {
				text, ok = rekeyLine(data, q.Line, name, q.Address().String())
			}
			if ok {
				if out, ok := insert(text); ok {
					if _, err := ParseMesh(file, out, home); err == nil {
						return replaceMesh(path, data, out)
					}
				}
			}
		}
	}
	return editMeshLocked(path, home, func(m *Mesh, root *yaml.Node) error {
		if err := check(m); err != nil {
			return err
		}
		if q := m.keyed(name); q != nil {
			if i := keyIndex(resolve(mapValue(root, "projects")), name); i >= 0 {
				resolve(mapValue(root, "projects")).Content[i].Value = q.Address().String()
			}
		}
		projects := mapValue(root, "projects")
		if projects == nil || isNull(projects) {
			projects = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(root, "projects", projects)
		}
		projects = resolve(projects)
		if len(projects.Content) == 0 {
			projects.Style = 0 // "projects: {}" becomes a block mapping
		}
		projects.Content = append(projects.Content, scalar(name), e.node(shown))
		return nil
	})
}

// insertProjectLine adds "<name>: { path: <path> }" after the last line of
// a block-style, non-empty projects: mapping. ok is false when the file
// isn't shaped that way.
func insertProjectLine(data []byte, name, path string) ([]byte, bool) {
	value, err := yaml.Marshal(path)
	if err != nil {
		return nil, false
	}
	return insertSectionText(data, "projects", fmt.Sprintf("%s: { path: %s }\n", name, strings.TrimSpace(string(value))))
}

// insertSectionText adds fragment (unindented YAML, one or more lines,
// ending in a newline) after the last entry of the block-style, non-empty
// mapping under the root key section, indented like its entries, and checks
// that the result still parses as a mesh. ok is false when the file isn't
// shaped that way.
func insertSectionText(data []byte, section, fragment string) ([]byte, bool) {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil, false
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, false
	}
	next := 0 // line of the root key after the section, 0 if none
	var sec *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if sec != nil {
			next = root.Content[i].Line
			break
		}
		if root.Content[i].Value == section {
			sec = root.Content[i+1]
		}
	}
	if sec == nil || sec.Kind != yaml.MappingNode || sec.Style&yaml.FlowStyle != 0 || len(sec.Content) == 0 {
		return nil, false
	}
	text := string(data)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	lines := strings.SplitAfter(text, "\n")
	lines = lines[:len(lines)-1] // SplitAfter leaves an empty last element
	end := len(lines)            // insert after this many lines
	if next > 0 {
		end = next - 1
	}
	for i := sec.Content[0].Line; i < end; i++ {
		// "..." or "---" ends the document: what follows it isn't read.
		if l := strings.TrimRight(lines[i], " \t\r\n"); l == "..." || l == "---" || strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "... ") {
			end = i
		}
	}
	// Blank lines and unindented comments just before the next key belong
	// to that key, not to this section.
	for end > sec.Content[0].Line && (strings.TrimSpace(lines[end-1]) == "" || strings.HasPrefix(lines[end-1], "#")) {
		end--
	}
	text = strings.Join(lines, "")
	offset := len(strings.Join(lines[:end], ""))
	return insertText([]byte(text), offset, strings.Repeat(" ", sec.Content[0].Column-1), fragment)
}

// projectLine inserts "<indent><name>: { path: <path> }" at offset and
// checks that the result still parses as a mesh.
func projectLine(data []byte, offset int, indent, name, path string) ([]byte, bool) {
	value, err := yaml.Marshal(path)
	if err != nil {
		return nil, false
	}
	return insertText(data, offset, indent, fmt.Sprintf("%s: { path: %s }\n", name, strings.TrimSpace(string(value))))
}

// insertText inserts fragment at offset with every line indented, and
// checks that the result still parses as a mesh.
func insertText(data []byte, offset int, indent, fragment string) ([]byte, bool) {
	var b strings.Builder
	for _, l := range strings.SplitAfter(fragment, "\n") {
		if l == "" {
			continue
		}
		if strings.TrimSpace(l) != "" {
			b.WriteString(indent)
		}
		b.WriteString(l)
	}
	out := string(data[:offset]) + b.String() + string(data[offset:])
	if _, err := ParseMesh("mesh.yaml", []byte(out), "/"); err != nil {
		return nil, false
	}
	return []byte(out), true
}

// RemoveProject unregisters the project at addr (a bare name is this
// machine's; another machine's is name@host, and only its entry here goes)
// and removes it from every peers list, reads list and orchestrator's
// coordinates. It returns the places it was removed from, besides
// projects:. Another project of the same name, on another machine, stays
// as it is.
func RemoveProject(path, home, addr string) ([]string, error) {
	var refs []string
	err := editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		at, err := ParseAddress(addr)
		if err != nil {
			return m.NoAgent(addr)
		}
		p := m.ProjectAt(at)
		if p == nil {
			if at.Host == "" && m.Orchestrator(at.Name) != nil {
				return fmt.Errorf("%s is an orchestrator, not a project: edit %s to remove it", addr, m.File)
			}
			if where, write := m.Meant(at.Name); where != "" { // it's on another machine than the one written
				return fmt.Errorf("no agent %q: %s is %s, so write %s", addr, at.Name, where, write)
			}
			return m.NoAgent(addr)
		}
		addr := p.Address().String()
		projects := resolve(mapValue(root, "projects"))
		deleteMapKey(projects, p.Key)
		for i := 0; p.Host == "" && i+1 < len(projects.Content); i += 2 { // reads name this machine's projects only
			other := projects.Content[i].Value
			if removeFromSeq(mapValue(projects.Content[i+1], "reads"), p.Name) {
				refs = append(refs, "projects."+other+".reads")
			}
		}
		if orch := resolve(mapValue(root, "orchestrator")); orch != nil && orch.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(orch.Content); i += 2 {
				if removeFromSeq(mapValue(orch.Content[i+1], "coordinates"), addr) {
					refs = append(refs, "orchestrator."+orch.Content[i].Value+".coordinates")
				}
			}
		}
		if peers := resolve(mapValue(root, "peers")); peers != nil && peers.Kind == yaml.MappingNode {
			if deleteMapKey(peers, addr) {
				refs = append(refs, "peers."+addr)
			}
			for i := 0; i+1 < len(peers.Content); i += 2 {
				if removeFromSeq(peers.Content[i+1], addr) {
					refs = append(refs, "peers."+peers.Content[i].Value)
				}
			}
		}
		return nil
	})
	return refs, err
}

// editMesh loads the mesh file, refuses to edit an invalid one, applies fn
// to its node tree, validates the result and writes it atomically.
func editMesh(path, home string, fn func(m *Mesh, root *yaml.Node) error) error {
	return lockedEdit(path, func() error { return editMeshLocked(path, home, fn) })
}

// editMeshLocked is editMesh inside a lockedEdit.
func editMeshLocked(path, home string, fn func(m *Mesh, root *yaml.Node) error) error {
	data, was, err := readMesh(path)
	if err != nil {
		return err
	}
	file := AbbrevPath(path, home)
	m, err := ParseMeshAt(path, data, home)
	if err != nil {
		return fmt.Errorf("%w\n(fix %s before editing it with agentyard)", err, file)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || isNull(doc.Content[0]) {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := resolve(doc.Content[0])
	if err := fn(m, root); err != nil {
		return err
	}
	out, err := encodeDoc(&doc)
	if err != nil {
		return err
	}
	if _, err := ParseMesh(file, out, home); err != nil {
		return fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", file, err)
	}
	return replaceMesh(path, was, out)
}

// encodeDoc writes a node tree back out with two-space indentation.
func encodeDoc(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteFileAtomic replaces path's contents in one step: it writes a temp
// file in the same directory, syncs it and renames it over path. It keeps an
// existing file's permissions (new files get 0600) and writes through a
// symlink to its target rather than replacing the link.
//
// It is not sys.WriteAtomic, which sets the mode it is given, replaces a
// link, and renames inside an os.Root: on Windows that is another call
// than the os.Rename here, and may treat a mesh.yaml that an editor has
// open differently.
func WriteFileAtomic(path string, data []byte) error {
	return writeFileAtomicIf(path, data, func() error { return nil })
}

// writeFileAtomicIf is WriteFileAtomic unless ok, asked once the new file is
// ready to take path's place, returns an error.
func writeFileAtomicIf(path string, data []byte, ok func() error) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return sys.ReplaceFileIf(tmp, path, ok)
}

func scalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func setMapValue(n *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content[i+1] = v
			return
		}
	}
	n.Content = append(n.Content, scalar(key), v)
}

func deleteMapKey(n *yaml.Node, key string) bool {
	if n == nil {
		return false
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = append(n.Content[:i], n.Content[i+2:]...)
			return true
		}
	}
	return false
}

func removeFromSeq(n *yaml.Node, value string) bool {
	n = resolve(n)
	if n == nil || n.Kind != yaml.SequenceNode {
		return false
	}
	removed := false
	kept := n.Content[:0]
	for _, item := range n.Content {
		if resolve(item).Value == value {
			removed = true
			continue
		}
		kept = append(kept, item)
	}
	n.Content = kept
	return removed
}

// EntryText is the mesh.yaml entry AddProjectEntry writes for name at dir,
// for showing before it's written.
func EntryText(home, name, dir string, e Entry) (string, error) {
	return entryText(name, e.node(AbbrevPath(dir, home)))
}
