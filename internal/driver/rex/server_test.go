package rex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/rexhome"
)

// serverRunner is a rex whose server is up or down; `server start` brings
// it up (or fails, with failStart).
type serverRunner struct {
	mu              sync.Mutex
	up, failStart   bool
	starts, stops   [][]string
	pid, sessions   int
	stopConflict    bool
	failStop        bool
	stoppedByServer bool
	version         string // the server's ("": 1.0.1)
	stdin           string // the last call's
	broken          bool   // the program itself doesn't run
}

func (r *serverRunner) Run(_ context.Context, args []string, stdin []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stdin = string(stdin)
	if r.broken {
		return nil, &Error{Args: args, Err: errors.New("exit status 126"), Stderr: "exec format error"}
	}
	if slices.Equal(args, []string{"version"}) {
		return []byte("rex 1.0.1\n"), nil
	}
	if i := slices.Index(args, "server"); i >= 0 && i+1 < len(args) && args[i+1] == "start" {
		r.starts = append(r.starts, args)
		if r.failStart {
			return nil, &Error{Args: args, Err: errors.New("exit status 1"), Stderr: "Error: cannot listen"}
		}
		r.up = true
		r.pid += 100
		return fmt.Appendf(nil, `{"pid":%d,"log_path":"/s/servers/x.log","rex_version":"1.0.1","started":true}`, r.pid), nil
	}
	if slices.Contains(args, "server.status") {
		if !r.up {
			return nil, &Error{Args: args, Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running at x, and autostart is disabled"}
		}
		return fmt.Appendf(nil, `{"instance_id":"i-%d","pid":%d,"session_count":%d,"started_at":"2026-12-22T01:56:04Z"}`, r.pid, r.pid, r.sessions), nil
	}
	if slices.Contains(args, "server.version") {
		return fmt.Appendf(nil, `{"rex_version":%q}`, cmp.Or(r.version, "1.0.1")), nil
	}
	if slices.Contains(args, "server.stop") {
		r.stops = append(r.stops, args)
		if !r.up {
			return nil, &Error{Args: args, Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running at x, and autostart is disabled"}
		}
		if r.failStop {
			return nil, &Error{Args: args, Err: errors.New("exit status 1"), Stderr: "Error: stop failed"}
		}
		if r.stopConflict {
			return nil, &Error{Args: args, Code: "conflict", Err: errors.New("exit status 1"), Stderr: "Error: server in use (status=409 code=conflict)"}
		}
		r.up = false
		return []byte(`{}`), nil
	}
	return nil, errors.New("unexpected " + strings.Join(args, " "))
}

func (r *serverRunner) Stream(context.Context, []string) (io.ReadCloser, func() error, error) {
	return nil, nil, errors.New("no streams")
}

func (r *serverRunner) set(f func(r *serverRunner)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f(r)
}

func (r *serverRunner) nStarts() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.starts)
}

func TestStartServer(t *testing.T) {
	ctx := context.Background()

	// Running: left alone.
	r := &serverRunner{up: true}
	if started, err := New(WithRunner(r), WithServer("unix:///tmp/x/rx.sock")).StartServer(ctx); started || err != nil || len(r.starts) != 0 {
		t.Errorf("running: started=%v err=%v starts=%q", started, err, r.starts)
	}

	// Your default server is never started.
	r = &serverRunner{}
	if started, err := New(WithRunner(r)).StartServer(ctx); started || err == nil || len(r.starts) != 0 {
		t.Errorf("default: started=%v err=%v starts=%q", started, err, r.starts)
	}

	// Down, a socket: started at that address, with Rex's defaults.
	r = &serverRunner{}
	if started, err := New(WithRunner(r), WithServer("unix:///tmp/x/rx.sock")).StartServer(ctx); !started || err != nil {
		t.Fatalf("socket: started=%v err=%v", started, err)
	}
	if want := []string{"-S", "unix:///tmp/x/rx.sock", "--autostart=false", "server", "start", "--json"}; !slices.Equal(r.starts[0], want) {
		t.Errorf("starts %q, want %q", r.starts, want)
	}

	// Down, another machine's server: not started, and the error says so.
	r = &serverRunner{}
	if _, err := New(WithRunner(r), WithServer("mini")).StartServer(ctx); err == nil || !strings.Contains(err.Error(), "only a local one") || len(r.starts) != 0 {
		t.Errorf("remote: err=%v starts=%q", err, r.starts)
	}

	// The start fails: its error is the reason.
	r = &serverRunner{failStart: true}
	if _, err := New(WithRunner(r), WithServer("unix:///tmp/x/rx.sock")).StartServer(ctx); err == nil || !strings.Contains(err.Error(), "rex server start") {
		t.Errorf("failed start: %v", err)
	}
}

