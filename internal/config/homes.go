package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/atomicfile"
)

// smolvm, gVisor and Docker each keep one namespace of sandboxes per user
// (or per machine), not per agentyard home, so each home's sandboxes start
// with its own prefix (spec.VMPrefix) and two homes' agents may share a
// name. homes is the list of this user's homes, kept in the default home:
// each home adds itself when it's used, so a message about another home's
// sandbox can name its folder.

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
// writes only when the list changes. A space (space.go) stays off it: the
// default home there is someone else's.
func RegisterHome(userHome, dir string) error {
	dir = filepath.Clean(dir)
	if SpaceID(dir) != "" {
		return nil
	}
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
