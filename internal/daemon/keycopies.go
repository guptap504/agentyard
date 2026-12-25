package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// keepKeyCopies deletes agentyard's copies of API keys that no agent has a
// use for, at the start and once mesh.yaml or an agent's state changed: of
// agents that are gone, and of logins and harnesses they no longer have.
func (d *Daemon) keepKeyCopies(ctx context.Context) {
	own := func() []string { return creds.KeyFiles(d.local()) }
	if err := creds.ListKeyCopies(d.o.Dir, own()); err != nil {
		d.log.Warn("the copies of API keys", "error", err.Error())
	}
	d.lookAtKeyCopies()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.keyCopies:
		}
		gone, err := creds.DropKeyCopies(d.o.Dir, own(), func(c creds.KeyCopy) bool { return !d.usesKeyCopy(c) })
		for _, c := range gone {
			d.log.Info("deleted agentyard's copy of an API key that isn't used any more", "agent", c.Agent, "file", c.File)
		}
		if err != nil {
			d.log.Warn("deleting unused copies of API keys", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// lookAtKeyCopies has keepKeyCopies look again.
func (d *Daemon) lookAtKeyCopies() {
	d.lookAtUnused()
	select {
	case d.keyCopies <- struct{}{}:
	default:
	}
}

// usesKeyCopy reports whether an agent has a use for the copy: its settings
// name it, or what runs now was started with it.
func (d *Daemon) usesKeyCopy(c creds.KeyCopy) bool {
	s, removed := d.Broker.Spec(c.Agent)
	if s != nil && !removed && creds.OwnKeyCopy(c, s) {
		return true
	}
	if s == nil { // in mesh.yaml, but its settings don't resolve
		m := d.Broker.Mesh()
		if p := m.Project(c.Agent); p != nil && p.Host == "" || m.Orchestrator(c.Agent) != nil {
			return true
		}
	}
	if _, broken := d.Broker.SpecErrors()[c.Agent]; broken {
		return true
	}
	live, _ := d.Live(d.ctx)
	for addr, l := range live {
		name, _, worker := strings.Cut(addr, "#")
		if name == c.Agent && keyCopyInUse(l, removed || worker) {
			return true
		}
	}
	return false
}

// keyCopyInUse: what runs may be on other settings than the agent's current
// ones.
func keyCopyInUse(l registry.Live, other bool) bool {
	switch {
	case l.State == "" || l.State == state.Stopped || l.State == state.Error && l.StateReason.StartFailed():
		return false
	case other || l.State == state.Starting || l.State == state.Building:
		return true
	}
	return l.Stale == nil || *l.Stale
}