// ownHome is a home short enough for a socket, whatever TMPDIR is.
func ownHome(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "ay")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// The home's own server: started with its state dir and config under the
// home, the config written first, its pid recorded.
func TestOwnStarts(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	if !o.Supervised() {
		t.Fatal("the home's own server isn't supervised")
	}
	started, err := o.Ensure(ctx)
	if !started || err != nil {
		t.Fatalf("started=%v err=%v", started, err)
	}
	want := []string{"-S", rexhome.Addr(home), "--autostart=false", "server", "start", "--json", "--state-dir", rexhome.StateDir(home), "--config", rexhome.ConfigFile(home)}
	if !slices.Equal(r.starts[0], want) {
		t.Errorf("start %q\nwant %q", r.starts[0], want)
	}
	if b, err := os.ReadFile(rexhome.ConfigFile(home)); err != nil || string(b) != rexhome.Config {
		t.Errorf("init.lua: %q %v", b, err)
	}
	var info struct {
		PID int `json:"pid"`
	}
	if b, err := os.ReadFile(rexhome.InfoFile(home)); err != nil || json.Unmarshal(b, &info) != nil || info.PID != 100 {
		t.Errorf("server.json: %s %v", b, err)
	}
	in := o.Info()
	if !in.Up || !in.Own || in.PID != 100 || in.StateDir != rexhome.StateDir(home) || in.Log == "" || in.Version != "1.0.1" || in.Restarts != 0 {
		t.Errorf("info %+v", in)
	}

	// Already running: nothing started.
	if started, err := o.Ensure(ctx); started || err != nil || r.nStarts() != 1 {
		t.Errorf("again: started=%v err=%v starts=%d", started, err, r.nStarts())
	}

	// A server named by -S is only started, with Rex's defaults.
	if New(WithRunner(r), WithServer("unix:///tmp/other.sock")).Own(home).Supervised() {
		t.Error("an -S server is supervised")
	}
}

// It died: the next check starts it again (a restart, counted), and a
// failing start backs off.
func TestOwnRestartsAfterDeath(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	now := time.Unix(1000, 0)
	o.now = func() time.Time { return now }
	o.alive = func(int) bool { return false } // the old pid is gone
	if _, err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	r.set(func(r *serverRunner) { r.up = false })
	o.Check(ctx)
	if r.nStarts() != 2 || !o.Info().Up || o.Info().Restarts != 1 || o.Info().PID != 200 {
		t.Fatalf("after death: starts=%d info=%+v", r.nStarts(), o.Info())
	}

	// A daemon that found it running (an earlier daemon started it)
	// counts its first start as a restart too.
	r2 := &serverRunner{up: true, pid: 300}
	o2 := New(WithRunner(r2), WithServer(rexhome.Addr(home))).Own(home)
	o2.alive = func(int) bool { return false }
	if _, err := o2.Ensure(ctx); err != nil || r2.nStarts() != 0 {
		t.Fatalf("found running: %v, %d starts", err, r2.nStarts())
	}
	r2.set(func(r *serverRunner) { r.up = false })
	o2.Check(ctx)
	if r2.nStarts() != 1 || o2.Info().Restarts != 1 {
		t.Errorf("restart of a found server: starts=%d info=%+v", r2.nStarts(), o2.Info())
	}

	// Dies again, and won't start: down, with the reason, and the next
	// try waits.
	r.set(func(r *serverRunner) { r.up, r.failStart = false, true })
	o.Check(ctx)
	if in := o.Info(); in.Up || !strings.Contains(in.Error, "cannot listen") {
		t.Errorf("failed start: %+v", in)
	}
	n := r.nStarts()
	o.Check(ctx) // within the backoff: no try
	if r.nStarts() != n {
		t.Errorf("tried within the backoff")
	}
	now = now.Add(2 * time.Second)
	r.set(func(r *serverRunner) { r.failStart = false })
	o.Check(ctx)
	if r.nStarts() != n+1 || !o.Info().Up {
		t.Errorf("after the backoff: starts=%d info=%+v", r.nStarts(), o.Info())
	}
}

