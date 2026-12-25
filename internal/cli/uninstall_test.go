package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// fakeUninstallDaemon is a daemon for the uninstall's stop: its agents,
// and whether down works.
type fakeUninstallDaemon struct {
	lifecycler
	mu      sync.Mutex
	live    map[string]registry.Live
	downErr error
	down    bool
	pid     int
	onDown  func() // after down has answered
	asked   int    // times it was asked to end (shutdown)
	ends    bool   // and it does
	hangs   bool   // it answers nothing
}

func (f *fakeUninstallDaemon) Live(context.Context) (map[string]registry.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live, nil
}

func (f *fakeUninstallDaemon) Down(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.downErr != nil {
		return nil, f.downErr
	}
	f.down = true
	if f.onDown != nil {
		defer func() { go f.onDown() }()
	}
	return map[string]string{"api": "stopped"}, nil
}

func (f *fakeUninstallDaemon) Shutdown(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	f.down = f.down || f.ends
	return nil
}

func (f *fakeUninstallDaemon) Status(context.Context) (control.Status, error) {
	if f.hangs {
		return control.Status{}, control.ErrStuck
	}
	return control.Status{Daemon: &control.DaemonInfo{PID: f.pid}}, nil
}

func (f *fakeUninstallDaemon) gone() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.down }

type uninstallVMs struct {
	ms      []smolvm.MachineInfo
	stopped []string
}

func (v *uninstallVMs) Machines(context.Context) ([]smolvm.MachineInfo, error) { return v.ms, nil }
func (v *uninstallVMs) Delete(context.Context, string) error                   { return nil }
func (v *uninstallVMs) Stop(_ context.Context, name string) error {
	v.stopped = append(v.stopped, name)
	return nil
}

func uninstallEnv(t *testing.T, d *fakeUninstallDaemon) (Env, *bytes.Buffer, *[]int) {
	t.Helper()
	home, user := t.TempDir(), t.TempDir()
	var out bytes.Buffer
	env := testEnv(t, home, user, func(context.Context, string) (registry.Source, error) {
		if d == nil || d.gone() {
			return nil, registry.ErrNoDaemon
		}
		return d, nil
	})
	env.Stdout = &out
	var killed []int
	was := [4]any{ownProcesses, killProcess, selfExe, processAlive}
	t.Cleanup(func() {
		ownProcesses = was[0].(func(string) ([]ownProc, error))
		killProcess = was[1].(func(int) error)
		selfExe = was[2].(func() (string, error))
		processAlive = was[3].(func(int) bool)
	})
	// The fake pids are no real process's: each is gone once asked.
	processAlive = func(int) bool { return false }
	selfExe = func() (string, error) { return filepath.Join(user, "app", "agentyard.exe"), nil }
	ownProcesses = func(dir string) ([]ownProc, error) {
		if dir != filepath.Join(user, "app") {
			t.Errorf("looked in %s, not the install's folder", dir)
		}
		return []ownProc{{PID: 11, Name: "agentyard-gui.exe"}, {PID: 12, Name: "agentyard.exe"}}, nil
	}
	killProcess = func(pid int) error { killed = append(killed, pid); return nil }
	return env, &out, &killed
}

func TestUninstallList(t *testing.T) {
	d := &fakeUninstallDaemon{live: map[string]registry.Live{
		"web": {State: state.Working}, "api": {State: state.Idle}, "old": {State: state.Stopped}, "far@box": {State: state.Idle},
	}}
	env, out, killed := uninstallEnv(t, d)
	if code := runUninstall(context.Background(), []string{"--list"}, env); code != exitOK {
		t.Fatal(code)
	}
	if out.String() != "api\nweb\n" {
		t.Errorf("--list printed %q", out.String())
	}
	if len(*killed) != 0 || d.gone() {
		t.Error("--list stopped something")
	}
	// No daemon: nothing runs, and none is started.
	env, out, _ = uninstallEnv(t, nil)
	env.StartDaemon = func(context.Context, string, string) error { t.Error("started a daemon"); return nil }
	if code := runUninstall(context.Background(), []string{"--list"}, env); code != exitOK || out.Len() != 0 {
		t.Errorf("%d %q", code, out.String())
	}
}

