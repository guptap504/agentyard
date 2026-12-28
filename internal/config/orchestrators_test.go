package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An orchestrator made, linked to and from, and removed by agentyard: a
// link from it is its coordinates, it may have none, and a project can't
// send it tasks.
func TestOrchestratorEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("projects:\n  a: { path: /a }\n  b: { path: /b }\n  c: { path: /c }\n"), 0o600)
	load := func() *Mesh {
		t.Helper()
		m, err := LoadMesh(path, home)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if err := SetOrchestrator(path, home, "alone", OrchestratorEntry{New: true}); err != nil {
		t.Fatal(err)
	}
	if o := load().Orchestrator("alone"); o == nil || o.Coordinates == nil || len(o.Coordinates) != 0 {
		t.Errorf("one with no projects: %+v\n%s", o, mustRead(t, path))
	}
	if _, err := Peer(path, home, "alone", "a", true); err != nil { // and takes one on
		t.Fatal(err)
	}
	if got := load().PeersOf("alone"); !slices.Equal(got, []string{"a"}) {
		t.Errorf("alone's after a link = %v", got)
	}
	if err := RemoveOrchestrator(path, home, "alone"); err != nil {
		t.Fatal(err)
	}
	if err := SetOrchestrator(path, home, "a", OrchestratorEntry{Coordinates: []string{"b"}}); err == nil || !strings.Contains(err.Error(), "already a project's name") {
		t.Errorf("a project's name: %v", err)
	}
	if err := SetOrchestrator(path, home, "lead", OrchestratorEntry{Coordinates: []string{"a", "b"}, Model: "opus", Description: "Plans the release.", Auth: map[string]HarnessAuth{"pi": {Mode: "login"}}}); err != nil {
		t.Fatal(err)
	}
	o := load().Orchestrator("lead")
	if o == nil || !slices.Equal(o.Coordinates, []string{"a", "b"}) || o.Overrides.Model.V != "opus" || o.Overrides.Auth.V["pi"].Mode != "login" {
		t.Fatalf("lead = %+v", o)
	}
	// Linking it both ways is its way: c joins its coordinates.
	ch, err := Peer(path, home, "c", "lead", false)
	if err != nil || len(ch) != 1 || ch[0].From != "lead" || ch[0].To != "c" || !ch[0].Changed {
		t.Fatalf("Peer(c, lead) = %+v, %v", ch, err)
	}
	if got := load().PeersOf("lead"); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("coordinates after a link = %v", got)
	}
	if _, err := Unpeer(path, home, "lead", "a", true); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpeer(path, home, "lead", "b", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpeer(path, home, "lead", "c", false); err != nil {
		t.Fatal(err)
	}
	if got := load().PeersOf("lead"); len(got) != 0 {
		t.Errorf("coordinates after unlinks = %v", got)
	}
	// Saved in the form with one, then with none again.
	for _, of := range [][]string{{"b"}, {}} {
		if err := UpdateProject(path, home, "lead", ProjectUpdate{Coordinates: &of}); err != nil {
			t.Fatal(err)
		}
		f, err := ProjectEntry(path, home, "lead")
		if err != nil || f.Coordinates == nil || !slices.Equal(f.Coordinates, of) {
			t.Errorf("coordinates set to %v = %#v, %v", of, f.Coordinates, err)
		}
	}
	if err := RemoveOrchestrator(path, home, "lead"); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, path)); strings.Contains(got, "orchestrator") || load().Orchestrator("lead") != nil {
		t.Errorf("after remove:\n%s", got)
	}
}
