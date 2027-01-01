package versions

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// fake is a harness whose newest version a test says.
type fake struct {
	harness.Adapter
	name string
}

var (
	outMu sync.Mutex
	out   = map[string]func() (harness.Release, error){} // what the publisher answers
)

func (f fake) Info() harness.Info {
	return harness.Info{Name: f.name, Label: "The " + f.name, Version: "1.0.0", Artifacts: map[string]map[string]harness.Artifact{"1.0.0": {"linux/amd64": {Sum: strings.Repeat("b", 64)}}}, Newest: func(ctx context.Context, _ harness.Fetch) (harness.Release, error) {
		outMu.Lock()
		get := out[f.name]
		outMu.Unlock()
		return get()
	}}
}

func init() {
	harness.Register(fake{name: "one"})
	harness.Register(fake{name: "two"})
	// A tool, which the user can have before any agent needs it.
	in := fake{name: "tool"}.Info()
	Keep(Tool{Name: in.Name, Label: in.Label, BuiltIn: harness.BuiltIn(in), Newest: in.Newest})
}

func release(v string) harness.Release {
	return harness.Release{Version: v, Sums: map[string]string{"linux/amd64": strings.Repeat("a", 64)}}
}

// publish has name's publisher answer v, or err.
func publish(name, v string, err error) {
	outMu.Lock()
	defer outMu.Unlock()
	out[name] = func() (harness.Release, error) {
		if err != nil {
			return harness.Release{}, err
		}
		return release(v), nil
	}
}

type world struct {
	t    *testing.T
	home string
	c    Config
	m    *Manager

	mu      sync.Mutex
	agents  map[string][]string
	bad     map[string]Result // by "name version"
	broken  error             // what trying anything fails with
	noRoom  error             // what installing fails with
	hold    string
	did     []string
	changed int
	at      int // tries at once
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, home: t.TempDir(), agents: map[string][]string{"one": nil}, bad: map[string]Result{}}
	publish("one", "1.0.0", nil)
	publish("two", "1.0.0", nil)
	publish("tool", "1.0.0", nil)
	w.c = Config{Home: w.home, Log: slog.New(slog.DiscardHandler),
		Agents: func() map[string][]string { w.mu.Lock(); defer w.mu.Unlock(); return maps.Clone(w.agents) },
		Install: func(_ context.Context, _ *progress.Reporter, name, v string) (string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.did = append(w.did, "install "+name+" "+v)
			return name + " " + v, w.noRoom
		},
		Try: func(ctx context.Context, name, bin string) (Result, error) {
			w.mu.Lock()
			w.at++
			if w.at > 1 {
				t.Error("two are tried at once")
			}
			w.did = append(w.did, "try "+bin)
			res, err := w.bad[bin], w.broken
			w.mu.Unlock()
			select {
			case <-time.After(10 * time.Second):
			case <-ctx.Done():
				err = ctx.Err()
			}
			w.mu.Lock()
			w.at--
			w.mu.Unlock()
			return res, err
		},
		Hold:    func(string) string { w.mu.Lock(); defer w.mu.Unlock(); return w.hold },
		Changed: func() { w.mu.Lock(); w.changed++; w.mu.Unlock() },
		Prune: func(name string, keep []string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			slices.Sort(keep)
			w.did = append(w.did, "keep "+name+" "+strings.Join(slices.Compact(keep), ","))
		},
	}
	t.Cleanup(func() {
		for _, n := range []string{"one", "two", "tool"} {
			harness.Use(n, "")
			harness.Avoid(n, "")
			harness.Keep(n, false)
		}
	})
	w.m = New(w.c)
	return w
}

func (w *world) run() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.m.Run(ctx); close(done) }()
	synctest.Wait()
	return func() { cancel(); <-done }
}

// tries are the versions tried since the last call, and pruning left out.
func (w *world) tries() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var got []string
	for _, d := range w.did {
		if v, ok := strings.CutPrefix(d, "try "); ok {
			got = append(got, v)
		}
	}
	w.did = nil
	return strings.Join(got, ", ")
}

