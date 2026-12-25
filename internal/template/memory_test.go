package template

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/memory"
	"github.com/guptap504/agentyard/internal/spec"
)

// A machine without room for the build's VM: it says so with the numbers
// before anything runs, for the template and for a layer.
func TestBuildWithoutTheMemory(t *testing.T) {
	const mb = 1 << 20
	tp, vm := plan(t), &fakeVM{}
	room, ok := memory.Room{Free: 700 * mb, Total: 3794 * mb}, true
	b := &Builder{VM: vm, Memory: func() (memory.Room, bool) { return room, ok }}
	ctx := context.Background()
	err := b.Build(ctx, tp)
	if no, is := errors.AsType[*memory.ErrNoRoom](err); !is || no.Need != 1024*mb {
		t.Fatalf("built with 700 MB: %v", err)
	}
	for _, says := range []string{"1024 MB", "700 MB free of 3794 MB"} {
		if !strings.Contains(err.Error(), says) {
			t.Errorf("%q isn't in %q", says, err)
		}
	}
	if len(vm.calls) > 0 {
		t.Errorf("it ran %q", vm.calls)
	}
	room.Limited, room.Total = true, 900*mb
	if err := b.Build(ctx, tp); err == nil || !strings.Contains(err.Error(), "limit") || !strings.Contains(err.Error(), "of 900 MB") {
		t.Errorf("under a limit: %v", err)
	}
	ok = false // it can't be told, as on a Mac
	if err := b.Build(ctx, tp); err != nil {
		t.Error(err)
	}
	ok = true
	if err := b.Build(ctx, tp); err != nil {
		t.Errorf("there's one already: %v", err)
	}
	tp.Layers = []spec.LayerPlan{{Key: "k", Title: "Go", Path: t.TempDir() + "/none", Staging: t.TempDir() + "/s"}}
	if err := b.Build(ctx, tp); err == nil || !strings.Contains(err.Error(), "Go") {
		t.Errorf("a layer: %v", err)
	}
}
