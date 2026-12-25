package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/daemon"
)

// A daemon stopped on purpose isn't one that died, and nothing but the user
// starts one again: not an agent opening by itself, not another machine's
// daemon, not a second down.
func TestStoppedOnPurposeStaysStopped(t *testing.T) {
	f := newFixture(t)
	starts := 0
	f.env.StartDaemon = func(context.Context, string, string) error {
		starts++
		return errors.New("started one")
	}
	dir := f.env.dir()
	g := NewGUI(f.env, "")
	defer g.Close()
	if err := os.WriteFile(daemon.PIDFile(dir), []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !g.DaemonDied() {
		t.Error("one that left its pid file didn't die")
	}
	if f.run("link", "--stdio", "--autostart"); starts != 1 {
		t.Errorf("a link starts a daemon where one died: %d", starts)
	}

	stopped := filepath.Join(dir, "agentyardd.stopped")
	if err := os.WriteFile(stopped, []byte("agentyard down: every agent stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	starts = 0
	if g.DaemonDied() {
		t.Error("a stopped daemon counts as dead: the app would start it")
	}
	if _, err := g.OpenRunning(t.Context(), "backend"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("OpenRunning: %v", err)
	}
	if err := g.Backend().Stop(t.Context(), "backend"); err != nil {
		t.Errorf("stop: %v", err)
	}
	f.out.Reset()
	if code := f.run("link", "--stdio", "--autostart"); code != 3 || !strings.Contains(f.out.String(), "was stopped on that machine") {
		t.Errorf("link: %d %q", code, f.out.String())
	}
	f.out.Reset()
	if code := f.run("down"); code != 0 || !strings.Contains(f.out.String(), "stopped already") {
		t.Errorf("down again: %d %q %q", code, f.out.String(), f.err.String())
	}
	if starts != 0 {
		t.Errorf("started %d daemons", starts)
	}

	// The user opening an agent is a start.
	if _, err := g.Open(t.Context(), "backend"); err == nil || starts != 1 {
		t.Errorf("open: %v, %d starts", err, starts)
	}
	// A down cut short may have left agents running: only a daemon stops them.
	if err := os.WriteFile(stopped, []byte("agentyard down\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f.run("down"); starts != 2 {
		t.Errorf("down after one cut short: %d starts", starts)
	}
}

// down where no daemon has ever run starts none: it would set the machine up
// (download Rex) only to stop what isn't there.
func TestDownWhereNoneRan(t *testing.T) {
	f := newFixture(t)
	starts := 0
	f.env.StartDaemon = func(context.Context, string, string) error {
		starts++
		return errors.New("started one")
	}
	for _, x := range []string{daemon.AuditFile(f.env.dir()), daemon.PIDFile(f.env.dir())} {
		_ = os.Remove(x)
	}
	if code := f.run("down"); code != 0 || starts != 0 || !strings.Contains(f.out.String(), "stopped already") {
		t.Errorf("down: exit %d, %d starts: %q %q", code, starts, f.out.String(), f.err.String())
	}
	if err := os.WriteFile(daemon.AuditFile(f.env.dir()), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if f.run("down"); starts != 1 {
		t.Errorf("down where one ran and is gone: %d starts", starts)
	}
}