// A stale pid file (the pid is gone, or another program's now) is no
// reason to wait: the server is started. A server process of this state
// dir that runs without answering gets the grace, then is stopped and
// replaced.
func TestOwnStalePidAndHung(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	if err := os.MkdirAll(filepath.Dir(rexhome.InfoFile(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(rexhome.InfoFile(home), []byte(`{"pid":4242}`), 0o600)
	// A stale socket file is Rex's to replace.
	os.WriteFile(rexhome.Socket(home), nil, 0o600)

	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	var killed []int
	o.kill = func(pid int) error { killed = append(killed, pid); return nil }
	now := time.Unix(1000, 0)
	o.now = func() time.Time { return now }

	// The pid is gone.
	o.alive = func(int) bool { return false }
	if started, err := o.Ensure(ctx); !started || err != nil || len(killed) != 0 {
		t.Fatalf("gone pid: started=%v err=%v killed=%v", started, err, killed)
	}

	// The pid is another program's now.
	r.set(func(r *serverRunner) { r.up = false })
	os.WriteFile(rexhome.InfoFile(home), []byte(`{"pid":4242}`), 0o600)
	o.alive = func(int) bool { return true }
	o.ours = func(int, string) bool { return false }
	if started, err := o.Ensure(ctx); !started || err != nil || len(killed) != 0 {
		t.Fatalf("reused pid: started=%v err=%v killed=%v", started, err, killed)
	}

	// Ours, and hung: left alone within the grace, then stopped.
	r.set(func(r *serverRunner) { r.up = false })
	os.WriteFile(rexhome.InfoFile(home), []byte(`{"pid":4242}`), 0o600)
	var dir string
	o.ours = func(_ int, stateDir string) bool { dir = stateDir; return true }
	n := r.nStarts()
	o.Check(ctx)
	if r.nStarts() != n || len(killed) != 0 || !strings.Contains(o.Info().Error, "doesn't answer") {
		t.Fatalf("within the grace: starts=%d killed=%v info=%+v", r.nStarts(), killed, o.Info())
	}
	if dir != rexhome.StateDir(home) {
		t.Errorf("ours asked about %q", dir)
	}
	now = now.Add(31 * time.Second)
	o.Check(ctx)
	if !slices.Equal(killed, []int{4242}) || r.nStarts() != n+1 || !o.Info().Up {
		t.Errorf("after the grace: killed=%v starts=%d info=%+v", killed, r.nStarts(), o.Info())
	}
}

// Stop: an idle-only stop of a server in use leaves it running.
func TestOwnStop(t *testing.T) {
	ctx := context.Background()
	r := &serverRunner{up: true, stopConflict: true}
	o := New(WithRunner(r), WithServer("unix:///tmp/x/rx.sock")).Own("")
	if err := o.Stop(ctx, true); !errors.Is(err, ErrInUse) {
		t.Errorf("in use: %v", err)
	}
	r.set(func(r *serverRunner) { r.stopConflict = false })
	if err := o.Stop(ctx, true); err != nil || r.up {
		t.Errorf("idle: %v up=%v", err, r.up)
	}
	if len(r.stops) != 2 {
		t.Errorf("stops %q", r.stops)
	}
	// The home's own: its server.json goes with it.
	home := ownHome(t)
	r = &serverRunner{}
	o = New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	if _, err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rexhome.InfoFile(home)); err != nil {
		t.Fatal(err)
	}
	if err := o.Stop(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rexhome.InfoFile(home)); !os.IsNotExist(err) {
		t.Errorf("server.json after a stop: %v", err)
	}
}

// Run checks on its own, and at once when poked.
func TestOwnRunPoke(t *testing.T) {
	home := ownHome(t)
	r := &serverRunner{up: true, pid: 7}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	o.Every = time.Hour
	o.alive = func(int) bool { return false }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { o.Run(ctx); close(done) }()
	r.set(func(r *serverRunner) { r.up = false })
	o.Poke()
	deadline := time.Now().Add(5 * time.Second)
	for r.nStarts() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.nStarts() != 1 {
		t.Errorf("poke: starts=%d", r.nStarts())
	}
	cancel()
	<-done
}

// The server answers to the app of the daemon that started it: written
// down at the start, and read back by a later daemon that finds it
// running (only for that server's pid).
func TestOwnApp(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	o.App = "/Applications/Ghostty.app"
	if _, err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if o.Info().App != o.App {
		t.Errorf("started: app %q", o.Info().App)
	}
	later := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	later.App = "/Applications/agentyard.app"
	if _, err := later.Ensure(ctx); err != nil || r.nStarts() != 1 {
		t.Fatalf("found: %v, %d starts", err, r.nStarts())
	}
	if later.Info().App != "/Applications/Ghostty.app" {
		t.Errorf("found running: app %q, want the starter's", later.Info().App)
	}
	r.set(func(r *serverRunner) { r.pid = 999 }) // another server answers now
	other := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	if _, err := other.Ensure(ctx); err != nil || other.Info().App != "" {
		t.Errorf("unknown starter: %v, app %q", err, other.Info().App)
	}
}

// StopAll (agentyard down, the uninstaller) stops the home's own server
// whatever is in it, ends one that runs without answering, and touches
// nothing when none runs, or when the server isn't the home's own.
func TestOwnStopAll(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{sessions: 3}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	o.alive = func(int) bool { return false }
	if _, err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if ran, err := o.StopAll(ctx); !ran || err != nil || r.up {
		t.Fatalf("StopAll = %v, %v (up %v)", ran, err, r.up)
	}
	if len(r.stops) != 1 {
		t.Errorf("stops %q", r.stops)
	}
	if ran, err := o.StopAll(ctx); ran || err != nil || len(r.stops) != 1 {
		t.Errorf("none running: %v, %v, stops %d", ran, err, len(r.stops))
	}

	// Runs, doesn't answer: ended, if server.json's pid is still rex.
	if _, err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	r.set(func(r *serverRunner) { r.up = false })
	var killed []int
	o.alive = func(int) bool { return len(killed) == 0 }
	o.ours = func(int, string) bool { return true }
	o.kill = func(pid int) error { killed = append(killed, pid); return nil }
	if ran, err := o.StopAll(ctx); !ran || err != nil || len(killed) != 1 {
		t.Errorf("hung: %v, %v, killed %v", ran, err, killed)
	}

	// A server named with -S isn't the home's: left alone.
	r2 := &serverRunner{up: true}
	o2 := New(WithRunner(r2), WithServer("unix:///tmp/x/rx.sock")).Own(home)
	if ran, err := o2.StopAll(ctx); ran || err != nil || len(r2.stops) != 0 {
		t.Errorf("another server: %v, %v, stops %d", ran, err, len(r2.stops))
	}
}

// agentyard down's client and its daemon both stop the home's server: the
// second one finds it gone, and that's a stop, not an error. A server that
// still answers after a failed stop is an error.
func TestOwnStopOfAStoppedServer(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	if err := o.Stop(ctx, true); err != nil {
		t.Errorf("stopping a server that's gone: %v", err)
	}
	r.set(func(r *serverRunner) { r.up, r.failStop = true, true })
	if err := o.Stop(ctx, true); err == nil {
		t.Error("a failed stop of a server that still runs said nothing")
	}
}

// Several that find the server hung at once end it and start it once.
func TestOwnEnsureAtOnce(t *testing.T) {
	home := ownHome(t)
	os.MkdirAll(rexhome.StateDir(home), 0o700)
	r := &serverRunner{}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	os.WriteFile(rexhome.InfoFile(home), []byte(`{"pid":4242}`), 0o600)
	now := time.Unix(1000, 0)
	o.now = func() time.Time { return now }
	o.downAt = now.Add(-time.Minute)
	o.alive, o.ours = func(int) bool { return true }, func(int, string) bool { return true }
	var kills atomic.Int32
	o.kill = func(int) error { kills.Add(1); time.Sleep(30 * time.Millisecond); return nil }
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { o.Ensure(context.Background()) })
	}
	wg.Wait()
	if kills.Load() != 1 || r.nStarts() != 1 {
		t.Errorf("ended %d times, started %d", kills.Load(), r.nStarts())
	}
}

