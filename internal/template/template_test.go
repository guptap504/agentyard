package template

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
)

// fakeVM records commands and makes `pack create -o X` write X.smolmachine.
type fakeVM struct {
	mu      sync.Mutex
	calls   []string
	deletes []string
	packs   atomic.Int32
	failOn  string
	stuck   int    // so many starts get stuck
	stuckOn string // of these machines
	delay   time.Duration
	windows bool // pack writes <out>.exe and <out>.exe.smolmachine, as smolvm does on Windows
}

func (f *fakeVM) Command(_ context.Context, argv []string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(argv[1:], " "))
	f.mu.Unlock()
	if f.failOn != "" && strings.Contains(strings.Join(argv, " "), f.failOn) {
		return nil, errors.New("boom")
	}
	if argv[1] == "machine" && argv[2] == "start" && f.stuck > 0 && strings.Contains(flag(argv, "--name"), f.stuckOn) {
		f.stuck--
		return nil, fmt.Errorf("slow: %w", driver.ErrStuck)
	}
	if argv[1] == "pack" {
		time.Sleep(f.delay)
		f.packs.Add(1)
		out := flag(argv, "-o")
		if f.windows {
			os.WriteFile(out+".exe", []byte("MZ"), 0o755)
			out += ".exe"
		}
		return nil, os.WriteFile(out+".smolmachine", []byte("pack"), 0o644)
	}
	return nil, nil
}

func (f *fakeVM) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, name)
	return nil
}

func plan(t *testing.T) spec.TemplatePlan {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+t.TempDir()+" }\n"), "/home/me")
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
	p.Template.Layers = nil // the template alone; layered_test.go fills layers
	return p.Template
}

