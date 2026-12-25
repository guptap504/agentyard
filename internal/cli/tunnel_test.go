package cli

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/rexattach"
)

func TestRexTunnel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forwards no sockets: tunnel_pipe_test.go")
	}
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
		local, _, _ := strings.Cut(args[slices.Index(args, "-L")+1], ":")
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
	addr, err := tn.rexTunnel(context.Background(), env, h, "unix:///home/me/.agentyard/runtime/rex%20x.sock")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(addr, "unix://") || !strings.HasSuffix(addr, "rex-devbox.sock") {
		t.Errorf("addr %q", addr)
	}
	a := strings.Join(runs[0], " ")
	for _, want := range []string{"-N", "ExitOnForwardFailure=yes", "-p 2222", "-i k", ":/home/me/.agentyard/runtime/rex x.sock", "-- me@devbox"} {
		if !strings.Contains(a, want) {
			t.Errorf("ssh %s: no %q", a, want)
		}
	}
	// Open again: the same tunnel.
	if again, err := tn.rexTunnel(context.Background(), env, h, "unix:///home/me/.agentyard/runtime/rex%20x.sock"); err != nil || again != addr || len(runs) != 1 {
		t.Errorf("again: %q %v, %d ssh runs", again, err, len(runs))
	}
	// ssh can't forward: its words, and what works instead.
	fail = true
	h2 := config.Host{Name: "other", URL: "ssh://other"}
	if _, err := tn.rexTunnel(context.Background(), env, h2, "/run/rex.sock"); err == nil || !strings.Contains(err.Error(), "cannot listen") || !strings.Contains(err.Error(), "agentyard attach") {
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

// TestLeftoverTunnelStopped: a tunnel's ssh left by an app that was
// killed is stopped before a new one starts, and a process that merely
// reuses its pid is not.
func TestLeftoverTunnelStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forwards no sockets: there's no ssh -L to leave over")
	}
	home, err := shortTemp(t)
	if err != nil {
		t.Fatal(err)
	}
	local := tunnelSocket(home, "devbox")
	os.MkdirAll(filepath.Dir(local), 0o700)
	// start runs a process with args on its command line; the channel
	// closes when it exits.
	start := func(args ...string) (*exec.Cmd, chan struct{}) {
		// "; :" keeps sh from exec'ing sleep, which would drop args from
		// its command line (ssh keeps its own).
		cmd := exec.Command("sh", append([]string{"-c", "sleep 30; :"}, args...)...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		t.Cleanup(func() { cmd.Process.Kill(); <-done })
		return cmd, done
	}
	exited := func(done chan struct{}) bool {
		select {
		case <-done:
			return true
		case <-time.After(2 * time.Second):
			return false
		}
	}

	other, otherDone := start("unrelated")
	os.WriteFile(local+".pid", []byte(strconv.Itoa(other.Process.Pid)), 0o600)
	stopLeftover(local)
	if exited(otherDone) {
		t.Error("stopped a process that doesn't name the tunnel's socket")
	}

	left, leftDone := start(local)
	os.WriteFile(local+".pid", []byte(strconv.Itoa(left.Process.Pid)), 0o600)
	stopLeftover(local)
	if !exited(leftDone) {
		t.Error("the leftover tunnel still runs")
	}
	if _, err := os.Stat(local + ".pid"); !os.IsNotExist(err) {
		t.Errorf("its pid file stays: %v", err)
	}
}

