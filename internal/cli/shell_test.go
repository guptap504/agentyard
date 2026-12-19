package cli

import (
	"context"
	"strings"
	"testing"
)

// agentyard shell: a VM shell (or a command) in the session, or a Mac
// shell with --host; the window is shown in Rex.app.
func TestShell(t *testing.T) {
	app := RexClient{ID: "client:app", Name: "Rex", Local: true}
	for _, tc := range []struct {
		name  string
		args  []string
		call  string
		out   string
		focus string
	}{
		{"vm shell", nil, "shell frontend host=false ", "frontend: opened window shell in its VM (session frontend)\n", "ls ,select  client:app session:1 window:7"},
		{"command", []string{"--", "nvim", "."}, "shell frontend host=false nvim .", "frontend: opened window nvim in its VM (session frontend)\n", "ls ,select  client:app session:1 window:7"},
		{"host", []string{"--host"}, "shell frontend host=true ", "frontend: opened window mac on the Mac, in the project folder (session frontend)\n", "ls ,select  client:app session:1 window:7"},
		{"no focus", []string{"--no-focus"}, "shell frontend host=false ", "frontend: opened window shell in its VM (session frontend)\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			d, _ := serveLife(t, f)
			f.env.RexServer = "unix:///tmp/rx.sock"
			f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
			f.env.RexServer = ""
			rex := &fakeRex{clients: []RexClient{app}}
			f.env.RexApp = rex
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
			d.mu.Lock()
			calls := strings.Join(d.calls, ";")
			d.mu.Unlock()
			if calls != tc.call {
				t.Errorf("daemon calls = %q, want %q", calls, tc.call)
			}
			if got := strings.Join(rex.calls, ","); got != tc.focus {
				t.Errorf("rex calls = %q, want %q", got, tc.focus)
			}
		})
	}
}

// rex: vm: open and shell say how to attach Rex.app to the VM's server,
// and never touch the user's Rex hosts or the default server's app.
func TestRexVMAttachSteps(t *testing.T) {
	for _, cmd := range []string{"open", "shell"} {
		t.Run(cmd, func(t *testing.T) {
			f := newFixture(t)
			d, _ := serveLife(t, f)
			d.rexVM = true
			f.env.RexServer = "unix:///tmp/rx.sock"
			f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
			f.env.RexServer = ""
			rex := &fakeRex{clients: []RexClient{app()}}
			f.env.RexApp = rex
			if code := f.run(cmd, "frontend"); code != 0 {
				t.Fatalf("%s: %d %q", cmd, code, f.err)
			}
			if len(rex.calls) != 0 {
				t.Errorf("asked Rex.app: %q", rex.calls)
			}
			for _, want := range []string{"rex: vm", "rex hosts add frontend-vm unix:///h/.agentyard/rex/frontend.sock", "open session frontend"} {
				if !strings.Contains(f.err.String(), want) {
					t.Errorf("hint %q: no %q", f.err, want)
				}
			}
		})
	}
}

func app() RexClient { return RexClient{ID: "client:app", Name: "Rex", Local: true} }

// shell isn't a planned command any more, and the help says what it does.
func TestShellInHelp(t *testing.T) {
	f := newFixture(t)
	f.run("help")
	if !strings.Contains(f.out.String(), "shell <project> [--host] [-- cmd]") || strings.Contains(f.out.String(), "link, shell") {
		t.Errorf("help:\n%s", f.out)
	}
}
