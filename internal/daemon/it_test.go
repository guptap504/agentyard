package daemon

// TestITLifecycle runs the real daemon (smolvm, a throwaway Rex server, the
// template builder, the Claude adapter) on one agent and no prompts: up,
// restart (--continue), a daemon restart that adopts the running agent,
// stop (block closed, VM stopped), and a person closing the window. It
// needs AGENTYARD_IT=1, smolvm, rex, the guest build (make guest) and
// AGENTYARD_CLAUDE_TOKEN_FILE (the Keychain is never read in tests).

import (
	"bytes"
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
)

// The daemon starts its own program for an agent's window (agentyard guest
// window). Here that's this test's binary, which would run every test again,
// each with a daemon of its own: it's the agentyard AGENTYARD_IT_EXE names.
func init() {
	if len(os.Args) < 2 || os.Args[1] != "guest" {
		return
	}
	if len(os.Args) == 6 && os.Args[3] == setup.Browser { // guest check browser DIR PROGRAM: for TestInstallBrowser
		checkBrowser(os.Args[4])
		os.Exit(0)
	}
	if len(os.Args) == 7 && os.Args[3] == setup.AdBlocker { // and with BROWSER
		checkAdBlocker(os.Args[4], os.Args[6])
		os.Exit(0)
	}
	c := exec.Command(cmp.Or(os.Getenv("AGENTYARD_IT_EXE"), "false"), os.Args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	_ = c.Run()
	os.Exit(c.ProcessState.ExitCode() & 0xff)
}

func TestITLifecycle(t *testing.T) {
	testkit.RequireIT(t)
	if os.Getenv("AGENTYARD_IT_EXE") == "" {
		t.Skip("AGENTYARD_IT_EXE names no agentyard for this machine")
	}
	if os.Getenv(claude.EnvTokenFile) == "" {
		t.Skip("set " + claude.EnvTokenFile)
	}
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(file), "../..")
	guest := filepath.Join(repo, "bin", "linux-arm64", "agentyard")
	if _, err := os.Stat(guest); err != nil {
		t.Skip("no guest build: make guest")
	}
	home := testkit.ITHome(t) // shares the default template with the other IT tests
	const name = "smtest-d-life"
	ws := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(ws, os.DirFS(filepath.Join(repo, "internal/testkit/testdata/fixtures/backend"))); err != nil {
		t.Fatal(err)
	}
	// The IT home is shared: this test's mesh.yaml goes in a home of its
	// own that links the shared templates.
	dir := testkit.ShortDir(t)
	os.Symlink(filepath.Join(home, "templates"), filepath.Join(dir, "templates"))
	os.WriteFile(filepath.Join(dir, "mesh.yaml"), []byte("projects:\n  "+name+": { path: "+ws+", model: haiku, memory: 2048, windows: { shell: {} } }\n"), 0o600)

	rexDir, _ := os.MkdirTemp("", "smdr-")
	t.Cleanup(func() { os.RemoveAll(rexDir) })
	addr := "unix://" + filepath.Join(rexDir, "rx.sock")
	os.WriteFile(filepath.Join(rexDir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(rexDir, "state"), "--config", filepath.Join(rexDir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() })
	rex := func(args ...string) string {
		out, _ := exec.Command("rex", append([]string{"-S", addr, "--autostart=false"}, args...)...).CombinedOutput()
		return string(out)
	}
	waitFor(t, func() bool { return strings.Contains(rex("api", "call", "server.status"), "instance_id") })

	vm := smolvm.New(dir)
	running := func() bool { // its machine, whose name has this home's prefix
		ms, _ := vm.List(context.Background())
		return slices.ContainsFunc(ms, func(m driver.Machine) bool { return m.Labels[spec.LabelAgent] == name && m.Running })
	}
	t.Cleanup(func() {
		ms, _ := vm.List(context.Background())
		for _, m := range ms {
			if m.Labels[spec.LabelAgent] == name {
				vm.Delete(context.Background(), m.Name)
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	var logBuf syncBuffer
	runDaemon := func() (stop func()) {
		dctx, dcancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			done <- Run(dctx, Options{Dir: dir, UserHome: os.Getenv("HOME"), RexServer: addr, TZ: "UTC", Getenv: os.Getenv, Log: &logBuf, GuestBinary: guest})
		}()
		waitLong(t, 20*time.Second, func() bool {
			select {
			case err := <-done:
				t.Fatalf("daemon: %v\n%s", err, logBuf.String())
			default:
			}
			_, err := control.Dial(ctx, dir)
			return err == nil
		})
		return func() {
			dcancel()
			if err := <-done; err != nil {
				t.Errorf("daemon: %v", err)
			}
		}
	}
	c := func() *control.Client {
		cl, err := control.Dial(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	stateIs := func(want state.State, within time.Duration) {
		t.Helper()
		waitLong(t, within, func() bool {
			live, err := c().Live(ctx)
			return err == nil && live[name].State == want
		})
	}

	stop := runDaemon()
	start := time.Now()
	res, err := c().Open(ctx, name)
	if err != nil {
		t.Fatalf("open: %v\n%s", err, logBuf.String())
	}
	if strings.Join(res.Windows, ",") != "agent,shell" {
		t.Errorf("open windows = %v", res.Windows)
	}
	stateIs(state.Idle, 3*time.Minute)
	t.Logf("open → idle in %s", time.Since(start).Round(time.Millisecond))

	if err := c().Restart(ctx, name); err != nil {
		t.Fatal(err)
	}
	stateIs(state.Idle, time.Minute)

	// A daemon restart: the agent keeps running and is adopted, unknown
	// until its next hook.
	stop()
	stop = runDaemon()
	live, _ := c().Live(ctx)
	if st := live[name].State; st != state.Unknown && st != state.Idle {
		t.Errorf("after a daemon restart: %s", st)
	}
	if !running() {
		t.Error("the daemon restart stopped the VM")
	}

	// agentyard stop: block closed, VM stopped.
	if err := c().Stop(ctx, name); err != nil {
		t.Fatal(err)
	}
	stateIs(state.Stopped, 30*time.Second)
	if running() {
		t.Error("stop left the VM running")
	}
	if strings.Contains(rex("window", "ls", "-s", name), "agent") {
		t.Errorf("stop left the agent window: %s", rex("window", "ls", "-s", name))
	}

	// Up again, then a person closes the window: a stop, no respawn.
	if _, err := c().Up(ctx, []string{name}); err != nil {
		t.Fatal(err)
	}
	stateIs(state.Idle, time.Minute)
	rex("window", "close", "-s", name, "agent")
	stateIs(state.Stopped, 30*time.Second)
	time.Sleep(5 * time.Second)
	if live, _ := c().Live(ctx); live[name].State != state.Stopped {
		t.Errorf("respawned after a window close: %s", live[name].State)
	}
	stop()
	t.Logf("daemon log:\n%s", logBuf.String())
}

func waitLong(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s", d)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
