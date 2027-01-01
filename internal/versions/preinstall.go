package versions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// Have is what a machine has of a tool that it can have.
type Have struct {
	Here  bool // it's installed
	Setup bool // setup installs it, so it's not the user's to remove
	Free  bool // no agent needs it: it's the user's to remove whenever it's here
}

// used are what's looked after here: what this machine's agents have, and
// what the user installed ahead of them.
func (m *Manager) used() map[string][]string {
	out := map[string][]string{}
	maps.Copy(out, m.c.Agents())
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, r := range m.recs {
		if _, ok := out[name]; !ok && r.Wanted && !isHarness(name) {
			out[name] = nil
		}
	}
	for name := range maps.Clone(out) { // with its plugin
		if p, ok := partner(Tool{Name: name}); ok && out[p.Name] == nil {
			out[p.Name] = nil
		}
	}
	return out
}

// isHarness: it's on the list or not (list.go), and got for an agent only.
func isHarness(name string) bool { _, ok := harness.Get(name); return ok }

var errHarness = errors.New("a coding agent is added and removed in Coding agents, and its program is got when an agent first needs it")

func (m *Manager) can() map[string]Have {
	if m.c.Can == nil {
		return nil
	}
	return m.c.Can()
}

// Available is what this machine can have besides what Status says: no agent
// uses it, and the user hasn't installed it.
func (m *Manager) Available() []Status {
	can, used := m.can(), m.used()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for _, t := range all() {
		have, ok := can[t.Name]
		if _, has := used[t.Name]; !ok || has || t.Newest == nil {
			continue
		}
		r := m.rec(t.Name)
		s := Status{Harness: t.Name, Label: t.Label, Version: t.inUse(), State: Absent, Kept: r.Kept, Choices: r.choices(t), Doing: m.getting[t.Name]}
		switch {
		case s.Doing != "":
			s.State = Checking
		case have.Here:
			s.State, s.Removable = Idle, !have.Setup
		}
		out = append(out, s)
	}
	return out
}

// Preinstall installs name before any agent needs it, checks it, and has it
// looked after like one that an agent has, until Remove. version is one of
// its Choices, which agents then stay on, or "" for the newest that works.
func (m *Manager) Preinstall(ctx context.Context, name, version string) error {
	if isHarness(name) {
		return errHarness
	}
	t, ok := get(name)
	have, can := m.can()[t.Name]
	if !ok || !can || t.Newest == nil || t.Of != "" {
		return fmt.Errorf("this computer can't have %q", name)
	}
	if have.Setup {
		return errors.New(t.Label + " came with agentyard's setup here")
	}
	name = t.Name
	m.mu.Lock()
	if m.getting[name] != "" {
		m.mu.Unlock()
		return fmt.Errorf("%s is being installed already", t.Label)
	}
	if m.getting == nil {
		m.getting = map[string]string{}
	}
	m.getting[name] = "installing"
	was := *m.rec(name)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.getting, name)
		m.mu.Unlock()
		m.Kick() // a newer one than there is now is tried next
		m.shown()
	}()
	if err := m.choose(name, version); err != nil {
		return err
	}
	chosen := t.inUse()
	if err := m.getNow(ctx, t); err != nil {
		m.change(name, func(r *record) {
			if t.inUse() == chosen {
				r.InUse, r.Before, r.Kept = was.InUse, was.Before, was.Kept
			}
		})
		return err
	}
	m.change(name, func(r *record) {
		r.Wanted = true
		if version == "" && m.c.Now().Sub(r.Looked) > askAgain {
			r.Next = time.Time{} // is there a newer one than what was here?
		}
	})
	m.prune(name)
	return nil
}

func (m *Manager) getNow(ctx context.Context, t Tool) error {
	var rate progress.Rate
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) {
		if e.Msg == "" {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		line := e.Msg
		if e.Bytes != nil {
			line += ": " + progress.BytesLine(*e.Bytes, rate.Add(e.Time, e.Bytes.Done))
		}
		m.getting[t.Name] = line
	}), "", progress.OpSetup, m.c.Now)
	if m.c.First != nil {
		if done, err := m.c.First(ctx, rep, t.Name); done || err != nil {
			return err
		}
	}
	return m.Get(ctx, t.Name, rep)
}

// Remove takes name, which no agent needs, off this machine.
func (m *Manager) Remove(ctx context.Context, name string) error {
	if isHarness(name) {
		return errHarness
	}
	t, ok := get(name)
	if !ok || m.c.Remove == nil || t.Of != "" {
		return fmt.Errorf("there's no %q to remove", name)
	}
	name = t.Name
	can := m.can()[name]
	if _, used := m.c.Agents()[name]; used && !can.Free {
		return fmt.Errorf("an agent on this computer uses %s", t.Label)
	}
	if can.Setup {
		return errors.New(t.Label + " came with agentyard's setup here")
	}
	m.mu.Lock()
	busy := m.getting[name] != "" || m.doing == name
	m.mu.Unlock()
	if busy {
		return fmt.Errorf("%s %s is being installed or checked: try again once that's done", t.Label, harness.Plain(t.inUse()))
	}
	if err := m.c.Remove(ctx, name); err != nil {
		return err
	}
	m.change(name, func(r *record) { r.Wanted, r.Kept = false, false })
	return nil
}