// A server that can't be started with this rex is with another, once; which
// version ran is told.
func TestOwnOther(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{failStart: true, version: "1.2.0"}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	o.alive = func(int) bool { return false }
	asked, ran := 0, []string{}
	o.Ran = func(v string) { ran = append(ran, v) }
	o.Other = func(_ context.Context, why error) bool { asked++; return false }
	if _, err := o.Ensure(ctx); err == nil || asked != 1 || r.nStarts() != 1 || len(ran) != 0 {
		t.Errorf("no other: %v, asked %d, starts %d, ran %q", err, asked, r.nStarts(), ran)
	}
	o.Other = func(_ context.Context, why error) bool {
		if !strings.Contains(why.Error(), "cannot listen") {
			t.Errorf("why: %v", why)
		}
		r.set(func(r *serverRunner) { r.failStart, r.version = false, "1.0.1" })
		return true
	}
	if started, err := o.Ensure(ctx); !started || err != nil || !slices.Equal(ran, []string{"1.0.1"}) || o.Info().Version != "1.0.1" {
		t.Errorf("another: %v %v, ran %q, info %+v", started, err, ran, o.Info())
	}
	if b, _ := os.ReadFile(rexhome.InfoFile(home)); !strings.Contains(string(b), `"version":"1.0.1"`) {
		t.Errorf("written down: %s", b)
	}
}