func (w *world) is(name, version, state, text string) {
	w.t.Helper()
	for _, s := range w.m.Status() {
		if s.Harness == name {
			if s.Version != version || s.State != state || !strings.Contains(s.Text(), text) {
				w.t.Errorf("%s is %s %s (%s), want %s %s (%s)", name, s.Version, s.State, s.Text(), version, state, text)
			}
			if got := harness.InUse(name, "1.0.0"); got != version {
				w.t.Errorf("%s's agents use %s, want %s", name, got, version)
			}
			return
		}
	}
	w.t.Errorf("%s has no status", name)
}

// A newer version is tried a day after the last look at most, and used once
// it passed. One that fails isn't, nor tried again before the next one is
// out or the user asks.
func TestNewestThatPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		stop := w.run()
		w.is("one", "1.0.0", Checking, "checking 1.1.0")
		time.Sleep(time.Minute)
		w.is("one", "1.1.0", Current, "up to date")
		if got := w.tries(); got != "one 1.1.0" || w.changed != 1 {
			t.Errorf("tried %s, told %d times", got, w.changed)
		}

		w.bad["one 1.2.0"] = Result{Failed: "a message in, and its reply back", Why: "no reply"}
		publish("one", "1.2.0", nil)
		time.Sleep(20 * time.Hour)
		w.is("one", "1.1.0", Current, "up to date")
		time.Sleep(5 * time.Hour)
		w.is("one", "1.1.0", Refused, "1.2.0 didn't pass: a message in, and its reply back; 1.1.0 stays in use")
		if got := w.tries(); got != "one 1.2.0, one 1.2.0, one 1.1.0" { // twice, then whether it's this machine
			t.Errorf("tried %s", got)
		}
		time.Sleep(72 * time.Hour)
		if got := w.tries(); got != "" {
			t.Errorf("tried again: %s", got)
		}
		delete(w.bad, "one 1.2.0")
		if err := w.m.Ask(""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.is("one", "1.2.0", Current, "up to date")

		w.bad["one 1.3.0"] = Result{Failed: "x"}
		publish("one", "1.3.0", nil)
		time.Sleep(25 * time.Hour)
		w.is("one", "1.2.0", Refused, "1.3.0")
		publish("one", "1.3.1", nil)
		time.Sleep(25 * time.Hour)
		w.is("one", "1.3.1", Current, "up to date")
		stop()

		// It outlives the daemon, and an agentyard that has a newer one
		// built in uses that.
		harness.Use("one", "")
		w.m = New(w.c)
		w.is("one", "1.3.1", Current, "up to date")
		if got := Read(w.home, map[string][]string{"one": nil}); len(got) != 1 || got[0].Version != "1.3.1" {
			t.Errorf("without a daemon: %+v", got)
		}
		r := &record{InUse: release("1.3.1")}
		r.apply(later("2.0.0", "1.0.0"))
		if got := harness.InUse("one", "2.0.0"); got != "1.3.1" {
			t.Errorf("after an update of agentyard with 2.0.0, which wasn't tried here: %s", got)
		}
		if _, ok := r.passed(later("2.0.0", ""), "2.0.0"); ok {
			t.Error("the 2.0.0 of an update counts as tried")
		}
		r.apply(later("2.0.0", "1.9.0"))
		if got := harness.InUse("one", "2.0.0"); got != "2.0.0" {
			t.Errorf("after one that can't run 1.3.1 any more: %s", got)
		}
		r = &record{InUse: release("1.3.1"), Failed: &Failed{Version: "2.0.0"}}
		r.apply(later("2.0.0", ""))
		if got := harness.InUse("one", "2.0.0"); got != "1.3.1" {
			t.Errorf("after one with 2.0.0, which failed here: %s", got)
		}
	})
}

