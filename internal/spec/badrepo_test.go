package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
)

// An agent writes its project's .agentyard.yaml: one that can't be used
// fails its own start, and leaves the others (and the daemon) alone.
func TestOneBadRepoSpec(t *testing.T) {
	home := t.TempDir()
	for _, n := range []string{"good", "bad"} {
		if err := os.MkdirAll(filepath.Join(home, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mesh := filepath.Join(home, "mesh.yaml")
	if err := os.WriteFile(mesh, []byte("version: 1\nprojects:\n  good: {path: "+home+"/good}\n  bad: {path: "+home+"/bad}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{
		"no YAML": "agent: [", "a long key": strings.Repeat("k", 100_000) + ": 1\n", "an unknown key": "peers: [good]\n", "an unknown harness": "agent: {harness: nothing}\n",
		"a value that doesn't fit": "resources: {cpus: -4}\n", "too large": strings.Repeat("#", 2<<20),
	} {
		t.Run(what, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(home, "bad", config.SpecFileName), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := config.LoadMesh(mesh, home)
			if err != nil {
				t.Fatal(err)
			}
			specs, err := ResolveAll(m)
			if err != nil || len(specs) != 2 {
				t.Fatalf("%d specs, %v", len(specs), err)
			}
			for _, s := range specs {
				if (s.RepoErr != "") != (s.Name == "bad") {
					t.Errorf("%s: %q", s.Name, s.RepoErr)
				}
				if len(s.RepoErr) > 3000 {
					t.Errorf("%d bytes of what's wrong", len(s.RepoErr))
				}
			}
			if _, err := Resolve(m, "bad"); err == nil {
				t.Error("the bad one's own start goes on without its spec")
			}
		})
	}
}
