package setup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// HasHarness reports whether agentyard installed a copy of harness name in
// this home.
func HasHarness(o Options, name string) bool {
	all, _ := filepath.Glob(filepath.Join(o.installs(), name+"-*", ".installed"))
	return len(all) > 0
}

// DropHarness removes agentyard's own copies of harness name, the one that
// agents without a sandbox are linked to included: no agent uses it. The
// next one that does gets it again.
func DropHarness(o Options, name string) error {
	a, ok := harness.Get(name)
	if !ok {
		return nil
	}
	o.fill()
	name = a.Info().Name
	if h := hostInstallOf(a); h != nil && o.ours(linkedTarget(o.GOOS, o.Home, h.Link)) {
		if err := unlink(o.GOOS, o.Home, h.Link); err != nil {
			return err
		}
		if err := o.record(func(m *Manifest) { delete(m.HostHarnesses, name) }); err != nil {
			return err
		}
	}
	RemoveVersions(o, name, nil)
	return nil
}

// DropSmolvm undoes EnsureSmolvm where no agent runs in a microVM: the home
// is as setup leaves it, without one. The user's own smolvm stays. Callers
// don't call it and EnsureSmolvm at once.
func DropSmolvm(ctx context.Context, o Options) error {
	o.fill()
	// The record first: with a smolvm in it that's gone, setup runs again.
	if err := o.record(func(m *Manifest) { m.Smolvm = nil }); err != nil {
		return err
	}
	if err := unlink(o.GOOS, o.Home, Smolvm); err != nil {
		return err
	}
	RemoveSmolvm(ctx, o, nil)
	return nil
}

// unlink undoes link.
func unlink(goos, home, name string) error {
	p := filepath.Join(BinDir(home), name)
	if goos == "windows" {
		p = linkRecord(home, name)
	}
	if err := os.Remove(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// HarnessHere reports whether a's program is on this computer: the user's own,
// or a copy that agentyard made.
func HarnessHere(o Options, a harness.Adapter) bool {
	if HasHarness(o, a.Info().Name) {
		return true
	}
	h := hostInstallOf(a)
	if h == nil {
		return false
	}
	o.fill()
	for _, p := range o.ownHosts(a.Info(), h) {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}