// An agentyard that has the version which failed here built in doesn't bring
// it back.
func TestFailedThenBuiltIn(t *testing.T) {
	for _, atStart := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			publish("one", "2.0.0", nil)
			if !atStart {
				w.bad["one 2.0.0"] = Result{Failed: "it starts"}
			}
			stop := w.run()
			time.Sleep(time.Minute)
			if atStart {
				w.m.StartFailed("one", "2.0.0", "x")
			}
			w.is("one", "1.0.0", Refused, "2.0.0")
			stop()
			r := read(w.home, nil)["one"]
			r.apply(later("2.0.0", ""))
			if got := harness.InUse("one", "2.0.0"); got != "1.0.0" {
				t.Errorf("it uses %s", got)
			}
			r.apply(later("2.0.1", ""))
			if got := harness.InUse("one", "2.0.1"); got != "1.0.0" {
				t.Errorf("with the one after it built in: %s", got)
			}
		})
	}
}

// What can't be looked for, got or tried changes nothing but the note.
func TestKeepsWhatItHas(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *world)
		says string
		next time.Duration // when it's tried again
	}{
		{"offline", func(w *world) { publish("one", "", errors.New("dial tcp: no such host")) }, "couldn't look for a newer one: dial tcp: no such host", time.Hour},
		{"rate limited", func(w *world) { publish("one", "", &StatusError{Host: "api.example.com", Status: "403 rate limit"}) }, "api.example.com answered 403 rate limit", 24 * time.Hour},
		{"no checksum", func(w *world) {
			outMu.Lock()
			out["one"] = func() (harness.Release, error) { return harness.Release{Version: "1.1.0"}, nil }
			outMu.Unlock()
		}, "couldn't look for a newer one: 1.1.0 has no checksums", time.Hour},
		{"a version that's a path", func(w *world) { publish("one", "../../x", nil) }, "couldn't look for a newer one", time.Hour},
		{"disk full, or a bad checksum", func(w *world) { w.noRoom = errors.New("no space left on device") }, "couldn't install 1.1.0: no space left on device", 24 * time.Hour},
		{"on battery", func(w *world) { w.hold = "this computer's battery is low" }, "1.1.0 waits: this computer's battery is low", time.Hour},
		{"it can't be tried", func(w *world) { w.broken = errors.New("no rex") }, "couldn't try 1.1.0: no rex", 24 * time.Hour},
		{"the machine fails the one in use too", func(w *world) {
			w.bad["one 1.1.0"], w.bad["one 1.0.0"] = Result{Failed: "it starts"}, Result{Failed: "it starts", Why: "too slow"}
		}, "couldn't try 1.1.0: 1.0.0 doesn't pass here now either: it starts: too slow", 24 * time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				publish("one", "1.1.0", nil)
				c.set(w)
				defer w.run()()
				time.Sleep(2 * time.Minute)
				w.is("one", "1.0.0", Waiting, c.says)
				if w.changed != 0 {
					t.Error("agents were told of another version")
				}
				// It goes away.
				w.mu.Lock()
				w.hold, w.noRoom, w.broken = "", nil, nil
				clear(w.bad)
				w.mu.Unlock()
				publish("one", "1.1.0", nil)
				time.Sleep(c.next - 10*time.Minute)
				w.is("one", "1.0.0", Waiting, c.says)
				time.Sleep(20 * time.Minute)
				w.is("one", "1.1.0", Current, "up to date")
			})
		})
	}
}

// Two harnesses are tried one after the other; one that no agent has isn't
// looked at until one does.
func TestOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agents["two"] = []string{"0.9.0"}
		publish("one", "1.1.0", nil)
		publish("two", "1.1.0", nil)
		stop := w.run()
		w.m.Ask("")
		w.m.Ask("two")
		time.Sleep(time.Minute)
		w.is("one", "1.1.0", Current, "up to date")
		w.is("two", "1.1.0", Current, "up to date")
		if !slices.Contains(w.did, "keep two 0.9.0,1.0.0,1.1.0") {
			t.Errorf("a version that an agent runs may be removed: %q", w.did)
		}
		if got := w.tries(); got != "one 1.1.0, two 1.1.0" {
			t.Errorf("tried %s", got)
		}
		stop()

		w = newWorld(t)
		harness.Use("two", "")
		publish("two", "1.2.0", nil)
		defer w.run()()
		time.Sleep(time.Hour)
		if got := w.tries(); got != "" {
			t.Errorf("tried %s", got)
		}
		w.mu.Lock()
		w.agents["two"] = nil
		w.mu.Unlock()
		w.m.Kick()
		time.Sleep(time.Minute)
		w.is("two", "1.2.0", Current, "up to date")
	})
}

