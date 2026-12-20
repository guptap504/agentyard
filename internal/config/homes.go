package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/atomicfile"
)

// An agent's sandbox is named after the agent (<name>-agent), and smolvm,
// gVisor and Docker each keep one namespace per user (or per machine), not
// per agentyard home. So an agent's name must be unique on its machine,
// across every agentyard home there. homes is the list of this user's
// homes, kept in the default home: each home adds itself when it's used,
// so a new agent's name can be checked against the others.

// HomesFile is the list of this user's agentyard homes, one path a line.
func HomesFile(userHome string) string { return filepath.Join(userHome, ".agentyard", "homes") }

// Homes lists this user's agentyard homes that still have a mesh.yaml.
func Homes(userHome string) []string {
	b, err := os.ReadFile(HomesFile(userHome))
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || slices.Contains(out, l) {
			continue
		}
		if _, err := os.Stat(MeshFile(l)); err == nil {
			out = append(out, l)
		}
	}
	return out
}

// RegisterHome adds dir to the list, dropping homes that are gone. It
// writes only when the list changes.
func RegisterHome(userHome, dir string) error {
	dir = filepath.Clean(dir)
	homes := Homes(userHome)
	if slices.Contains(homes, dir) {
		return nil
	}
	homes = append(homes, dir)
	if err := os.MkdirAll(filepath.Dir(HomesFile(userHome)), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(HomesFile(userHome), []byte(strings.Join(homes, "\n")+"\n"), 0o600)
}

// AgentElsewhere is the other agentyard home on this machine with a local
// agent (a project here, or an orchestrator) named name, or "". extra
// adds homes found another way (a VM's /state mount).
func AgentElsewhere(userHome, dir, name string, extra ...string) string {
	dir = filepath.Clean(dir)
	for _, h := range append(Homes(userHome), extra...) {
		if filepath.Clean(h) == dir {
			continue
		}
		m, err := LoadMesh(MeshFile(h), userHome)
		if err != nil {
			continue
		}
		if p := m.Project(name); p != nil && p.Host == "" || m.Orchestrator(name) != nil {
			return h
		}
	}
	return ""
}
