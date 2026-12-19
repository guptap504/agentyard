package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
)

// agentyard shell --host needs no agent; agentyard shell starts it (as open
// does) and opens a VM shell with the focus.
func TestShell(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	d, _ := fakeDaemon(t, "projects:\n  backend: { path: "+root+"/backend }\n")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	host, err := d.Shell(ctx, control.ShellParams{Agent: "backend", Host: true})
	if err != nil {
		t.Fatal(err)
	}
	if !host.Host || host.Started || host.Window != "mac" || host.Block == "" || host.WindowID == "" || host.Session != "backend" {
		t.Errorf("host shell = %+v", host)
	}
	if blk, _ := d.AgentBlock("backend"); blk.ID != "" {
		t.Error("shell --host started the agent")
	}

	sh, err := d.Shell(ctx, control.ShellParams{Agent: "backend", Command: []string{"nvim", "."}})
	if err != nil {
		t.Fatal(err)
	}
	if sh.Host || !sh.Started || sh.Window != "nvim" || sh.Block == "" || sh.SessionID == "" || sh.RexServer != "" {
		t.Errorf("VM shell = %+v", sh)
	}
	if !strings.Contains(strings.Join(sh.Windows, ","), "agent") {
		t.Errorf("windows = %q", sh.Windows)
	}
	if _, err := d.Shell(ctx, control.ShellParams{Agent: "nope"}); err == nil {
		t.Error("no error for an unknown agent")
	}
}

var _ control.Sheller = (*Daemon)(nil) // the control socket serves shell

// agentyard shell --no-focus keeps the session's active window.
func TestShellNoFocus(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	rex := fake.NewRex()
	d, _ := fakeDaemonRex(t, "projects:\n  backend: { path: "+root+"/backend }\n", rex)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	focusOf := func(p control.ShellParams) string {
		t.Helper()
		if _, err := d.Shell(ctx, p); err != nil {
			t.Fatal(err)
		}
		l := rex.Launches()
		for _, a := range l[len(l)-1].Argv {
			if strings.HasPrefix(a, "--focus=") {
				return a
			}
		}
		return "(none)"
	}
	if got := focusOf(control.ShellParams{Agent: "backend"}); got != "--focus=true" {
		t.Errorf("shell: %s, want --focus=true", got)
	}
	if got := focusOf(control.ShellParams{Agent: "backend", NoFocus: true}); got != "--focus=false" {
		t.Errorf("shell --no-focus: %s, want --focus=false", got)
	}
}