// A new agent's first start waits for the newest version, but not for long.
func TestFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		delete(w.agents, "one")
		defer w.run()()
		start := time.Now()
		w.m.First(t.Context(), "one", nil)
		if d := time.Since(start); d != 10*time.Second || harness.InUse("one", "1.0.0") != "1.1.0" {
			t.Errorf("after %s it's %s", d, harness.InUse("one", "1.0.0"))
		}
		start = time.Now()
		w.m.First(t.Context(), "one", nil) // just looked
		if d := time.Since(start); d != 0 {
			t.Errorf("waited %s again", d)
		}
		time.Sleep(time.Hour)
		slow := make(chan struct{})
		defer close(slow)
		outMu.Lock()
		out["one"] = func() (harness.Release, error) { <-slow; return harness.Release{}, errors.New("late") }
		outMu.Unlock()
		start = time.Now()
		w.m.First(t.Context(), "one", nil)
		if d := time.Since(start); d != waitFor {
			t.Errorf("waited %s for a publisher that's slow", d)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start = time.Now()
		w.m.First(ctx, "one", nil) // the user stopped it
		if d := time.Since(start); d != time.Second {
			t.Errorf("waited %s for a start that ended", d)
		}
	})
}

// A version that passed and can't start for real is left once, for the one
// before it. One that has started here isn't.
func TestStartFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		defer w.run()()
		time.Sleep(time.Minute)
		if to := w.m.StartFailed("one", "1.1.0", "Segmentation fault"); to != "1.0.0" {
			t.Errorf("goes back to %q", to)
		}
		w.is("one", "1.0.0", Refused, "1.1.0 didn't start here; 1.0.0 stays in use")
		if to := w.m.StartFailed("one", "1.0.0", "x"); to != "" {
			t.Errorf("the one before it fails too, and it goes to %q", to)
		}
		time.Sleep(72 * time.Hour)
		w.is("one", "1.0.0", Refused, "1.1.0 didn't start here")

		publish("one", "1.2.0", nil)
		time.Sleep(25 * time.Hour)
		w.is("one", "1.2.0", Current, "")
		w.m.Started("one", "1.2.0")
		if to := w.m.StartFailed("one", "1.2.0", "x"); to != "" {
			t.Errorf("a version that has started here goes back to %q", to)
		}
		// The user's own newer one: agentyard's is there.
		if to := w.m.StartFailed("one", "1.9.0", "x"); to != "1.2.0" || !harness.Avoided("one", "1.9.0") {
			t.Errorf("the user's own 1.9.0 gives way to %q", to)
		}
		if to := w.m.StartFailed("none", "1", "x") + w.m.StartFailed("one", "", "x"); to != "" {
			t.Errorf("%q", to)
		}
	})
}

// The daemon is stopped while it tries one: the next one tries it first.
func TestStoppedWhileTrying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		stop := w.run()
		time.Sleep(time.Second)
		stop()
		w.tries()
		w.m = New(w.c)
		defer w.run()()
		w.is("one", "1.0.0", Checking, "checking 1.1.0")
		time.Sleep(time.Minute)
		w.is("one", "1.1.0", Current, "up to date")
	})
}

