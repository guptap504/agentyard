package cli

import (
	"context"
	"strings"
	"testing"
)

// agentyard shell: a VM shell (or a command) in the session, or a Mac
// shell with --host; no other app is asked to show it.
func TestShell(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		call string
		out  string
	}{
		{"vm shell", nil, "shell frontend host=false ", "frontend: opened window shell in its VM (session frontend)\n"},
		{"command", []string{"--", "nvim", "."}, "shell frontend host=false nvim .", "frontend: opened window nvim in its VM (session frontend)\n"},
		{"host", []string{"--host"}, "shell frontend host=true ", "frontend: opened window mac on the Mac, in the project folder (session frontend)\n"},
		{"no focus", []string{"--no-focus"}, "shell frontend host=false ", "frontend: opened window shell in its VM (session frontend)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			d, _ := serveLife(t, f)
			f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
			args := []string{"shell", "frontend"}
			if len(tc.args) > 0 && tc.args[0] == "--" {
				args = append(args, tc.args...)
			} else {
				args = append(tc.args, "frontend")
				args = append([]string{"shell"}, args...)
			}
			if code := f.run(args...); code != 0 {
				t.Fatalf("shell: %d %q", code, f.err)
			}
			if f.out.String() != tc.out {
				t.Errorf("stdout = %q", f.out)
			}
			if f.err.Len() != 0 {
				t.Errorf("stderr = %q", f.err)
			}
			d.mu.Lock()
			calls := strings.Join(d.calls, ";")
			d.mu.Unlock()
			if calls != tc.call {
				t.Errorf("daemon calls = %q, want %q", calls, tc.call)
			}
		})
	}
}

// rex: vm: open and shell never tell you to change your Rex hosts or
// Rex.app.
func TestRexVMNoRexApp(t *testing.T) {
	for _, cmd := range []string{"open", "shell"} {
		t.Run(cmd, func(t *testing.T) {
			f := newFixture(t)
			d, _ := serveLife(t, f)
			d.rexVM = true
			f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
			if code := f.run(cmd, "frontend"); code != 0 {
				t.Fatalf("%s: %d %q", cmd, code, f.err)
			}
			if out := f.out.String() + f.err.String(); strings.Contains(out, "Rex.app") || strings.Contains(out, "rex hosts add") {
				t.Errorf("%s says: %s", cmd, out)
			}
		})
	}
}

// shell isn't a planned command any more, and the help says what it does.
func TestShellInHelp(t *testing.T) {
	f := newFixture(t)
	f.run("help")
	if !strings.Contains(f.out.String(), "shell <project> [--host] [-- cmd]") || strings.Contains(f.out.String(), "link, shell") {
		t.Errorf("help:\n%s", f.out)
	}
}
