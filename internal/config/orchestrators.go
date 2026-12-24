package config

import (
	"errors"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"
)

// OrchestratorEntry is what SetOrchestrator writes for an orchestrator:
// the projects it coordinates and the settings it doesn't share with the
// mesh's defaults. Empty strings leave a key as it is (or out, when new).
type OrchestratorEntry struct {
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
		return fmt.Errorf("orchestrator %q: %v", name, err)
	}
	return editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		o := m.Orchestrator(name)
		if o == nil && m.agentNamed(name) {
			return fmt.Errorf("%s is already a project's name: pick another for the orchestrator", name)
		}
		if o != nil && e.New {
			return fmt.Errorf("there's an orchestrator %s already", name)
		}
		if why := m.HostNameTaken(name); o == nil && why != "" {
			return errors.New(why)
		}
		if o == nil && len(e.Coordinates) == 0 {
			return fmt.Errorf("orchestrator %s needs at least one project to coordinate", name)
		}
		coords, err := m.coordinateAddresses(e.Coordinates)
		if err != nil {
			return err
		}
		orch := orchestratorSection(root)
		entry := resolve(mapValue(orch, name))
		if entry == nil || entry.Kind != yaml.MappingNode {
			entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(orch, name, entry)
		}
		entry.Style = 0
		if len(coords) > 0 {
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
	m, err := LoadMesh(path, home)
	if err != nil {
		return err
	}
	if m.Orchestrator(name) == nil {
		return UpdateProject(path, home, name, ProjectUpdate{Auth: map[string]HarnessAuth{harness: a}})
	}
	return SetOrchestrator(path, home, name, OrchestratorEntry{Auth: map[string]HarnessAuth{harness: a}})
}

// RemoveOrchestrator takes orchestrator name out of the mesh file.
func RemoveOrchestrator(path, home, name string) error {
	return editMesh(path, home, func(m *Mesh, root *yaml.Node) error {
		if m.Orchestrator(name) == nil {
			return fmt.Errorf("no orchestrator %q in %s", name, m.File)
		}
		orch := orchestratorSection(root)
		deleteMapKey(orch, name)
		if len(orch.Content) == 0 {
			deleteMapKey(root, "orchestrator")
		}
		return nil
	})
}

// Coordinate adds project to orchestrator name's coordinates, or with
// add false takes it out. An orchestrator keeps at least one. It reports
// whether anything changed.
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
			if len(list) == 1 {
				return fmt.Errorf("%s coordinates only %s: an orchestrator needs at least one project (remove the orchestrator instead)", name, addr)
			}
			list = without(list, addr)
		}
		*changed = true
		entry := resolve(mapValue(orchestratorSection(root), name))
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
		if m.Project(a.Name) == nil && m.projectAt(a) == nil {
			return nil, fmt.Errorf("%s isn't a project: an orchestrator coordinates projects", s)
		}
		if !slices.Contains(out, a.String()) {
			out = append(out, a.String())
		}
	}
	return out, nil
}

// projectAt is the project at address a, local or on another host.
func (m *Mesh) projectAt(a Address) *Project {
	for _, p := range m.Projects {
		if p.Address() == a {
			return p
		}
	}
	return nil
}

// orchestratorSection is the orchestrator: mapping, made when missing.
func orchestratorSection(root *yaml.Node) *yaml.Node {
	orch := resolve(mapValue(root, "orchestrator"))
	if orch == nil || orch.Kind != yaml.MappingNode {
		orch = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setMapValue(root, "orchestrator", orch)
	}
	orch.Style = 0
	return orch
}