// The daemon is killed while it tries one: the next one goes on with the
// version in use, and doesn't start with the same try.
func TestKilledWhileTrying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		stop := w.run()
		time.Sleep(time.Second)
		rec, err := os.ReadFile(filepath.Join(w.home, File))
		if err != nil {
			t.Fatal(err)
		}
		stop()
		os.WriteFile(filepath.Join(w.home, File), rec, 0o600) // killed, not stopped
		dir := filepath.Join(t.TempDir(), "aycheck-1")
		os.MkdirAll(dir, 0o755)
		os.MkdirAll(filepath.Join(w.home, "runtime"), 0o755)
		os.WriteFile(filepath.Join(w.home, "runtime", tryNote), []byte(dir), 0o600)
		w.tries()
		w.m = New(w.c)
		defer w.run()()
		w.is("one", "1.0.0", Waiting, "1.1.0 is out")
		if _, err := os.Stat(dir); err == nil {
			t.Error("the try's folder is still there")
		}
		time.Sleep(30 * time.Minute)
		if got := w.tries(); got != "" {
			t.Errorf("tried %s at once", got)
		}
		time.Sleep(time.Hour)
		w.is("one", "1.1.0", Current, "up to date")
	})
}

// A record that isn't one, or names what can't be installed, counts for
// nothing.
func TestDamagedRecord(t *testing.T) {
	w := newWorld(t)
	for _, s := range []string{"", "{", "[]", `{"one": null, "gone": {}}`, `{"one": {"in_use": {"version": "../../../x"}}}`, `{"one": {"in_use": {"version": "9.0.0"}}}`} {
		os.WriteFile(filepath.Join(w.home, File), []byte(s), 0o600)
		w.m = New(w.c)
		w.is("one", "1.0.0", Current, "not looked for a newer one yet")
	}
	w.m.Started("one", "1.0.0")
	var recs map[string]*record
	if b, err := os.ReadFile(filepath.Join(w.home, File)); err != nil || json.Unmarshal(b, &recs) != nil || recs["one"].Worked[0] != "1.0.0" {
		t.Errorf("%s %v", b, err)
	}
	if err := w.m.Ask("gone"); err == nil {
		t.Error("asked for a harness there is none of")
	}
}

// A folder that a note names, and that no try made, stays.
func TestSweepOnlyItsOwn(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(home, "runtime"), 0o755)
	note := filepath.Join(home, "runtime", tryNote)
	os.WriteFile(note, []byte(dir), 0o600)
	Sweep(t.Context(), home)
	if _, err := os.Stat(dir); err != nil {
		t.Error("removed a folder that isn't a try's")
	}
	if _, err := os.Stat(note); err == nil {
		t.Error("the note stays")
	}
}

// What a try is started with has nothing of the user's.
func TestTryEnv(t *testing.T) {
	got := tryEnv("/tmp/aycheck-1", []string{"PATH=/bin", "HOME=/home/me", "SOME_API_KEY=x", "XDG_CONFIG_HOME=/home/me/.config", "LC_ALL=C", "AGENTYARD_HOME=/home/me/.agentyard"})
	for _, kv := range got {
		if strings.Contains(kv, "/home/me") || strings.Contains(kv, "KEY") {
			t.Errorf("it gets %s", kv)
		}
	}
	if !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "HOME=/tmp/aycheck-1") || !slices.Contains(got, "LC_ALL=C") {
		t.Errorf("%q", got)
	}
}

