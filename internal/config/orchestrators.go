package config

import (
	"errors"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"
)

// OrchestratorEntry is what SetOrchestrator writes for an orchestrator, or a
// scratch agent: the agents it coordinates and the settings it doesn't share with the
// mesh's defaults. Empty strings leave a key as it is (or out, when new).
type OrchestratorEntry struct {
	Scratch      bool     // it's a scratch agent, which coordinates none
	Coordinates  []string // project addresses, name or name@host
	Harness      string
	Model        string
	Isolation    string
	Description  string
	Instructions string
	Auth         map[string]HarnessAuth // by harness, as Update.Auth
	New          bool                   // refuse one that exists, rather than update it
}

// SetOrchestrator adds orchestrator name, or updates it: its coordinates
// are replaced when e.Coordinates is non-empty, and each non-empty setting
// is written. The name must not be an agent's already.
func SetOrchestrator(path, home, name string, e OrchestratorEntry) error {
	if err := ValidName(name); err != nil {
		return fmt.Errorf("%s %q: %v", whatIs(e.Scratch), name, err)
	}
	what := whatIs(e.Scratch)
	if e.Scratch && len(e.Coordinates) > 0 {
		return fmt.Errorf("%s would be a scratch agent: only an orchestrator coordinates others", name)
	}
	return editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		o := m.WithoutFolder(name)
		if o == nil && m.agentNamed(name) {
			return fmt.Errorf("%s is already a project's name: pick another for the %s", name, what)
		}
		if o == nil {
			if err := NewName(name); err != nil {
				return fmt.Errorf("%s %v", what, err)
			}
		}
		if o != nil && (e.New || o.Scratch != e.Scratch) {
			return fmt.Errorf("there's %s %s already", map[bool]string{true: "a scratch agent", false: "an orchestrator"}[o.Scratch], name)
		}
		if why := m.HostNameTaken(name); o == nil && why != "" {
			return errors.New(why)
		}
		coords, err := m.coordinateAddresses(e.Coordinates)
		if err != nil {
			return err
		}
		orch := folderlessSection(root, e.Scratch)
		entry := resolve(mapValue(orch, name))
		if entry == nil || entry.Kind != yaml.MappingNode {
			entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(orch, name, entry)
		}
		entry.Style = 0
		if !e.Scratch && (len(coords) > 0 || o == nil) { // a new one may have none yet
			setMapValue(entry, "coordinates", seqNode(coords, yaml.FlowStyle))
		}
		for _, kv := range [][2]string{{"description", e.Description}, {"harness", e.Harness}, {"model", e.Model}, {"isolation", e.Isolation}, {"instructions", e.Instructions}} {
			if kv[1] != "" {
				setMapValue(entry, kv[0], scalar(kv[1]))
			}
		}
		if len(e.Auth) > 0 {
			setAuth(entry, e.Auth)
		}
		return nil
	})
}

// SetAuth sets how name (a project here, or an orchestrator) signs in to
// harness, and nothing else of its entry.
func SetAuth(path, home, name, harness string, a HarnessAuth) error {
	return UpdateProject(path, home, name, ProjectUpdate{Auth: map[string]HarnessAuth{harness: a}})
}

// RemoveFolderless takes an orchestrator or a scratch agent out of the mesh
// file, and returns the places that named it, as RemoveProject does.
func RemoveFolderless(path, home, name string) (refs []string, err error) {
	err = editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		o := m.WithoutFolder(name)
		if o == nil {
			return fmt.Errorf("no orchestrator or scratch agent %q in %s", name, m.File)
		}
		takeFolderless(root, name, o.Scratch)
		refs = dropLinks(root, name)
		return nil
	})
	return refs, err
}

// takeFolderless takes an entry out of its section, and the section when it's
// the last; it's the entry's two nodes.
func takeFolderless(root *yaml.Node, name string, scratch bool) (key, entry *yaml.Node) {
	in := folderlessSection(root, scratch)
	if i := keyIndex(in, name); i >= 0 {
		key, entry = in.Content[i], in.Content[i+1]
	}
	deleteMapKey(in, name)
	if len(in.Content) == 0 {
		deleteMapKey(root, sectionOf(scratch))
	}
	return key, entry
}

// dropLinks takes the agent at addr out of every orchestrator's coordinates
// and every peers list, its own too, and returns those places.
func dropLinks(root *yaml.Node, addr string) (refs []string) {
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
	return refs
}

// Coordinate adds project to orchestrator name's coordinates, or with
// add false takes it out. It reports whether anything changed.
func Coordinate(path, home, name, project string, add bool) (bool, error) {
	changed := false
	err := editMesh(path, home, coordinate(name, project, add, &changed))
	return changed && err == nil, err
}

func coordinate(name, project string, add bool, changed *bool) func(m *Mesh, root *yaml.Node) error {
	return func(m *Mesh, root *yaml.Node) error {
		o := m.Orchestrator(name)
		if o == nil {
			return fmt.Errorf("no orchestrator %q in %s", name, m.File)
		}
		addrs, err := m.coordinateAddresses([]string{project})
		if err != nil {
			return err
		}
		addr := addrs[0]
		list := slices.Clone(o.Coordinates)
		switch has := slices.Contains(list, addr); {
		case add && has, !add && !has:
			return nil
		case add:
			list = append(list, addr)
		default:
			list = without(list, addr)
		}
		*changed = true
		entry := resolve(mapValue(folderlessSection(root, false), name))
		setMapValue(entry, "coordinates", seqNode(list, yaml.FlowStyle))
		return nil
	}
}

// coordinateAddresses resolves names to project addresses for an
// orchestrator's coordinates.
func (m *Mesh) coordinateAddresses(names []string) ([]string, error) {
	var out []string
	for _, s := range names {
		a, err := m.lookupAddress(s)
		if err != nil {
			return nil, m.NoAgent(s)
		}
		if !m.coordinable(a) {
			return nil, fmt.Errorf("%s isn't a project or a scratch agent: an orchestrator coordinates those", s)
		}
		if !slices.Contains(out, a.String()) {
			out = append(out, a.String())
		}
	}
	return out, nil
}

// sectionOf is the section of mesh.yaml with the scratch agents, or the
// orchestrators.
func sectionOf(scratch bool) string {
	if scratch {
		return "scratch"
	}
	return "orchestrator"
}

func whatIs(scratch bool) string {
	if scratch {
		return "scratch agent"
	}
	return "orchestrator"
}

// folderlessSection is that section, made when missing.
func folderlessSection(root *yaml.Node, scratch bool) *yaml.Node {
	in := resolve(mapValue(root, sectionOf(scratch)))
	if in == nil || in.Kind != yaml.MappingNode {
		in = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setMapValue(root, sectionOf(scratch), in)
	}
	in.Style = 0
	return in
}
