package clean

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/driver"
	"github.com/smolmesh/smolmesh/internal/spec"
)

type fakeContainers struct {
	ms      []driver.Machine
	ims     []Image
	deleted []string
}

func (f *fakeContainers) Kinds() (string, string)                        { return KindContainer, KindImage }
func (f *fakeContainers) List(context.Context) ([]driver.Machine, error) { return f.ms, nil }
func (f *fakeContainers) Delete(_ context.Context, n string) error {
	f.deleted = append(f.deleted, n)
	return nil
}
func (f *fakeContainers) Images(context.Context) ([]Image, error) { return f.ims, nil }
func (f *fakeContainers) RemoveImage(_ context.Context, t string) error {
	f.deleted = append(f.deleted, t)
	return nil
}

// A stopped container of an agent that left mesh.yaml goes, with its
// generated files; a running one, and a mesh agent's, stay. Images go
// when no plan or kept container uses them, with their marker.
func TestCleanDevContainers(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("version: 1\nprojects:\n  a: { path: /a, isolation: devcontainer }\n"), home)
	if err != nil {
		t.Fatal(err)
	}
	id := spec.HomeID(home)
	lab := func(agent, hash string) map[string]string {
		return map[string]string{spec.LabelAgent: agent, spec.LabelHome: id, spec.LabelTemplate: hash}
	}
	fc := &fakeContainers{
		ms: []driver.Machine{
			{Name: "a-agent", Exists: true, Labels: lab("a", "aaa")},
			{Name: "gone-agent", Exists: true, Labels: lab("gone", "bbb")},
			{Name: "live-agent", Exists: true, Running: true, Labels: lab("live", "ccc")},
			{Name: "other-agent", Exists: true, Labels: map[string]string{spec.LabelAgent: "x", spec.LabelHome: "elsewhere"}},
		},
		ims: []Image{{Tag: spec.ContainerImage("aaa"), Hash: "aaa"}, {Tag: spec.ContainerImage("bbb"), Hash: "bbb"}, {Tag: spec.ContainerImage("ccc"), Hash: "ccc"}, {Tag: "vsc-proj-1-uid:latest", Hash: "bbb"}},
	}
	tpl := filepath.Join(home, "templates")
	os.MkdirAll(tpl, 0o755)
	os.WriteFile(filepath.Join(tpl, "bbb.image"), nil, 0o644)
	gen := spec.ContainerDir(home, "gone")
	os.MkdirAll(gen, 0o755)
	os.WriteFile(filepath.Join(gen, "devcontainer.json"), []byte("{}"), 0o644)

	p, err := Make(context.Background(), Inputs{Home: home, Mesh: m, Containers: []Containers{fc}})
	if err != nil {
		t.Fatal(err)
	}
	var rm []string
	for _, it := range p.Remove {
		rm = append(rm, it.Kind+" "+it.Name)
	}
	want := []string{"container gone-agent", "image " + spec.ContainerImage("bbb"), "image vsc-proj-1-uid:latest"}
	for _, w := range want {
		if !slices.Contains(rm, w) {
			t.Errorf("not removed: %s (removes %v)", w, rm)
		}
	}
	if len(rm) != len(want) {
		t.Errorf("removes %v, want %v", rm, want)
	}
	if len(p.NotOurs) != 1 || p.NotOurs[0].Name != "other-agent" {
		t.Errorf("not ours: %v", p.NotOurs)
	}
	r := p.Do(context.Background())
	if len(r.Failed) != 0 {
		t.Fatalf("failed: %v", r.Failed)
	}
	if _, err := os.Stat(gen); !os.IsNotExist(err) {
		t.Error("the container's generated files stayed")
	}
	if _, err := os.Stat(filepath.Join(tpl, "bbb.image")); !os.IsNotExist(err) {
		t.Error("the image's marker stayed")
	}
	if !slices.Contains(fc.deleted, "gone-agent") || slices.Contains(fc.deleted, "live-agent") || slices.Contains(fc.deleted, "a-agent") {
		t.Errorf("deleted %v", fc.deleted)
	}
}