// What isn't a harness is looked after too, once an agent needs it. Its own
// try says for sure that a version fails, so that's run once.
func TestTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		was := tools
		t.Cleanup(func() { tools = was; harness.Use("vm", ""); harness.Avoid("vm", "") })
		ended := ""
		Keep(Tool{Name: "vm", Label: "The vm", BuiltIn: release("1.0.0"), Sure: true, End: func(_ context.Context, dir string) { ended = dir },
			Newest: func(context.Context, harness.Fetch) (harness.Release, error) {
				outMu.Lock()
				defer outMu.Unlock()
				return out["vm"]()
			}})
		publish("vm", "1.1.0", nil)
		w := newWorld(t)
		stop := w.run()
		defer func() { stop() }()
		time.Sleep(time.Minute)
		if got := w.tries(); got != "" {
			t.Errorf("tried %s, which no agent needs", got)
		}
		now := func(version, state string) {
			t.Helper()
			for _, s := range w.m.Status() {
				if s.Harness == "vm" {
					if s.Version != version || s.State != state || harness.InUse("vm", "1.0.0") != version {
						t.Errorf("%+v, want %s %s", s, version, state)
					}
					return
				}
			}
			t.Error("no status")
		}
		w.mu.Lock()
		w.agents["vm"] = nil
		w.mu.Unlock()
		time.Sleep(25 * time.Hour)
		now("1.1.0", Current)
		w.tries()
		w.bad["vm 1.2.0"] = Result{Failed: "a machine starts", Why: "it crashed"}
		publish("vm", "1.2.0", nil)
		time.Sleep(25 * time.Hour)
		now("1.1.0", Refused)
		if got := w.tries(); got != "vm 1.2.0" {
			t.Errorf("tried %s", got)
		}

		// It passes, and then can't start an agent's machine: back again.
		publish("vm", "1.3.0", nil)
		time.Sleep(25 * time.Hour)
		now("1.3.0", Current)
		if to := w.m.StartFailed("vm", "1.3.0", "it crashed"); to != "1.1.0" {
			t.Errorf("back to %q", to)
		}
		now("1.1.0", Refused)
		// The record outlives the daemon.
		stop()
		harness.Use("vm", "")
		harness.Avoid("vm", "")
		w.m = New(w.c)
		now("1.1.0", Refused)
		stop = w.run()

		dir := filepath.Join(t.TempDir(), "aycheck-1")
		os.MkdirAll(dir, 0o755)
		os.MkdirAll(filepath.Join(w.home, "runtime"), 0o755)
		os.WriteFile(filepath.Join(w.home, "runtime", tryNote), []byte(dir), 0o600)
		Sweep(context.Background(), w.home)
		if ended != dir {
			t.Errorf("ended %q", ended)
		}
	})
}

// A version is tried once on a machine: going back to it, and on to it
// again, by the user or by itself, tries nothing.
func TestTriedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		stop := w.run()
		defer func() { stop() }()
		time.Sleep(time.Minute)
		publish("one", "1.2.0", nil)
		time.Sleep(25 * time.Hour)
		w.is("one", "1.2.0", Current, "up to date")
		if got := w.tries(); got != "one 1.1.0, one 1.2.0" {
			t.Fatalf("tried %s", got)
		}
		status := func() Status { return w.m.Status()[0] }
		if got := status().Choices; !slices.Equal(got, []string{"1.2.0", "1.1.0", "1.0.0"}) {
			t.Errorf("choices %q", got)
		}

		// The user stays on an older one: newer ones are only named.
		if err := w.m.Choose("one", "1.1.0"); err != nil {
			t.Fatal(err)
		}
		w.is("one", "1.1.0", Current, "you keep it at this version; 1.2.0 is out")
		publish("one", "1.3.0", nil)
		time.Sleep(49 * time.Hour)
		if err := w.m.Ask(""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.is("one", "1.1.0", Current, "1.3.0 is out")
		if !harness.Kept("one") {
			t.Error("the user's own newer copy may be used")
		}
		// It can't start: it's still the user's to say.
		if to := w.m.StartFailed("one", "1.1.0", "x"); to != "" {
			t.Errorf("left for %s", to)
		}
		for _, v := range []string{"1.3.0", "9.9.9", "../x"} {
			if err := w.m.Choose("one", v); err == nil || !strings.Contains(err.Error(), "hasn't passed") {
				t.Errorf("%s: %v", v, err)
			}
		}
		if err := w.m.Choose("nothing", "1.0.0"); err == nil {
			t.Error("chose a version of nothing")
		}
		// An agentyard with a newer one built in, and a restart, keep it.
		stop()
		harness.Use("one", "")
		harness.Keep("one", false)
		w.m = New(w.c)
		w.is("one", "1.1.0", Current, "you keep it")
		r := read(w.home, nil)["one"]
		r.apply(later("5.0.0", ""))
		if got := harness.InUse("one", "5.0.0"); got != "1.1.0" {
			t.Errorf("an update of agentyard moved it to %s", got)
		}
		stop = w.run()
		if got := w.tries(); got != "" {
			t.Errorf("tried %s", got)
		}

		// The newest again: what passed at once, what didn't after its try.
		if err := w.m.Choose("one", ""); err != nil {
			t.Fatal(err)
		}
		if got := harness.InUse("one", ""); got != "1.2.0" {
			t.Errorf("it uses %s", got)
		}
		time.Sleep(time.Minute)
		w.is("one", "1.3.0", Current, "up to date")
		if got := w.tries(); got != "one 1.3.0" {
			t.Errorf("tried %s", got)
		}

		// One that failed can't be chosen, and isn't gone back to.
		w.bad["one 1.4.0"] = Result{Failed: "x"}
		publish("one", "1.4.0", nil)
		time.Sleep(25 * time.Hour)
		if got := status().Choices; slices.Contains(got, "1.4.0") || got[0] != "1.3.0" {
			t.Errorf("choices %q", got)
		}
	})
}

