package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The app, the command line and an orchestrator may all edit mesh.yaml at
// once: every edit is there after.
func TestEditsAtOnce(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			name := fmt.Sprintf("p%d", i)
			if err := AddProject(f, "/h", name, "/h/"+name); err != nil {
				t.Error(err)
				return
			}
			var err error
			switch d := "about " + name; i % 3 {
			case 0:
				err = UpdateProject(f, "/h", name, ProjectUpdate{Description: &d})
			case 1:
				err = SetHost(f, "/h", Host{Name: "h" + name, URL: "ssh://" + name})
			case 2:
				err = SetOrchestrator(f, "/h", "o"+name, OrchestratorEntry{Coordinates: []string{name}})
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	m, err := LoadMesh(f, "/h")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Projects) != 24 || len(m.Hosts) != 8 || len(m.Orchestrators) != 8 {
		t.Errorf("%d of 24 projects, %d of 8 hosts, %d of 8 orchestrators", len(m.Projects), len(m.Hosts), len(m.Orchestrators))
	}
}

// An editor takes no lock: what it saved while an edit was being worked out
// is kept, and the edit made on top.
func TestEditOverAHandEdit(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := AddProject(f, "/h", "web", "/h/web"); err != nil {
		t.Fatal(err)
	}
	tries := 0
	err := lockedEdit(f, func() error {
		data, was, err := readMesh(f)
		if err != nil {
			return err
		}
		if tries++; tries == 1 {
			if err := os.WriteFile(f, append([]byte("# by hand\n"), data...), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return replaceMesh(f, was, append(data, "  api: { path: /h/api }\n"...))
	})
	got, _ := os.ReadFile(f)
	if err != nil || tries != 2 || !strings.Contains(string(got), "# by hand") || !strings.Contains(string(got), "api:") {
		t.Errorf("tries %d, err %v:\n%s", tries, err, got)
	}
}

// One saved once the edit is written out, but isn't in its place yet, is kept
// too.
func TestHandEditAtTheLastMoment(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(f, []byte("old"), 0o600)
	err := writeFileAtomicIf(f, []byte("new"), func() error {
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(f), ".mesh.yaml.tmp-*")); len(left) != 1 {
			t.Errorf("asked before the new file was ready: %q", left)
		}
		os.WriteFile(f, []byte("by hand"), 0o600)
		return errMeshChanged
	})
	got, _ := os.ReadFile(f)
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(f), ".mesh.yaml.tmp-*"))
	if err != errMeshChanged || string(got) != "by hand" || len(left) != 0 {
		t.Errorf("%v: %q, left over %q", err, got, left)
	}
}

// What's after a document's end isn't read, so nothing is added there.
func TestAddBeforeDocumentEnd(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(f, []byte("version: 1\nprojects:\n  web: { path: /h/web }\n...\n"), 0o600)
	if err := AddProject(f, "/h", "api", "/h/api"); err != nil {
		t.Fatal(err)
	}
	if m, err := LoadMesh(f, "/h"); err != nil || m.Project("api") == nil {
		got, _ := os.ReadFile(f)
		t.Errorf("api isn't there (%v):\n%s", err, got)
	}
}

func TestUnpeerKeepsOthersComments(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(f, []byte("version: 1\nprojects:\n  a: { path: /h/a }\n  b: { path: /h/b }\n  c: { path: /h/c }\npeers:\n  a:\n    - b\n    # why c\n    - c # so\n"), 0o600)
	if _, err := Unpeer(f, "/h", "a", "b", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f); !strings.Contains(string(got), "# why c") || !strings.Contains(string(got), "# so") {
		t.Errorf("lost a comment:\n%s", got)
	}
}
