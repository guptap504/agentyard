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
	if _, err := RemoveFolderless(path, home, "alone"); err != nil {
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
	if _, err := RemoveFolderless(path, home, "lead"); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, path)); strings.Contains(got, "orchestrator") || load().Orchestrator("lead") != nil {
		t.Errorf("after remove:\n%s", got)
	}
}

// A scratch agent has no folder and manages no other: any agent's peer, like
// a project's, and one an orchestrator may coordinate. It can become an
// orchestrator, and that a scratch agent, keeping its settings.
func TestScratchEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("# mine\nprojects:\n  a: { path: /a }\n  b: { path: /b }\n"), 0o600)
	load := func() *Mesh {
		t.Helper()
		m, err := LoadMesh(path, home)
		if err != nil {
			t.Fatalf("%v\n%s", err, mustRead(t, path))
		}
		return m
	}
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, mustRead(t, path))
		}
	}
	refused := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	do(SetOrchestrator(path, home, "notes", OrchestratorEntry{New: true, Scratch: true, Model: "opus", Description: "Odd jobs."}))
	o := load().WithoutFolder("notes")
	if o == nil || !o.Scratch || o.Coordinates != nil || o.Overrides.Model.V != "opus" || load().Orchestrator("notes") != nil {
		t.Fatalf("notes = %+v\n%s", o, mustRead(t, path))
	}
	refused(SetOrchestrator(path, home, "notes", OrchestratorEntry{New: true}), "there's a scratch agent notes already")
	refused(SetOrchestrator(path, home, "more", OrchestratorEntry{Scratch: true, Coordinates: []string{"a"}}), "only an orchestrator coordinates")
	refused(SetOrchestrator(path, home, "a", OrchestratorEntry{Scratch: true}), "already a project's name")
	none, coords, yes, no := "none", []string{"a"}, true, false
	refused(UpdateProject(path, home, "notes", ProjectUpdate{Isolation: &none}), "always has a sandbox")
	refused(UpdateProject(path, home, "notes", ProjectUpdate{Coordinates: &coords}), "only an orchestrator coordinates")
	refused(UpdateProject(path, home, "a", ProjectUpdate{Scratch: &yes}), "has a project folder")
	_, err := RemoveProject(path, home, "notes")
	refused(err, "is a scratch agent, not a project")

	// A peer both ways, and one that an orchestrator has.
	if _, err := Peer(path, home, "notes", "a", false); err != nil {
		t.Fatal(err)
	}
	do(SetOrchestrator(path, home, "lead", OrchestratorEntry{New: true, Coordinates: []string{"notes", "b"}}))
	if m := load(); !slices.Equal(m.PeersOf("notes"), []string{"a"}) || !slices.Equal(m.PeersOf("a"), []string{"notes"}) || !slices.Equal(m.PeersOf("lead"), []string{"notes", "b"}) {
		t.Errorf("notes %v, a %v, lead %v", m.PeersOf("notes"), m.PeersOf("a"), m.PeersOf("lead"))
	}

	// Made an orchestrator: no one's peer any more, and it has what it's given.
	do(UpdateProject(path, home, "notes", ProjectUpdate{Scratch: &no, Coordinates: &coords}))
	m := load()
	o = m.Orchestrator("notes")
	if o == nil || !slices.Equal(o.Coordinates, coords) || o.Overrides.Model.V != "opus" || o.Overrides.Description.V != "Odd jobs." {
		t.Fatalf("notes = %+v\n%s", o, mustRead(t, path))
	}
	if len(m.PeersOf("a")) != 0 || !slices.Equal(m.PeersOf("lead"), []string{"b"}) || strings.Contains(string(mustRead(t, path)), "scratch") {
		t.Errorf("a %v, lead %v\n%s", m.PeersOf("a"), m.PeersOf("lead"), mustRead(t, path))
	}
	// And back.
	do(UpdateProject(path, home, "notes", ProjectUpdate{Scratch: &yes}))
	f, err := ProjectEntry(path, home, "notes")
	if err != nil || !f.Scratch || f.Coordinates != nil || f.Model != "opus" || len(load().PeersOf("notes")) != 0 {
		t.Errorf("notes = %+v, %v\n%s", f, err, mustRead(t, path))
	}
	do(UpdateProject(path, home, "notes", ProjectUpdate{Scratch: &no})) // with none
	if o := load().Orchestrator("notes"); o == nil || o.Coordinates == nil || len(o.Coordinates) != 0 {
		t.Errorf("notes = %+v", o)
	}
	do(UpdateProject(path, home, "notes", ProjectUpdate{Scratch: &yes}))
	if _, err := Peer(path, home, "notes", "b", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Peer(path, home, "lead", "notes", true); err != nil {
		t.Fatal(err)
	}
	refs, err := RemoveFolderless(path, home, "notes")
	if err != nil || !slices.Equal(refs, []string{"orchestrator.lead.coordinates", "peers.notes", "peers.b"}) {
		t.Errorf("removed from %v, %v", refs, err)
	}
	if got := string(mustRead(t, path)); strings.Contains(got, "notes") || strings.Contains(got, "scratch") || !strings.HasPrefix(got, "# mine\n") {
		t.Errorf("after remove:\n%s", got)
	}
}

// What a scratch agent's entry can't say is refused where it's written.
func TestScratchParse(t *testing.T) {
	for in, want := range map[string]string{
		"scratch:\n  n: { coordinates: [a] }\n":                                "only an orchestrator coordinates",
		"scratch:\n  n: { path: /n }\n":                                        "has no folder",
		"scratch:\n  n: { reads: [a] }\n":                                      "folders you share",
		"scratch:\n  a: {}\n":                                                  "a",
		"scratch:\n  n: {}\norchestrator:\n  n: { coordinates: [a] }\n":        "n",
		"scratch:\n  n: {}\norchestrator:\n  l: { coordinates: [a, x] }\n":     "unknown agent",
		"orchestrator:\n  l: { coordinates: [k] }\n  k: { coordinates: [] }\n": "unknown agent",
	} {
		if _, err := ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: /a }\n"+in), home); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	m, err := ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: /a }\nscratch:\n  n:\n  k: { harness: codex }\norchestrator:\n  l: { coordinates: [n, a] }\n"), home)
	if err != nil || len(m.Folderless) != 3 || m.WithoutFolder("k").Overrides.Harness.V != "codex" {
		t.Errorf("%+v, %v", m, err)
	}
}