// The user chooses while a newer one is being tried: that one passes, and
// isn't used.
func TestChooseDuringATry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		stop := w.run()
		defer stop()
		if err := w.m.Choose("one", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.is("one", "1.0.0", Current, "you keep it at this version; 1.1.0 is out")
		w.tries()
		if err := w.m.Choose("one", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.is("one", "1.1.0", Current, "up to date")
		if got := w.tries(); got != "" {
			t.Errorf("tried %s again", got)
		}
	})
}

// later is an agentyard's "one" with another version built in, and the
// oldest it can run.
func later(builtIn, min string) Tool {
	return Tool{Name: "one", BuiltIn: harness.Release{Version: builtIn}, Min: min,
		Newest: func(context.Context, harness.Fetch) (harness.Release, error) { return release(builtIn), nil }}
}

// A version that can't start gives way to the last one an agent ran here,
// not to the one built into agentyard, nor to one that only passed.
func TestBackToTheLastThatWorked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		defer w.run()()
		w.m.Started("one", "1.0.0")
		next := func(v string, starts bool) {
			t.Helper()
			publish("one", v, nil)
			time.Sleep(25 * time.Hour)
			w.is("one", v, Current, "")
			if starts {
				w.m.Started("one", v)
			}
		}
		next("1.1.0", true)
		next("1.2.0", false) // no agent started meanwhile
		next("1.3.0", false)
		if to := w.m.StartFailed("one", "1.3.0", "x"); to != "1.1.0" {
			t.Errorf("1.3.0 gives way to %q", to)
		}
		w.is("one", "1.1.0", Refused, "1.3.0 didn't start here; 1.1.0 stays in use")
		next("1.4.0", false)
		if to := w.m.StartFailed("one", "1.4.0", "x"); to != "1.1.0" {
			t.Errorf("1.4.0 gives way to %q", to)
		}
		// The user went back to an older one, and on again: that's the last.
		if err := w.m.Choose("one", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		w.m.Started("one", "1.0.0")
		if err := w.m.Choose("one", ""); err != nil {
			t.Fatal(err)
		}
		next("1.5.0", false)
		if to := w.m.StartFailed("one", "1.5.0", "x"); to != "1.0.0" {
			t.Errorf("1.5.0 gives way to %q", to)
		}
		// Its folder is kept for that.
		w.mu.Lock()
		defer w.mu.Unlock()
		if last := w.did[len(w.did)-1]; !strings.HasPrefix(last, "keep one 1.0.0,") {
			t.Errorf("%s", last)
		}
	})
}

// What was built in and worked stays in use after an update of agentyard,
// until the newer one passed here.
func TestBuiltInAfterAnUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		stop := w.run()
		w.m.Started("one", "1.0.0")
		stop()
		r := read(w.home, nil)["one"]
		r.apply(later("1.1.0", ""))
		if got := harness.InUse("one", "1.1.0"); got != "1.0.0" {
			t.Errorf("the update moved it to %s", got)
		}
		if to, ok := r.lastWorking(later("1.1.0", ""), "1.2.0"); !ok || to.Version != "1.0.0" {
			t.Errorf("back to %+v", to)
		}
		// Nothing has worked here yet: the one built in is all there is.
		if to, ok := (&record{InUse: release("1.2.0")}).lastWorking(later("1.1.0", ""), "1.2.0"); !ok || to.Version != "1.1.0" {
			t.Errorf("back to %+v", to)
		}
	})
}

