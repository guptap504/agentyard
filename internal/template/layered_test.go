package template

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
)

func layeredPlan(t *testing.T, toolchain string) spec.TemplatePlan {
	t.Helper()
	dir := t.TempDir()
	if toolchain != "" {
		if err := os.WriteFile(dir+"/.agentyard.yaml", []byte(toolchain), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+dir+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return p.Template
}

func TestFillLayers(t *testing.T) {
	tp := layeredPlan(t, "toolchain: { layers: [go@1.27.5] }\n")
	if len(tp.Layers) != 2 || tp.Layers[0].Name != "claude" || tp.Layers[1].Name != "go" {
		t.Fatalf("layers = %+v, want claude then go", tp.Layers)
	}
	vm := &fakeVM{}
	b := &Builder{VM: vm}
	ctx := context.Background()
	if ok, _ := b.Have(ctx, tp); ok {
		t.Fatal("have before any build")
	}
	if err := b.Build(ctx, tp); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.Have(ctx, tp); !ok {
		t.Fatal("no template or layers after the build")
	}
	for _, l := range tp.Layers {
		if !HaveLayer(l) {
			t.Errorf("no folder %s", l.Path)
		}
		if _, err := os.Stat(l.Staging); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("staging %s left behind", l.Staging)
		}
	}
	joined := strings.Join(vm.calls, "\n")
	for _, want := range []string{
		"machine create --name " + spec.LayerVMName(tp.Layers[1].Key) + " --from " + tp.Path + " -u root",
		"--allow-host go.dev --allow-host dl.google.com",
		"-v " + tp.Layers[1].Staging + ":/out",
		"machine exec --name " + spec.LayerVMName(tp.Layers[1].Key) + " -u root -- sh -c",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in:\n%s", want, joined)
		}
	}
	// The template is built before the fills, which are made from it.
	if strings.Index(joined, "pack create") > strings.Index(joined, "agentyard-layer-") {
		t.Error("a layer was filled before its template was built")
	}
	n := len(vm.calls)
	if err := b.Build(ctx, tp); err != nil {
		t.Fatal(err)
	}
	if len(vm.calls) != n {
		t.Errorf("a second build ran %d more commands; everything was there", len(vm.calls)-n)
	}
}

func TestFillAgainWhenStuck(t *testing.T) {
	tp := layeredPlan(t, "")
	vm := &fakeVM{stuck: 1, stuckOn: "agentyard-layer"}
	if err := (&Builder{VM: vm}).Build(context.Background(), tp); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(vm.calls, "\n"), "machine create --name "+spec.LayerVMName(tp.Layers[0].Key)); n != 2 {
		t.Errorf("made %d machines:\n%s", n, strings.Join(vm.calls, "\n"))
	}
}

func TestFillFailureLeavesNothing(t *testing.T) {
	tp := layeredPlan(t, "")
	vm := &fakeVM{failOn: "agentyard-layer"}
	b := &Builder{VM: vm}
	err := b.Build(context.Background(), tp)
	if err == nil || !strings.Contains(err.Error(), "layer claude@2.1.358, step 1") {
		t.Fatalf("err = %v", err)
	}
	l := tp.Layers[0]
	if HaveLayer(l) {
		t.Error("a failed fill left the layer folder")
	}
	if _, err := os.Stat(l.Staging); !errors.Is(err, os.ErrNotExist) {
		t.Error("a failed fill left its staging folder")
	}
	deleted := strings.Join(vm.deletes, " ")
	if strings.Count(deleted, spec.LayerVMName(l.Key)) < 2 {
		t.Errorf("the fill VM wasn't deleted before and after: %v", vm.deletes)
	}
	if ok, _ := haveFile(tp); !ok {
		t.Error("the template build should have succeeded before the fill")
	}
}
