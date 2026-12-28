package config

import (
	"github.com/guptap504/agentyard/internal/testkit"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAddProjectCreatesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sm", "mesh.yaml")
	if err := AddProject(path, home, "backend", testkit.Abs("/home/me/code/backend")); err != nil {
		t.Fatal(err)
	}
	got := string(mustRead(t, path))
	want := "version: 1\nprojects:\n  backend: { path: ~/code/backend }\n"
	if got != want {
		t.Errorf("new mesh.yaml =\n%s\nwant\n%s", got, want)
	}
	if fi, _ := os.Stat(path); testkit.UnixModes && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	if err := AddProject(path, home, "frontend", testkit.Abs("/srv/frontend")); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if m.Project("frontend").Path != testkit.Abs("/srv/frontend") || len(m.Projects) != 2 {
		t.Errorf("projects = %+v", m.Projects)
	}
}

func TestAddProjectKeepsComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := os.WriteFile(path, mustRead(t, "testdata/mesh.yaml"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := AddProject(path, home, "docs", testkit.Abs("/home/me/code/docs")); err != nil {
		t.Fatal(err)
	}
	orig := string(mustRead(t, "testdata/mesh.yaml"))
	trainer := "  trainer:  { path: ~/code/ml, host: devbox, inbound: auto }\n"
	want := strings.Replace(orig, trainer, trainer+"  docs: { path: ~/code/docs }\n", 1)
	if got := string(mustRead(t, path)); got != want {
		t.Errorf("add should insert exactly one line; got:\n%s", got)
	}
	if fi, _ := os.Stat(path); testkit.UnixModes && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %v", fi.Mode().Perm())
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if names := m.Names(); !reflect.DeepEqual(names, []string{"backend", "docs", "frontend", "infra", "lead", "trainer"}) {
		t.Errorf("names = %v", names)
	}
}

func TestAddProjectRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, mustRead(t, "testdata/mesh.yaml"), 0o600)
	before := mustRead(t, path)
	for _, tc := range []struct{ name, dir, want string }{
		{"backend", testkit.Abs("/x"), "backend is already an agent on this machine"},
		{"lead", testkit.Abs("/x"), "lead is already an agent on this machine"},
		{"other", testkit.Abs("/home/me/code/frontend"), "~/code/frontend is already registered as frontend"},
		{"Bad Name", testkit.Abs("/x"), "not a valid name"},
	} {
		err := AddProject(path, home, tc.name, tc.dir)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("AddProject(%s) = %v, want %q", tc.name, err, tc.want)
		}
	}
	if string(mustRead(t, path)) != string(before) {
		t.Error("a refused edit changed the file")
	}

	bad := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(bad, []byte("projects:\n  a: { path: rel }\n"), 0o600)
	err := AddProject(bad, home, "b", testkit.Abs("/b"))
	if err == nil || !strings.Contains(err.Error(), "must be absolute") || !strings.Contains(err.Error(), "before editing it") {
		t.Errorf("editing an invalid file: %v", err)
	}
}

func TestRemoveProjectCleansReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, mustRead(t, "testdata/mesh.yaml"), 0o600)
	refs, err := RemoveProject(path, home, "backend")
	if err != nil {
		t.Fatal(err)
	}
	wantRefs := []string{"projects.frontend.reads", "orchestrator.lead.coordinates", "peers.backend", "peers.frontend", "peers.trainer@devbox"}
	if !reflect.DeepEqual(refs, wantRefs) {
		t.Errorf("refs = %v, want %v", refs, wantRefs)
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if m.Project("backend") != nil {
		t.Error("backend still there")
	}
	if got := m.PeersOf("lead"); !reflect.DeepEqual(got, []string{"frontend", "infra", "trainer@devbox"}) {
		t.Errorf("lead = %v", got)
	}
	if got := m.Project("frontend").Overrides.Reads.V; len(got) != 0 {
		t.Errorf("frontend reads = %v", got)
	}
	if _, ok := m.Peers["backend"]; ok || len(m.Peers["frontend"]) != 0 {
		t.Errorf("peers = %v", m.Peers)
	}
	if !strings.Contains(string(mustRead(t, path)), "# who may message whom") {
		t.Error("comment lost")
	}
}

func TestRemoveProjectRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("projects:\n  a: { path: /a }\norchestrator:\n  lead: { coordinates: [a] }\n"), 0o600)
	for name, want := range map[string]string{
		"nope": `no agent "nope" (agents: a, lead; see agentyard list)`,
		"lead": "lead is an orchestrator",
	} {
		if _, err := RemoveProject(path, home, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("RemoveProject(%s) = %v, want %q", name, err, want)
		}
	}
	// An orchestrator's only project may go: the orchestrator stays.
	if _, err := RemoveProject(path, home, "a"); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMesh(path, home)
	if err != nil || m.Orchestrator("lead") == nil || len(m.PeersOf("lead")) != 0 {
		t.Errorf("after its only project went: %v\n%s", err, mustRead(t, path))
	}
}

func TestWriteFileAtomicFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-mesh.yaml")
	os.WriteFile(target, []byte("old"), 0o600)
	link := filepath.Join(dir, "mesh.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if err := WriteFileAtomic(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was replaced by a file")
	}
	if string(mustRead(t, target)) != "new" {
		t.Error("target not updated")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("temp file left behind: %v", entries)
	}
}

func TestInsertProjectLine(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"last section", "projects:\n    a: { path: /a }\n", "projects:\n    a: { path: /a }\n    b: { path: /b }\n"},
		{"no trailing newline", "projects:\n  a: { path: /a }", "projects:\n  a: { path: /a }\n  b: { path: /b }\n"},
		{"before next key's comment", "projects:\n  a:\n    path: /a\n\n# peers\npeers: {}\n", "projects:\n  a:\n    path: /a\n  b: { path: /b }\n\n# peers\npeers: {}\n"},
		{"keeps indented foot comment", "projects:\n  a: { path: /a }\n  # old: { path: /old }\nhosts: {}\n", "projects:\n  a: { path: /a }\n  # old: { path: /old }\n  b: { path: /b }\nhosts: {}\n"},
	} {
		got, ok := insertProjectLine([]byte(tc.in), "b", "/b")
		if !ok || string(got) != tc.want {
			t.Errorf("%s: got ok=%v\n%s\nwant\n%s", tc.name, ok, got, tc.want)
		}
	}
	for _, in := range []string{"projects: {}\n", "projects: { a: { path: /a } }\n", "version: 1\n", ""} {
		if _, ok := insertProjectLine([]byte(in), "b", "/b"); ok {
			t.Errorf("%q: should fall back to the node edit", in)
		}
	}
	got, _ := insertProjectLine([]byte("projects:\n  a: { path: /a }\n"), "h", "~")
	if !strings.Contains(string(got), `h: { path: "~" }`) {
		t.Errorf("~ must be quoted (bare ~ is YAML null): %s", got)
	}
}

// A folder has one agent, by whatever path it's added.
func TestAddFolderTwice(t *testing.T) {
	dir := t.TempDir()
	f, web := filepath.Join(dir, "mesh.yaml"), filepath.Join(dir, "web")
	link, inside := filepath.Join(dir, "link"), filepath.Join(web, "sub")
	os.MkdirAll(inside, 0o700)
	if err := os.Symlink(web, link); err != nil {
		t.Skip(err)
	}
	if err := AddProject(f, "/h", "web", web); err != nil {
		t.Fatal(err)
	}
	if err := AddProject(f, "/h", "again", link); err == nil || !strings.Contains(err.Error(), "already registered as web") {
		t.Errorf("by a link: %v", err)
	}
	if err := AddProject(f, "/h", "sub", inside); err != nil {
		t.Errorf("a folder in it is another one: %v", err)
	}
}