// A daemon that was killed leaves its agents running, and the uninstaller
// ends them: it asks first, though nothing can say what they do.
func TestUninstallListWithoutADaemon(t *testing.T) {
	env, out, _ := uninstallEnv(t, nil)
	if err := os.WriteFile(filepath.Join(env.dir(), "mesh.yaml"), []byte("version: 1\nprojects:\n  api: { path: "+strconv.Quote(t.TempDir())+", isolation: vm }\n  web: { path: "+strconv.Quote(t.TempDir())+", isolation: vm }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Machines = func(context.Context) ([]driver.Machine, error) {
		return []driver.Machine{{Name: "api-agent", Exists: true, Running: true, Labels: map[string]string{spec.LabelAgent: "api"}}}, nil
	}
	if code := runUninstall(context.Background(), []string{"--list"}, env); code != exitOK || !strings.HasPrefix(out.String(), "api (it may:") || strings.Contains(out.String(), "web") {
		t.Errorf("%d %q", code, out.String())
	}
}

// The clean stop: the app, then down (agents and daemon), then this
// home's VMs that still run (not another home's), then what's left of
// this install's processes.
func TestUninstallStopsCleanly(t *testing.T) {
	d := &fakeUninstallDaemon{live: map[string]registry.Live{"api": {State: state.Idle}}, pid: 99}
	env, out, killed := uninstallEnv(t, d)
	vms := &uninstallVMs{ms: []smolvm.MachineInfo{
		{Name: "api-agent", State: "running", Labels: map[string]string{spec.LabelHome: spec.HomeID(env.dir())}},
		{Name: "theirs", State: "running", Labels: map[string]string{spec.LabelHome: "another"}},
		{Name: "old", State: "stopped", Labels: map[string]string{spec.LabelHome: spec.HomeID(env.dir())}},
	}}
	env.Smolvm = vms
	var rexFor string
	was := StopOwnRex
	t.Cleanup(func() { StopOwnRex = was })
	StopOwnRex = func(_ context.Context, home string) error { rexFor = home; return nil }
	env.StartDaemon = func(context.Context, string, string) error { t.Error("started a daemon"); return nil }

	if code := runUninstall(context.Background(), nil, env); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !d.gone() {
		t.Error("down wasn't asked")
	}
	if slices.Contains(*killed, 99) {
		t.Error("the daemon was ended, though it stopped")
	}
	if !slices.Equal(*killed, []int{11, 11, 12}) { // the app first; then all that's left
		t.Errorf("ended %v", *killed)
	}
	if !slices.Equal(vms.stopped, []string{"api-agent"}) {
		t.Errorf("stopped VMs %v", vms.stopped)
	}
	if rexFor != env.dir() {
		t.Errorf("agentyard's Rex server stopped for %q", rexFor)
	}
	if !strings.Contains(out.String(), "daemon: stopped") {
		t.Errorf("said:\n%s", out)
	}
}

// aliveUntilKilled has d's process run until it ends or is killed, and a
// daemon that's asked to end have little time for it.
func aliveUntilKilled(t *testing.T, d *fakeUninstallDaemon, killed *[]int) {
	t.Helper()
	processAlive = func(pid int) bool { return pid == d.pid && !d.gone() && !slices.Contains(*killed, pid) }
	was := daemonEnds
	daemonEnds = 200 * time.Millisecond
	t.Cleanup(func() { daemonEnds = was })
}

// A daemon whose agents don't stop is asked to end all the same, and one
// that doesn't is ended by its pid, within the timeout.
func TestUninstallForcesWhatDoesntStop(t *testing.T) {
	for _, ends := range []bool{false, true} {
		d := &fakeUninstallDaemon{downErr: errors.New("stuck"), pid: 99, ends: ends}
		env, _, killed := uninstallEnv(t, d)
		aliveUntilKilled(t, d, killed)
		start := time.Now()
		code := runUninstall(context.Background(), []string{"--timeout", "200ms"}, env)
		if code != exitFail {
			t.Errorf("exit %d: the stop failed, and says so", code)
		}
		if slices.Contains(*killed, 99) == ends || d.asked != 1 {
			t.Errorf("ends %v: asked %d times, killed %v", ends, d.asked, *killed)
		}
		if time.Since(start) > 10*time.Second {
			t.Error("the timeout wasn't kept")
		}
	}
}

// A restart asks the daemon to end, by the same request on every OS; only
// one that doesn't is killed, and then no other is started before it's gone.
func TestRestartAsksTheDaemonToEnd(t *testing.T) {
	for _, ends := range []bool{true, false} {
		d := &fakeUninstallDaemon{pid: 99, ends: ends}
		env, _, killed := uninstallEnv(t, d)
		aliveUntilKilled(t, d, killed)
		started := 0
		env.StartDaemon = func(context.Context, string, string) error {
			started++
			if processAlive(99) {
				t.Error("started beside the old one")
			}
			return nil
		}
		pid, err := env.restartDaemon(context.Background())
		if err != nil || pid != 99 || started != 1 || d.asked != 1 {
			t.Errorf("ends %v: pid %d, %v; started %d, asked %d times", ends, pid, err, started, d.asked)
		}
		if slices.Contains(*killed, 99) == ends {
			t.Errorf("ends %v: killed %v", ends, *killed)
		}
	}
}

// One that has left the CLI without an answer for seconds is asked too, and
// not waited for as long.
func TestRestartOfOneThatHangs(t *testing.T) {
	d := &fakeUninstallDaemon{pid: 99, hangs: true}
	env, _, killed := uninstallEnv(t, d)
	aliveUntilKilled(t, d, killed)
	was, held := stuckEnds, heldDaemon
	daemonEnds, stuckEnds, heldDaemon = time.Minute, 100*time.Millisecond, func(string) bool { return true }
	defer func() { stuckEnds, heldDaemon = was, held }()
	os.WriteFile(daemon.PIDFile(env.dir()), []byte("99"), 0o600)
	env.StartDaemon = func(context.Context, string, string) error { return nil }
	start := time.Now()
	if pid, err := env.restartDaemon(context.Background()); err != nil || pid != 99 || d.asked != 1 || !slices.Contains(*killed, 99) {
		t.Errorf("pid %d, %v; asked %d times, killed %v", pid, err, d.asked, *killed)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("it was waited for as if it answered")
	}
}

// A daemon that has stopped answering still runs a moment: it writes its
// last log line and closes its files. --purge waits for it to be gone
// (on Windows an open file can't be removed), so nothing it writes last
// is left behind.
func TestUninstallPurgeWaitsForTheDaemonToExit(t *testing.T) {
	d := &fakeUninstallDaemon{live: map[string]registry.Live{"api": {State: state.Idle}}, pid: 99}
	env, _, _ := uninstallEnv(t, d)
	home := env.dir()
	os.MkdirAll(filepath.Join(home, "runtime"), 0o755)
	os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte("projects: {}\n"), 0o644)
	// Once down has answered, it exits 300 ms later, writing as it goes.
	var exited atomic.Bool
	var once sync.Once
	processAlive = func(pid int) bool {
		if pid != 99 {
			return false
		}
		if d.gone() {
			once.Do(func() {
				time.AfterFunc(300*time.Millisecond, func() {
					// What it holds open outlives a removal on Windows:
					// here, its last write puts the folder back.
					os.MkdirAll(home, 0o755)
					os.WriteFile(filepath.Join(home, "agentyardd.log"), []byte("shutting down\n"), 0o644)
					exited.Store(true)
				})
			})
		}
		return !exited.Load()
	}
	d.onDown = func() { processAlive(99) }
	if code := runUninstall(context.Background(), []string{"--purge"}, env); code != exitOK {
		t.Fatal(code)
	}
	time.Sleep(500 * time.Millisecond) // past its exit either way
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the purge ran before the daemon was gone: %v", err)
	}
}

