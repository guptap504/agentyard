package versions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// ahead is a world whose machine can have a tool and what have says,
// with what's removed in did.
func ahead(t *testing.T, have map[string]Have) *world {
	w := newWorld(t)
	w.c.Can = func() map[string]Have { w.mu.Lock(); defer w.mu.Unlock(); return have }
	w.c.Remove = func(_ context.Context, name string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.did = append(w.did, "remove "+name)
		return w.noRoom
	}
	w.m = New(w.c)
	return w
}

func available(m *Manager) string {
	var out []string
	for _, s := range m.Available() {
		line := s.Harness + " " + s.Text()
		if s.Removable {
			line += " (removable)"
		}
		out = append(out, line)
	}
	return strings.Join(out, ", ")
}

func TestPreinstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := ahead(t, map[string]Have{"one": {Here: true}, "tool": {}})
		publish("tool", "1.1.0", nil)
		stop := w.run()
		time.Sleep(time.Hour)
		if got := available(w.m); got != "tool not installed" {
			t.Errorf("available: %s", got)
		}
		w.tries()
		done := make(chan error, 1)
		go func() { done <- w.m.Preinstall(t.Context(), "tool", "") }()
		synctest.Wait()
		if got := available(w.m); got != "tool checking that The tool 1.1.0 works here" {
			t.Errorf("while it's installed: %s", got)
		}
		if err := w.m.Preinstall(t.Context(), "tool", ""); err == nil || !strings.Contains(err.Error(), "being installed already") {
			t.Errorf("twice at once: %v", err)
		}
		if err := w.m.Remove(t.Context(), "tool"); err == nil {
			t.Error("removed while it's installed")
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := w.tries(); got != "tool 1.1.0" {
			t.Errorf("tried %s", got)
		}
		// Now it's looked after with no agent, also by the next daemon, and
		// said to be here by a program that reads the record.
		w.is("tool", "1.1.0", Current, "up to date")
		if got := available(w.m); got != "" {
			t.Errorf("still available: %s", got)
		}
		stop()
		w.m = New(w.c)
		stop = w.run()
		publish("tool", "1.2.0", nil)
		time.Sleep(25 * time.Hour)
		w.is("tool", "1.2.0", Current, "up to date")
		w.mu.Lock()
		pruned := slices.Contains(w.did, "keep tool 1.1.0,1.2.0")
		w.mu.Unlock()
		if !pruned {
			t.Errorf("the ones before aren't pruned: %q", w.did)
		}
		all := w.m.Status()
		if len(all) != 2 || all[0].Removable || !all[1].Removable {
			t.Errorf("removable: %+v", all)
		}
		if all := Read(w.home, map[string][]string{"one": nil}); len(all) != 2 || all[1].Version != "1.2.0" {
			t.Errorf("read: %+v", all)
		}

		// An agent of it: it can't be removed until that's gone.
		w.mu.Lock()
		w.agents["tool"] = nil
		w.mu.Unlock()
		if err := w.m.Remove(t.Context(), "tool"); err == nil || w.m.Status()[1].Removable {
			t.Errorf("removed under an agent: %v", err)
		}
		w.mu.Lock()
		delete(w.agents, "tool")
		w.noRoom = errors.New("the disk is read-only")
		w.mu.Unlock()
		if err := w.m.Remove(t.Context(), "tool"); !errors.Is(err, w.noRoom) || len(w.m.Status()) != 2 {
			t.Errorf("one that can't be removed is forgotten: %v", err)
		}
		w.mu.Lock()
		w.noRoom = nil
		w.mu.Unlock()
		if err := w.m.Remove(t.Context(), "tool"); err != nil {
			t.Fatal(err)
		}
		if got := available(w.m); got != "tool not installed" || len(w.m.Status()) != 1 {
			t.Errorf("removed: %s; %+v", got, w.m.Status())
		}
		publish("tool", "1.3.0", nil)
		w.tries()
		time.Sleep(48 * time.Hour)
		if got := w.tries(); got != "" {
			t.Errorf("one that was removed is tried: %s", got)
		}
		stop()
	})
}

// A version of the user's choice is the one agents stay on. If it can't be
// had, what they'd use is what it was.
func TestPreinstallChosen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := ahead(t, map[string]Have{"tool": {}})
		publish("tool", "1.1.0", nil)
		stop := w.run()
		if err := w.m.Preinstall(t.Context(), "tool", "1.1.0"); err == nil || !strings.Contains(err.Error(), "hasn't passed") {
			t.Errorf("one that never passed: %v", err)
		}
		w.mu.Lock()
		w.noRoom = errors.New("no room")
		w.mu.Unlock()
		if err := w.m.Preinstall(t.Context(), "tool", "1.0.0"); !errors.Is(err, w.noRoom) || harness.Kept("tool") {
			t.Errorf("without room: %v, kept %v", err, harness.Kept("tool"))
		}
		if got := available(w.m); got != "tool not installed" {
			t.Errorf("after a failure: %s", got)
		}
		w.mu.Lock()
		w.noRoom = nil
		w.mu.Unlock()
		if err := w.m.Preinstall(t.Context(), "tool", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(48 * time.Hour)
		w.is("tool", "1.0.0", Current, "you keep it at this version; 1.1.0 is out")
		// And then the newest after all.
		if err := w.m.Preinstall(t.Context(), "tool", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		w.is("tool", "1.1.0", Current, "up to date")
		stop()
	})
}

// What the machine can't have, or has from its setup.
func TestPreinstallRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := ahead(t, map[string]Have{"one": {Here: true}, "tool": {Here: true, Setup: true}})
		if got := available(w.m); got != "tool installed" {
			t.Errorf("setup's own: %s", got)
		}
		for name, want := range map[string]string{"tool": "came with agentyard's setup", "three": "can't have"} {
			if err := w.m.Preinstall(t.Context(), name, ""); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v", name, err)
			}
			if err := w.m.Remove(t.Context(), name); err == nil {
				t.Errorf("%s was removed", name)
			}
		}
		w.c.Can = nil
		if m := New(w.c); m.Available() != nil || m.Preinstall(t.Context(), "tool", "") == nil {
			t.Error("a machine that says nothing of what it can have")
		}
	})
}

// One that can't be tried before an agent has used it is only installed, at
// the version in use, and tried with the next one that's out.
func TestPreinstallFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := ahead(t, map[string]Have{"tool": {}})
		publish("tool", "1.1.0", nil)
		var no error
		w.c.First = func(_ context.Context, rep *progress.Reporter, name string) (bool, error) {
			rep.Info("tool", "getting it", nil)
			return name == "tool", no
		}
		w.m = New(w.c)
		w.hold = "it's tried once an agent's sandbox has been built here"
		no = errors.New("away")
		if err := w.m.Preinstall(t.Context(), "tool", ""); !errors.Is(err, no) || len(w.m.Status()) != 1 {
			t.Errorf("it can't be had: %v", err)
		}
		no = nil
		stop := w.run()
		if err := w.m.Preinstall(t.Context(), "tool", ""); err != nil {
			t.Fatal(err)
		}
		if got := w.tries(); strings.Contains(got, "tool") {
			t.Errorf("tried %s", got)
		}
		synctest.Wait()
		w.is("tool", "1.0.0", Waiting, "1.1.0 waits: it's tried once an agent's sandbox has been built here")
		stop()
	})
}