// A connection that dropped took the tunnel along: the next attach of a
// terminal gets another one. So it does when the ssh is still there and
// nothing comes through it: it hasn't noticed yet.
func TestReachAfterADrop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forwards no sockets")
	}
	home, err := shortTemp(t)
	if err != nil {
		t.Fatal(err)
	}
	old, wait := tunnelRun, tunnelWait
	t.Cleanup(func() { tunnelRun, tunnelWait = old, wait })
	tunnelWait = 100 * time.Millisecond
	var ln net.Listener
	runs := 0
	tunnelRun = func(ctx context.Context, args []string, stderr *strings.Builder) (*exec.Cmd, error) {
		runs++
		local, _, _ := strings.Cut(args[slices.Index(args, "-L")+1], ":")
		if ln, err = net.Listen("unix", local); err != nil {
			return nil, err
		}
		cmd := exec.Command("sleep", "30")
		return cmd, cmd.Start()
	}
	os.WriteFile(config.MeshFile(home), []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\n"), 0o600)
	env, hangs := testEnv(t, home, t.TempDir(), nil), false
	env.Look = func(ctx context.Context, o rexattach.LookOptions) (rexattach.Peek, error) {
		if hangs {
			hangs = false
			<-ctx.Done()
			return rexattach.Peek{}, ctx.Err()
		}
		return rexattach.Peek{}, nil
	}
	g := &GUI{b: newUIBackend(env)}
	t.Cleanup(g.tunnels.close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	was := Target{SessionID: "s1", Addr: "unix:///nowhere", host: "devbox", remote: "unix:///run/rex.sock"}
	now, err := g.Reach(ctx, was)
	if err != nil || now.Addr == was.Addr || now.SessionID != "s1" || runs != 1 {
		t.Fatalf("%+v, %v, %d ssh runs", now, err, runs)
	}
	if _, err := g.Reach(ctx, now); err != nil || runs != 1 {
		t.Errorf("nothing happened: %v, %d ssh runs", err, runs)
	}
	ln.Close() // the ssh is gone, and its socket with it
	if again, err := g.Reach(ctx, now); err != nil || again.Addr != now.Addr || runs != 2 {
		t.Errorf("after the drop: %+v, %v, %d ssh runs", again, err, runs)
	}
	hangs = true
	if again, err := g.Reach(ctx, now); err != nil || again.Addr != now.Addr || runs != 3 {
		t.Errorf("after it hung: %+v, %v, %d ssh runs", again, err, runs)
	}
	hangs = true
	if o, err := g.opened(ctx, nil, "api@devbox", control.OpenResult{RemoteHost: "devbox", RexServer: "unix:///run/rex.sock", SessionID: "s1"}); err != nil || o.Addr != now.Addr || runs != 4 {
		t.Errorf("opened as it hung: %+v, %v, %d ssh runs", o, err, runs)
	}
	here := Target{Addr: "unix:///here"}
	if now, err := g.Reach(ctx, here); err != nil || now.Addr != here.Addr || runs != 4 {
		t.Errorf("an agent of this machine: %+v, %v, %d ssh runs", now, err, runs)
	}
}

// A machine that's removed leaves no ssh to it behind in the app.
func TestRemovedHostsTunnelEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forwards no sockets: tunnel_pipe_test.go")
	}
	home, err := shortTemp(t)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnv(t, home, t.TempDir(), nil)
	if err := config.SetHost(config.MeshFile(home), env.UserHome, config.Host{Name: "devbox", URL: "ssh://me@devbox", Home: "~/.agentyard-abc123"}); err != nil {
		t.Fatal(err)
	}
	old := tunnelRun
	t.Cleanup(func() { tunnelRun = old })
	tunnelRun = func(_ context.Context, args []string, _ *strings.Builder) (*exec.Cmd, error) {
		local, _, _ := strings.Cut(args[slices.Index(args, "-L")+1], ":")
		ln, err := net.Listen("unix", local)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { ln.Close() })
		cmd := exec.Command("sleep", "30")
		return cmd, cmd.Start()
	}
	g := NewGUI(env, "")
	t.Cleanup(g.Close)
	if _, err := g.tunnels.rexTunnel(context.Background(), env, config.Host{Name: "devbox", URL: "ssh://me@devbox"}, "unix:///home/me/r.sock"); err != nil {
		t.Fatal(err)
	}
	tn := g.tunnels.m["devbox"]
	if _, err := g.Backend().RemoveHost(context.Background(), "devbox", true, func(progress.Event) {}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tn.done:
	case <-time.After(5 * time.Second):
		t.Error("its ssh still runs")
	}
}
