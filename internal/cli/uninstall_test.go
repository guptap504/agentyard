package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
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
	return map[string]string{"api": "stopped"}, nil
}

func (f *fakeUninstallDaemon) Status(context.Context) (control.Status, error) {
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
	was := [3]any{ownProcesses, killProcess, selfExe}
	t.Cleanup(func() {
		ownProcesses = was[0].(func(string) ([]ownProc, error))
		killProcess = was[1].(func(int) error)
		selfExe = was[2].(func() (string, error))
	})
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

// A daemon that doesn't stop is ended by its pid, within the timeout.
func TestUninstallForcesWhatDoesntStop(t *testing.T) {
	d := &fakeUninstallDaemon{downErr: errors.New("stuck"), pid: 99}
	env, _, killed := uninstallEnv(t, d)
	start := time.Now()
	code := runUninstall(context.Background(), []string{"--timeout", "200ms"}, env)
	if code != exitFail {
		t.Errorf("exit %d: the stop failed, and says so", code)
	}
	if !slices.Contains(*killed, 99) {
		t.Errorf("the daemon wasn't ended: %v", *killed)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the timeout wasn't kept")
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