// Every agent is in the server: a rex that doesn't run, or isn't the version
// for it, never has it ended, however long.
func TestOwnBrokenRexEndsNoServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the other rex is a shell script")
	}
	ctx := context.Background()
	home := ownHome(t)
	os.MkdirAll(rexhome.StateDir(home), 0o700)
	os.WriteFile(rexhome.InfoFile(home), []byte(`{"pid":4242,"version":"1.0.1"}`), 0o600)
	r := &serverRunner{broken: true}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	now := time.Unix(1000, 0)
	o.now = func() time.Time { return now }
	o.alive, o.ours = func(int) bool { return true }, func(int, string) bool { return true }
	kills, asked := 0, 0
	o.kill = func(int) error { kills++; return nil }
	o.Other = func(context.Context, error) bool { asked++; return false }
	for range 5 {
		now = now.Add(time.Minute)
		o.Check(ctx)
	}
	if kills != 0 || asked == 0 || r.nStarts() != 0 || !strings.Contains(o.Info().Error, "exec format error") {
		t.Errorf("broken: ended %d, asked %d, starts %d, %+v", kills, asked, r.nStarts(), o.Info())
	}
	// It runs, but this server answers only its own version's.
	r.set(func(r *serverRunner) { r.broken = false })
	its := filepath.Join(home, "its-rex")
	os.WriteFile(its, []byte("#!/bin/sh\necho '{\"instance_id\":\"i\",\"pid\":4242}'\n"), 0o755)
	o.Program = func(v string) string {
		if v != "1.0.1" {
			t.Errorf("asked for %q", v)
		}
		return its
	}
	now = now.Add(time.Hour)
	o.Check(ctx)
	if kills != 0 || r.nStarts() != 0 || !strings.Contains(o.Info().Error, "answers its own version's rex (1.0.1)") {
		t.Errorf("another version's: ended %d, starts %d, %+v", kills, r.nStarts(), o.Info())
	}
	// Nobody reaches it: it hangs.
	os.WriteFile(its, []byte("#!/bin/sh\nexit 4\n"), 0o755)
	now = now.Add(time.Hour)
	o.Check(ctx)
	if kills != 1 || r.nStarts() != 1 {
		t.Errorf("hung: ended %d, starts %d, %+v", kills, r.nStarts(), o.Info())
	}
}

// A server of another version is stopped for the next start only with
// nothing in it.
func TestOwnRenew(t *testing.T) {
	ctx := context.Background()
	home := ownHome(t)
	r := &serverRunner{up: true, version: "1.0.1"}
	o := New(WithRunner(r), WithServer(rexhome.Addr(home))).Own(home)
	o.alive = func(int) bool { return false }
	o.Renew(ctx, "1.0.1")
	if len(r.stops) != 0 {
		t.Error("the right version was stopped")
	}
	r.sessions = 1
	if o.Renew(ctx, "1.2.0"); len(r.stops) != 0 || !r.up {
		t.Error("one with a session was stopped")
	}
	r.sessions, r.stopConflict = 0, true
	if o.Renew(ctx, "1.2.0"); len(r.stops) != 1 || !r.up || !strings.Contains(strings.Join(r.stops[0], " ")+" "+r.stdin, "if_idle\":true") {
		t.Errorf("one with a client: %q %q", r.stops, r.stdin)
	}
	r.stopConflict = false
	if o.Renew(ctx, "1.2.0"); r.up {
		t.Error("an empty one goes on")
	}
	r2 := &serverRunner{up: true}
	New(WithRunner(r2), WithServer("unix:///tmp/x/rx.sock")).Own(home).Renew(ctx, "1.2.0")
	if len(r2.stops) != 0 {
		t.Error("a server that isn't the home's was stopped")
	}
}