func TestBuild(t *testing.T) {
	tp := plan(t)
	vm := &fakeVM{}
	var steps []Progress
	b := &Builder{VM: vm, OnProgress: func(p Progress) { steps = append(steps, p) }}
	ctx := context.Background()
	if ok, _ := b.Have(ctx, tp); ok {
		t.Fatal("have before build")
	}
	if err := b.Build(ctx, tp); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.Have(ctx, tp); !ok {
		t.Fatal("no template after build")
	}
	if len(steps) != len(tp.Build) || steps[1].What != "machine start (runs init)" || steps[0].Of != len(tp.Build) {
		t.Errorf("progress = %+v", steps)
	}
	joined := strings.Join(vm.calls, "\n")
	if !strings.Contains(joined, "cat "+Marker) {
		t.Errorf("no init check:\n%s", joined)
	}
	// Packed into a temp dir, never straight to the final path.
	for _, c := range vm.calls {
		if strings.HasPrefix(c, "pack create") && strings.Contains(c, "-o "+strings.TrimSuffix(tp.Path, ".smolmachine")+" ") {
			t.Errorf("packed in place: %s", c)
		}
	}
	// Temp dirs and the build dir are gone; only the template, its closed
	// mark and its lock remain.
	entries, _ := os.ReadDir(filepath.Dir(tp.Path))
	for _, e := range entries {
		if e.Name() != filepath.Base(tp.Path) && e.Name() != "."+tp.Hash+".lock" && e.Name() != filepath.Base(ClosedMark(tp.Path)) {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	// The stale build VM is deleted first, and again on the way out.
	if len(vm.deletes) == 0 || vm.deletes[0] != "agentyard-build-"+tp.Hash {
		t.Errorf("deletes = %q", vm.deletes)
	}
	// A second Build is a no-op.
	n := len(vm.calls)
	if err := b.Build(ctx, tp); err != nil || len(vm.calls) != n {
		t.Errorf("rebuild: %v, %d new calls", err, len(vm.calls)-n)
	}
}

// A build machine that gets stuck is deleted and made anew, but not forever.
func TestBuildAgainWhenStuck(t *testing.T) {
	for stuck, ok := range map[int]bool{1: true, renewals: true, renewals + 1: false} {
		tp := plan(t)
		vm := &fakeVM{stuck: stuck}
		err := (&Builder{VM: vm}).Build(context.Background(), tp)
		if ok != (err == nil) || !ok && !errors.Is(err, driver.ErrStuck) {
			t.Errorf("stuck %d times: %v", stuck, err)
		}
		made := 0
		for _, c := range vm.calls {
			if strings.HasPrefix(c, "machine create") {
				made++
			}
		}
		if want := min(stuck, renewals) + 1; made != want || len(vm.deletes) < want+1 {
			t.Errorf("stuck %d times: made %d, deleted %d", stuck, made, len(vm.deletes))
		}
		if packs := vm.packs.Load(); ok != (packs == 1) {
			t.Errorf("stuck %d times: packed %d times", stuck, packs)
		}
	}
}

// smolvm on Windows names the pack <out>.exe.smolmachine: it's the template.
func TestBuildWindowsPackName(t *testing.T) {
	tp := plan(t)
	b := &Builder{VM: &fakeVM{windows: true}}
	if err := b.Build(context.Background(), tp); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(tp.Path); err != nil || string(b) != "pack" {
		t.Errorf("template %q, %v", b, err)
	}
}

func TestBuildFailureLeavesNoTemplate(t *testing.T) {
	tp := plan(t)
	vm := &fakeVM{failOn: "cat " + Marker}
	b := &Builder{VM: vm}
	err := b.Build(context.Background(), tp)
	if err == nil || !strings.Contains(err.Error(), "init didn't finish") {
		t.Fatalf("err = %v", err)
	}
	if ok, _ := b.Have(context.Background(), tp); ok {
		t.Error("a failed build left a template")
	}
	if vm.packs.Load() != 0 {
		t.Error("packed after a failed init")
	}
	if _, err := os.Stat(filepath.Join(tp.BuildDir, "init.sh")); err != nil {
		t.Errorf("build files gone after a failure (kept for debugging): %v", err)
	}
	if vm.deletes[len(vm.deletes)-1] != "agentyard-build-"+tp.Hash {
		t.Error("build VM not cleaned up")
	}
}

func TestConcurrentBuildsBuildOnce(t *testing.T) {
	tp := plan(t)
	vm := &fakeVM{delay: 50 * time.Millisecond}
	// Two builders stand in for two processes: only the flock is shared.
	b1, b2 := &Builder{VM: vm}, &Builder{VM: vm}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		b := b1
		if i%2 == 1 {
			b = b2
		}
		wg.Go(func() { errs[i] = b.Build(context.Background(), tp) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := vm.packs.Load(); n != 1 {
		t.Errorf("packed %d times, want 1", n)
	}
}

func TestLockHonoursContext(t *testing.T) {
	tp := plan(t)
	b := &Builder{VM: &fakeVM{}}
	unlock, err := (&Builder{}).lock(context.Background(), filepath.Dir(tp.Path), tp.Hash, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := b.Build(ctx, tp); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

// Layer keys name the guest's architecture: pin it, so expected output is
// the same on every host.
func init() { layer.GuestArch = func() string { return "arm64" } }

// A pack an older agentyard made (packed --outbound-localhost-only, which
// smolvm 1.45 won't make a machine from) has no closed mark: it isn't a
// cached template, and a build makes it again, in its place.
func TestAnOldPackIsBuiltAgain(t *testing.T) {
	ctx := context.Background()
	vm := &fakeVM{}
	b := &Builder{VM: vm}
	tp := plan(t)
	os.MkdirAll(filepath.Dir(tp.Path), 0o755)
	if err := os.WriteFile(tp.Path, []byte("old pack"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.Have(ctx, tp); ok {
		t.Fatal("a pack with no closed mark counts as cached")
	}
	if err := b.Build(ctx, tp); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(tp.Path); string(got) != "pack" {
		t.Errorf("the template is %q, not the new pack", got)
	}
	if ok, _ := b.Have(ctx, tp); !ok {
		t.Error("no template after the build")
	}
}
