package template

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/smolmesh/smolmesh/internal/disk"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// A build with too little room fails before its first smolvm call, and
// writes nothing but its lock.
func TestBuildPreflight(t *testing.T) {
	tp := plan(t)
	vm := &fakeVM{}
	free := int64(2 * disk.GB)
	b := &Builder{VM: vm, Disk: &disk.Check{Paths: []string{filepath.Dir(tp.Path)}, Free: func(string) (int64, error) { return free, nil }}}
	err := b.Build(context.Background(), tp)
	var ns *disk.ErrNoSpace
	if !errors.As(err, &ns) || ns.Need != 3*disk.GB || ns.What != "build template "+tp.Hash {
		t.Fatalf("build: %v", err)
	}
	if len(vm.calls)+len(vm.deletes) > 0 {
		t.Errorf("smolvm was called: %v %v", vm.calls, vm.deletes)
	}
	if _, err := os.Stat(tp.BuildDir); err == nil {
		t.Error("the build dir was written")
	}
	free = 50 * disk.GB
	if err := b.Build(context.Background(), tp); err != nil {
		t.Fatal(err)
	}
}

func TestLocks(t *testing.T) {
	dir := t.TempDir()
	if Building(dir, "abc") {
		t.Error("building with no lock file")
	}
	unlock, err := (&Builder{}).lock(context.Background(), spec.TemplatePlan{Hash: "abc", Path: filepath.Join(dir, "abc.smolmachine")}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if !Building(dir, "abc") {
		t.Error("not building while the lock is held")
	}
	if _, ok, _ := TryLock(dir, "abc"); ok {
		t.Error("TryLock took a held lock")
	}
	unlock()
	if Building(dir, "abc") {
		t.Error("building after unlock")
	}
	if got := ExpectedSize(dir); got != DefaultSize {
		t.Errorf("expected size %d", got)
	}
	os.WriteFile(filepath.Join(dir, "x.smolmachine"), make([]byte, 10), 0o644)
	f, _ := os.Create(filepath.Join(dir, "big.smolmachine"))
	f.Truncate(2 * disk.GB)
	f.Close()
	if got := ExpectedSize(dir); got != 2*disk.GB || BuildNeeds(got) != 6*disk.GB || BuildNeeds(DefaultSize) != 3*disk.GB {
		t.Errorf("expected size %d", got)
	}
}