// --purge removes the agentyard home, and only one.
func TestUninstallPurge(t *testing.T) {
	env, _, _ := uninstallEnv(t, nil)
	home := env.dir()
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte("projects: {}\n"), 0o644)
	if code := runUninstall(context.Background(), []string{"--purge"}, env); code != exitOK {
		t.Fatal(code)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the home is still there: %v", err)
	}

	// A folder that isn't an agentyard home stays.
	env, _, _ = uninstallEnv(t, nil)
	os.WriteFile(filepath.Join(env.dir(), "notes.txt"), []byte("mine"), 0o644)
	if code := runUninstall(context.Background(), []string{"--purge"}, env); code != exitFail {
		t.Errorf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(env.dir(), "notes.txt")); err != nil {
		t.Error("removed a folder that isn't an agentyard home")
	}
	// Never the user's home.
	env, _, _ = uninstallEnv(t, nil)
	env.Getenv = func(k string) string {
		if k == "AGENTYARD_HOME" {
			return env.UserHome
		}
		return ""
	}
	os.WriteFile(filepath.Join(env.UserHome, "mesh.yaml"), nil, 0o644)
	if err := purgeHome(env); err == nil {
		t.Error("would remove the user's home")
	}
}

// agentyard down and the app's Stop agentyard… stop what the uninstaller
// stops cleanly (stopAgentyard): every agent, the daemon, agentyard's own
// Rex server; without ending anything by force.
func TestDownAndTheAppStopTheSame(t *testing.T) {
	for _, via := range []string{"down", "app"} {
		t.Run(via, func(t *testing.T) {
			d := &fakeUninstallDaemon{live: map[string]registry.Live{"api": {State: state.Idle}}, pid: 99}
			env, out, killed := uninstallEnv(t, d)
			var rexFor string
			was := StopOwnRex
			t.Cleanup(func() { StopOwnRex = was })
			StopOwnRex = func(_ context.Context, home string) error { rexFor = home; return nil }
			var said []string
			var err error
			if via == "down" {
				err = runDown(context.Background(), nil, env)
				said = strings.Split(strings.TrimSpace(out.String()), "\n")
			} else {
				err = newUIBackend(env).Down(context.Background(), func(l string) { said = append(said, l) })
			}
			if err != nil {
				t.Fatal(err)
			}
			if !d.gone() || rexFor != env.dir() {
				t.Errorf("down %v, Rex server stopped for %q", d.gone(), rexFor)
			}
			if !slices.Equal(said, []string{"api: stopped", "daemon: stopped"}) {
				t.Errorf("said %q", said)
			}
			if len(*killed) != 0 {
				t.Errorf("ended %v: only the uninstaller ends what's left", *killed)
			}
		})
	}
}
