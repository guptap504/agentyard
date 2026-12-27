package clean

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
)

type fakeContainers struct {
	kinds   [2]string // "": a dev container engine
	ms      []driver.Machine
	ims     []Image
	deleted []string
}

func (f *fakeContainers) Kinds() (string, string) {
	if f.kinds[0] != "" {
		return f.kinds[0], f.kinds[1]
	}
	return KindContainer, KindImage
}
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

// A removed agent's gVisor sandbox goes with its bundle (config.json,
// relay.json, runsc.log); a mesh agent's stays.
func TestCleanGVisorSandboxTakesItsBundle(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("version: 1\nprojects:\n  a: { path: /a, isolation: gvisor }\n"), home)
	if err != nil {
		t.Fatal(err)
	}
	lab := func(agent string) map[string]string {
		return map[string]string{spec.LabelAgent: agent, spec.LabelHome: spec.HomeID(home), spec.LabelTemplate: "aaa"}
	}
	fc := &fakeContainers{kinds: [2]string{KindSandbox, KindRootfs}, ms: []driver.Machine{
		{Name: "a-agent", Exists: true, Labels: lab("a")},
		{Name: "gone-agent", Exists: true, Labels: lab("gone")},
	}}
	for _, n := range []string{"a-agent", "gone-agent"} {
		os.MkdirAll(spec.GVisorDir(home, n), 0o700)
		os.WriteFile(filepath.Join(spec.GVisorDir(home, n), "config.json"), []byte("{}"), 0o600)
	}
	p, err := Make(context.Background(), Inputs{Home: home, Mesh: m, Containers: []Containers{fc}})
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Do(context.Background()); len(r.Failed) != 0 {
		t.Fatalf("failed: %v", r.Failed)
	}
	if _, err := os.Stat(spec.GVisorDir(home, "gone-agent")); !os.IsNotExist(err) {
		t.Error("the removed agent's bundle stayed")
	}
	if _, err := os.Stat(spec.GVisorDir(home, "a-agent")); err != nil {
		t.Error("a mesh agent's bundle went")
	}
}

// Agents start with another version of their harness from now on: the layer
// of the one before it goes, but not while a sandbox still runs it.
func TestRunningSandboxKeepsItsHarness(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("version: 1\nprojects:\n  a: { path: /a, isolation: devcontainer }\n"), home)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state", "a")
	os.MkdirAll(filepath.Join(state, "bin"), 0o755)
	for _, k := range []string{"claude-1.0.0-arm64-aaaa", "claude-1.0.1-arm64-bbbb"} {
		os.MkdirAll(filepath.Join(home, "layers", k), 0o755)
	}
	os.WriteFile(filepath.Join(state, "bin", "claude"), []byte("#!/bin/sh\nexec "+layer.Mount+"/claude-1.0.1-arm64-bbbb/bin/claude \"$@\"\n"), 0o755)
	for _, running := range []bool{true, false} {
		fc := &fakeContainers{ms: []driver.Machine{{Name: "a-agent", Exists: true, Running: running,
			Labels: map[string]string{spec.LabelAgent: "a", spec.LabelHome: spec.HomeID(home)},
			Mounts: []driver.Mount{{Host: state, Guest: "/state"}}}}}
		p, err := Make(context.Background(), Inputs{Home: home, Mesh: m, Containers: []Containers{fc}, NoSmolvm: true})
		if err != nil {
			t.Fatal(err)
		}
		var rm []string
		for _, it := range p.Remove {
			if it.Kind == KindLayer {
				rm = append(rm, it.Name)
			}
		}
		want := []string{"claude-1.0.0-arm64-aaaa"}
		if !running {
			want = append(want, "claude-1.0.1-arm64-bbbb")
		}
		if !slices.Equal(rm, want) {
			t.Errorf("running %v: removes %v, want %v", running, rm, want)
		}
	}
}
