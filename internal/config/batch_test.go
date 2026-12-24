package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project is added with all its links, an orchestrator's too, or not at
// all.
func TestAddPeeredProject(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "mesh.yaml")
	const was = `version: 1
# mine
projects:
  api: { path: ~/api } # the API
  web: { path: ~/web }
orchestrator:
  lead: { coordinates: [api] }
`
	for _, d := range []string{"api", "web", "new"} {
		os.Mkdir(filepath.Join(home, d), 0o755)
	}
	os.WriteFile(path, []byte(was), 0o600)
	dir := filepath.Join(home, "new")
	if err := AddPeeredProject(path, home, "new", dir, Entry{}, []string{"api", "lead", "gone"}); err == nil || !strings.Contains(err.Error(), "nothing was added") || !strings.Contains(err.Error(), "gone") {
		t.Errorf("a peer that isn't there: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != was {
		t.Errorf("half of it was added:\n%s", b)
	}
	if err := AddPeeredProject(path, home, "new", dir, Entry{}, []string{"api", "lead"}); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if m.Project("new") == nil || !contains(m.Peers["new"], "api") || !contains(m.Peers["api"], "new") || !contains(m.Orchestrator("lead").Coordinates, "new") {
		t.Errorf("peers %v, lead %v", m.Peers, m.Orchestrator("lead").Coordinates)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "# mine") || !strings.Contains(string(b), "# the API") {
		t.Errorf("comments went:\n%s", b)
	}
	// With no file yet, and an edit after it reads the file again.
	path = filepath.Join(home, "other.yaml")
	if err := AddPeeredProject(path, home, "new", dir, Entry{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := AddProjectEntry(path, home, "web", filepath.Join(home, "web"), Entry{}); err != nil {
		t.Fatal(err)
	}
	if m, err := LoadMesh(path, home); err != nil || len(m.Projects) != 2 {
		t.Errorf("%v, %v", m, err)
	}
}
