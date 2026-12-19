package cli

import (
	"context"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/smolmesh/smolmesh/internal/config"
)

func TestRexTunnel(t *testing.T) {
	home, err := shortTemp(t)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnv(t, home, t.TempDir(), nil)
	var runs [][]string
	var lns []net.Listener
	old := tunnelRun
	t.Cleanup(func() {
		tunnelRun = old
		for _, l := range lns {
			l.Close()
		}
	})
	fail := false
	tunnelRun = func(ctx context.Context, args []string, stderr *strings.Builder) (*exec.Cmd, error) {
		runs = append(runs, args)
		if fail {
			stderr.WriteString("channel_setup_fwd_listener_streamlocal: cannot listen to path")
			cmd := exec.Command("false")
			return cmd, cmd.Start()
		}
		// What ssh -L does: listen on the local socket.
		local := strings.SplitN(args[slices.Index(args, "-L")+1], ":", 2)[0]
		ln, err := net.Listen("unix", local)
		if err != nil {
			return nil, err
		}
		lns = append(lns, ln)
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		cmd := exec.Command("sleep", "30")
		return cmd, cmd.Start()
	}
	var tn tunnels
	t.Cleanup(tn.close)
	h := config.Host{Name: "devbox", URL: "ssh://me@devbox:2222", SSHArgs: []string{"-i", "k"}}
	addr, err := tn.rexTunnel(context.Background(), env, h, "unix:///home/me/.smolmesh/runtime/rex%20x.sock")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(addr, "unix://") || !strings.HasSuffix(addr, "rex-devbox.sock") {
		t.Errorf("addr %q", addr)
	}
	a := strings.Join(runs[0], " ")
	for _, want := range []string{"-N", "ExitOnForwardFailure=yes", "-p 2222", "-i k", ":/home/me/.smolmesh/runtime/rex x.sock", "-- me@devbox"} {
		if !strings.Contains(a, want) {
			t.Errorf("ssh %s: no %q", a, want)
		}
	}
	// Open again: the same tunnel.
	if again, err := tn.rexTunnel(context.Background(), env, h, "unix:///home/me/.smolmesh/runtime/rex%20x.sock"); err != nil || again != addr || len(runs) != 1 {
		t.Errorf("again: %q %v, %d ssh runs", again, err, len(runs))
	}
	// ssh can't forward: its words, and what works instead.
	fail = true
	h2 := config.Host{Name: "other", URL: "ssh://other"}
	if _, err := tn.rexTunnel(context.Background(), env, h2, "/run/rex.sock"); err == nil || !strings.Contains(err.Error(), "cannot listen") || !strings.Contains(err.Error(), "smolmesh attach") {
		t.Errorf("failed forward: %v", err)
	}
	if _, err := tn.rexTunnel(context.Background(), env, h2, ""); err == nil || !strings.Contains(err.Error(), "update") {
		t.Errorf("no address: %v", err)
	}
}

// shortTemp is a temp folder with a path short enough for a unix socket.
func shortTemp(t *testing.T) (string, error) {
	dir, err := os.MkdirTemp("", "smt")
	if err == nil {
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	return dir, err
}
