package template

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// keeperVM is a fakeVM that keeps what a rebuild replaced.
type keeperVM struct {
	*fakeVM
	held    bool
	dropped int
}

func (k *keeperVM) DropOld(context.Context, spec.TemplatePlan) (bool, error) {
	k.dropped++
	return k.held, nil
}

func old(t *testing.T, p spec.TemplatePlan, content string, age time.Duration) time.Time {
	t.Helper()
	at := time.Now().Add(-age)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p.Path), 0o755), os.WriteFile(p.Path, []byte(content), 0o644),
		os.WriteFile(ClosedMark(p.Path), nil, 0o644), os.Chtimes(p.Path, at, at)); err != nil {
		t.Fatal(err)
	}
	return at
}

func content(t *testing.T, p spec.TemplatePlan) string {
	t.Helper()
	b, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const month = StaleAfter + time.Hour

func TestRefresh(t *testing.T) {
	ctx, lg := t.Context(), slog.New(slog.DiscardHandler)
	p := plan(t)
	vm := &keeperVM{fakeVM: &fakeVM{}}
	b := &Builder{VM: vm}
	used := []InUse{{p, b}, {p, b}} // two agents share it
	refresh := func(at time.Time) { Refresh(ctx, used, at, lg) }

	refresh(time.Now()) // never built: the agent's start does that
	if len(vm.calls) != 0 {
		t.Fatalf("built one that isn't there: %v", vm.calls)
	}
	old(t, p, "old", StaleAfter-time.Hour)
	refresh(time.Now())
	if len(vm.calls) != 0 || content(t, p) != "old" {
		t.Fatalf("rebuilt a young one: %v", vm.calls)
	}
	Refresh(ctx, nil, time.Now().Add(month), lg)
	if len(vm.calls) != 0 {
		t.Fatal("rebuilt one no agent uses")
	}

	old(t, p, "old", month)
	vm.held = true
	refresh(time.Now())
	if len(vm.calls) != 0 {
		t.Fatal("rebuilt while something runs on the one before the last")
	}
	vm.held = false
	refresh(time.Now())
	if content(t, p) != "pack" || vm.packs.Load() != 1 {
		t.Fatalf("not rebuilt once: %q, %d packs", content(t, p), vm.packs.Load())
	}
	refresh(time.Now())
	if vm.packs.Load() != 1 {
		t.Fatal("rebuilt again at the next look")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p.Path), TempPrefix+"*"))
	if len(left) > 0 {
		t.Fatalf("left %v", left)
	}
}

// A build that fails, wherever it does, leaves the template and its age, and
// isn't tried again before a day has passed, not even by another daemon.
func TestRefreshFails(t *testing.T) {
	lg := slog.New(slog.DiscardHandler)
	for _, step := range []string{"machine create", "machine start", "machine exec", "pack create"} {
		p := plan(t)
		at := old(t, p, "old", month)
		vm := &fakeVM{failOn: step}
		look := func(now time.Time) { Refresh(t.Context(), []InUse{{p, &Builder{VM: vm}}}, now, lg) }
		look(time.Now())
		n := len(vm.calls)
		if n == 0 || content(t, p) != "old" {
			t.Fatalf("%s: %d calls, %q", step, n, content(t, p))
		}
		if ok, err := (&Builder{VM: vm}).Have(t.Context(), p); !ok || err != nil {
			t.Fatalf("%s: the old one can't be used: %v %v", step, ok, err)
		}
		if now, _ := modTime(p.Path); now.Sub(at).Abs() > time.Second {
			t.Fatalf("%s: its age changed", step)
		}
		look(time.Now().Add(23 * time.Hour))
		if len(vm.calls) != n {
			t.Fatalf("%s: tried again within a day", step)
		}
		vm.failOn = ""
		look(time.Now().Add(25 * time.Hour))
		if content(t, p) != "pack" {
			t.Fatalf("%s: not tried the next day", step)
		}
	}
}

// Without the room, nothing is run, and it's looked at again at the next
// look, not a day later.
func TestRefreshWaitsForRoom(t *testing.T) {
	lg := slog.New(slog.DiscardHandler)
	free := int64(1 * disk.GB)
	mem := sys.Memory{Total: 8 << 30}
	p := plan(t)
	old(t, p, "old", month)
	vm := &fakeVM{}
	b := &Builder{VM: vm, Disk: &disk.Check{Paths: []string{t.TempDir()}, Free: func(string) (int64, error) { return free, nil }},
		Memory: func() (sys.Memory, bool) { return mem, true }}
	look := func() { Refresh(t.Context(), []InUse{{p, b}}, time.Now(), lg) }
	look() // neither
	free = 5 * disk.GB
	mem.Free = 6 << 30
	look() // it would fit, but leave little
	if len(vm.calls) != 0 || content(t, p) != "old" {
		t.Fatalf("built without the room: %v", vm.calls)
	}
	free = 50 * disk.GB
	look()
	if content(t, p) != "pack" {
		t.Fatal("not built once there's room")
	}
}

// Starts find the old one while the new one is made.
func TestStartDoesNotWaitForRefresh(t *testing.T) {
	p := plan(t)
	old(t, p, "old", month)
	vm := &fakeVM{delay: 2 * time.Second}
	b := &Builder{VM: vm}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Refresh(t.Context(), []InUse{{p, b}}, time.Now(), slog.New(slog.DiscardHandler))
	}()
	for !Building(filepath.Dir(p.Path), p.Hash) {
		time.Sleep(time.Millisecond)
	}
	at := time.Now()
	if ok, err := b.Have(t.Context(), p); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := b.Build(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > time.Second {
		t.Fatalf("a start waited %s", d)
	}
	<-done
	if content(t, p) != "pack" || vm.packs.Load() != 1 {
		t.Fatal("not rebuilt")
	}
}

// A container engine is told to pull the base image and not to use its cache.
func TestRebuildImage(t *testing.T) {
	p := plan(t)
	p.Path = strings.TrimSuffix(p.Path, ".smolmachine") + ".image"
	p.Image = "agentyard-template:x"
	p.Build = []spec.Cmd{{Argv: []string{"docker", "build", "-t", p.Image, "."}}}
	old(t, p, "old", month)
	vm := &fakeVM{}
	b := &Builder{VM: vm}
	Refresh(t.Context(), []InUse{{p, b}}, time.Now(), slog.New(slog.DiscardHandler))
	if !slices.Equal(vm.calls, []string{"build --pull --no-cache -t agentyard-template:x ."}) {
		t.Fatalf("%q", vm.calls)
	}
	if at, _ := modTime(p.Path); time.Since(at) > time.Minute {
		t.Fatal("the marker keeps the old time")
	}
	if len(p.Build[0].Argv) != 5 {
		t.Fatal("the plan was changed")
	}
}