// One that's released more often than it's worth is asked for less often.
func TestAskedWeekly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked atomic.Int32
		had := tools
		defer func() { tools = had }()
		w := newWorld(t)
		Keep(Tool{Name: "slow", Label: "Slow", BuiltIn: release("1.0.0"), Every: 7 * 24 * time.Hour,
			Newest: func(context.Context, harness.Fetch) (harness.Release, error) {
				asked.Add(1)
				return release("1.0.0"), nil
			}})
		w.agents = map[string][]string{"slow": nil}
		stop := w.run()
		time.Sleep(6 * 24 * time.Hour)
		if n := asked.Load(); n != 1 {
			t.Errorf("asked %d times in six days", n)
		}
		time.Sleep(2 * 24 * time.Hour)
		if n := asked.Load(); n != 2 {
			t.Errorf("asked %d times in eight days", n)
		}
		stop()
	})
}

// What the user asks for by itself is there when Get returns, at the newest
// version that works, and while something else is tried only its own try
// waits. What nobody asked for isn't looked at.
func TestGet(t *testing.T) {
	is := func(w *world, want string) {
		t.Helper()
		if got := harness.InUse("two", "1.0.0"); got != want {
			t.Errorf("uses %s, want %s", got, want)
		}
	}
	get := func(w *world, ctx context.Context) error { return w.m.Get(ctx, "two", nil) }
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		publish("one", "1.1.0", nil)
		publish("two", "1.2.0", nil)
		stop := w.run()
		if err := get(w, t.Context()); err != nil {
			t.Fatal(err)
		}
		is(w, "1.2.0")
		if got := w.tries(); got != "one 1.1.0, two 1.2.0" {
			t.Errorf("tried %s", got)
		}
		// Again, as when its folder is gone: the same one, whatever is out.
		publish("two", "1.3.0", nil)
		if err := get(w, t.Context()); err != nil {
			t.Fatal(err)
		}
		is(w, "1.2.0")
		time.Sleep(48 * time.Hour)
		is(w, "1.2.0") // no agent has it, and it isn't said to be here
		w.mu.Lock()
		w.agents["two"] = nil
		w.mu.Unlock()
		time.Sleep(time.Hour)
		w.is("two", "1.3.0", Current, "up to date")
		stop()
	})
	synctest.Test(t, func(t *testing.T) { // the newest doesn't work
		w := newWorld(t)
		publish("two", "1.2.0", nil)
		w.bad["two 1.2.0"] = Result{Failed: "it shows a page", Why: "blank"}
		w.agents["two"] = nil
		if err := get(w, t.Context()); err != nil {
			t.Fatal(err)
		}
		w.is("two", "1.0.0", Refused, "1.2.0 didn't pass: it shows a page; 1.0.0 stays in use")
	})
	synctest.Test(t, func(t *testing.T) { // nothing does
		w := newWorld(t)
		publish("two", "", errors.New("away"))
		w.bad["two 1.0.0"] = Result{Failed: "it shows a page", Why: "blank"}
		if err := get(w, t.Context()); err == nil || !strings.Contains(err.Error(), "The two 1.0.0 doesn't work here: blank") {
			t.Error(err)
		}
		w.noRoom = errors.New("no room")
		if err := get(w, t.Context()); !errors.Is(err, w.noRoom) {
			t.Error(err)
		}
		w.noRoom, w.bad = nil, nil
		if err := get(w, t.Context()); err != nil {
			t.Error(err)
		}
		is(w, "1.0.0")
	})
	synctest.Test(t, func(t *testing.T) { // whoever asked is gone
		w := newWorld(t)
		publish("two", "1.2.0", nil)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := get(w, ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		is(w, "1.0.0")
		if err := w.m.Get(t.Context(), "three", nil); err == nil {
			t.Error("got what there isn't")
		}
	})
}
