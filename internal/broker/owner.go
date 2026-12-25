package broker

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/spec"
)

// D2: spawn's recreate path deletes the agent's instance when its labels
// differ from the plan. A VM with the same name can belong to another
// agentyard home (two homes with a project of the same name), or to no
// agentyard at all (one made by hand). Deleting it would destroy someone
// else's agent, so the start refuses instead and says how to fix it.

// foreignVMError is a start refused because a same-named VM isn't this
// home's to delete. It is deterministic: not retried until the VM is gone
// or the spec changes.
type foreignVMError struct {
	vm  string
	why string // "belongs to another agentyard home (agentyard.home=…)"
	fix string // what to do
}

func (e *foreignVMError) Error() string {
	return fmt.Sprintf("a VM named %s %s: %s", e.vm, e.why, e.fix)
}

// foreignVM says whether an existing VM named like the agent's instance is
// someone else's, and if so builds the error. Ours: its agentyard.home label
// is this home's; or, for a VM made before that label, it carries
// agentyard labels and none of its mounts point into another home (its
// /state is under this home, or smolvm didn't list its mounts).
func (b *Broker) foreignVM(m driver.Machine) *foreignVMError {
	if !m.Exists {
		return nil
	}
	cleanThere := "agentyard clean there, or rename this project in mesh.yaml"
	if h := m.Labels[spec.LabelHome]; h != "" {
		if h == spec.HomeID(b.cfg.Dir) {
			return nil
		}
		home := "agentyard.home=" + h
		var homes []string
		if config.SpaceID(b.cfg.Dir) == "" { // a space reads nothing of the default home
			homes = config.Homes(b.cfg.UserHome)
		}
		for _, d := range homes {
			if spec.HomeID(d) == h {
				home = config.AbbrevPath(d, b.cfg.UserHome)
			}
		}
		return &foreignVMError{vm: m.Name, why: "belongs to another agentyard home (" + home + ")", fix: cleanThere}
	}
	for _, f := range m.Mounts {
		if f.Guest == "/state" && !underDir(f.Host, b.cfg.Dir) {
			return &foreignVMError{vm: m.Name, why: "belongs to another agentyard home (its /state is " + config.AbbrevPath(f.Host, b.mesh().Home) + ")", fix: cleanThere}
		}
	}
	if m.Labels[spec.LabelAgent] == "" {
		return &foreignVMError{vm: m.Name, why: "exists, and agentyard didn't make it (it has no agentyard labels)",
			fix: "delete it yourself if it isn't needed (smolvm machine delete --name " + m.Name + "), or rename this project in mesh.yaml"}
	}
	return nil
}

// vmFreed reports whether the VM a foreignVMError named is gone, or is
// this home's now, so the refused start can be tried again.
func (b *Broker) vmFreed(name string) func() bool {
	return func() bool {
		m, err := b.cfg.VM.Machine(context.Background(), name)
		return err == nil && b.foreignVM(m) == nil
	}
}

// underDir reports whether path is dir or inside it, with symlinks in dir
// resolved too (/tmp is /private/tmp on macOS).
func underDir(path, dir string) bool {
	path = filepath.Clean(path)
	roots := []string{filepath.Clean(dir)}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		roots = append(roots, r)
	}
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
