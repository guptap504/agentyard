package broker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// fakeVersions goes from the version in use to back, once.
type fakeVersions struct {
	mu      sync.Mutex
	back    string
	first   string // what First finds
	firsts  int
	started []string
	failed  []string
}

func (f *fakeVersions) First(_ context.Context, name string, _ *progress.Reporter) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.firsts++
	if f.first != "" {
		hn.Use(name, f.first)
	}
}

func (f *fakeVersions) Started(name, v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, name+" "+v)
}

func (f *fakeVersions) StartFailed(name, v, why string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, v+": "+why)
	to := f.back
	if to != "" {
		hn.Use(name, to)
	}
	f.back = ""
	return to
}

func (f *fakeVersions) did() (started, failed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started), slices.Clone(f.failed)
}

func withVersions(t *testing.T, f *fakeVersions) option {
	name := hn.DefaultName()
	t.Cleanup(func() { hn.Use(name, "") })
	return func(_ *harness, c *Config) { c.Versions = f }
}

// A newer version that can't start for real gives way to the one before it,
// and the agent starts with that by itself, saying so.
func TestNewVersionDoesntStart(t *testing.T) {
	var log eventLog
	f := &fakeVersions{back: "2.1.0"}
	h := newHarness(t, withEvents(&log), withVersions(t, f))
	hn.Use("claude", "2.2.0")
	h.b.Refresh()
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 1, []string{"claude: Segmentation fault"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	started, failed := f.did()
	if len(failed) != 1 || !strings.HasPrefix(failed[0], "2.2.0: ") || !strings.Contains(failed[0], "Segmentation fault") {
		t.Errorf("failed %q", failed)
	}
	if !slices.Equal(started, []string{"claude 2.1.0"}) {
		t.Errorf("started %q", started)
	}
	said := ""
	for _, e := range log.take("backend") {
		if strings.Contains(e.Msg, "go back to") {
			said = e.Msg
		}
	}
	if !strings.Contains(said, "2.2.0 doesn't start here") || !strings.Contains(said, "agents go back to 2.1.0") {
		t.Errorf("said %q", said)
	}
	if got := h.b.HarnessVersions(); !slices.Equal(got["claude"], []string{"2.1.0"}) {
		t.Errorf("runs %v", got)
	}
}

// Its login, the network, the disk and the user's own choice of a version
// aren't the version's: it's left alone.
func TestNotTheVersions(t *testing.T) {
	for _, why := range []string{
		"Error: getaddrinfo ENOTFOUND api.example.com",
		"ENOSPC: no space left on device, write",
	} {
		f := &fakeVersions{back: "2.1.0"}
		h := newHarness(t, withVersions(t, f))
		c := h.claude("backend")
		h.mu.Lock()
		c.crashes, c.crash = 9, []string{why}
		h.mu.Unlock()
		h.b.Up("backend")
		eventually(t, "its failure", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Error })
		if _, failed := f.did(); len(failed) != 0 {
			t.Errorf("%s: blamed on the version: %q", why, failed)
		}
	}
	f := &fakeVersions{back: "2.1.0"}
	h := newHarness(t, withVersions(t, f), withMesh("projects:\n  backend: { path: $ROOT/backend, harness_version: 2.1.200 }\n"))
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 9, []string{"Segmentation fault"}
	h.mu.Unlock()
	h.b.Up("backend")
	eventually(t, "its failure", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Error })
	if _, failed := f.did(); len(failed) != 0 || f.firsts != 0 {
		t.Errorf("the user's own version was changed: %q, looked %d times", failed, f.firsts)
	}
}

// A sandbox that can't get the newer version's layer goes back too, and
// starts again soon.
func TestNewVersionDoesntInstall(t *testing.T) {
	f := &fakeVersions{back: "2.1.0"}
	h := newHarness(t, withVersions(t, f))
	hn.Use("claude", "2.2.0")
	h.b.Refresh()
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	h.tpl.Steps, h.tpl.Fail = []string{"machine create"}, errors.New("exit 1")
	h.b.Up("backend")
	h.advance(time.Second)
	if _, failed := f.did(); len(failed) != 0 { // the template itself failed
		t.Errorf("blamed on the version: %q", failed)
	}
}

// The agents that run get another version at their next restart, and say
// which; what's new is one word of their changes. A new agent asks for the
// newest before its first start only.
func TestUpdateAtTheNextRestart(t *testing.T) {
	f := &fakeVersions{first: "2.1.5"}
	h := newHarness(t, withVersions(t, f))
	h.b.Up("backend")
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if started, _ := f.did(); f.firsts != 1 || !slices.Equal(started, []string{"claude 2.1.5"}) {
		t.Errorf("looked %d times, started %q", f.firsts, started)
	}
	live, _ := h.b.Live(t.Context())
	if l := live["backend"]; l.Update != "" || l.Stale == nil || *l.Stale {
		t.Errorf("just started: %+v", l)
	}
	f.first = ""
	hn.Use("claude", "2.2.0")
	h.b.Refresh()
	live, _ = h.b.Live(t.Context())
	l := live["backend"]
	if l.Update != "2.2.0" || l.Stale == nil || !*l.Stale || !slices.Equal(l.Changes, []string{"version 2.1.5 → 2.2.0"}) || l.NewVM != "" {
		t.Errorf("a newer one is there: update %q, changes %q, new VM %q", l.Update, l.Changes, l.NewVM)
	}
	n := h.claude("backend").launches
	h.advance(time.Hour)
	if got := h.claude("backend").launches; got != n {
		t.Error("it was restarted by itself")
	}
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle again", func() bool {
		h.advance(200 * time.Millisecond)
		return h.state("backend") == state.Idle && h.claude("backend").launches > n
	})
	live, _ = h.b.Live(t.Context())
	if l := live["backend"]; l.Update != "" || *l.Stale || f.firsts != 1 {
		t.Errorf("after the restart: %+v, looked %d times", l, f.firsts)
	}
}

// A new smolvm that can't start an agent's microVM, twice in a row, gives
// way to the one before it. One failure, or the network's, isn't its own.
func TestNewSmolvmDoesntStart(t *testing.T) {
	for _, c := range []struct {
		name, why string
		back      bool
	}{
		{"its own", "smolvm machine create: panicked at 'no field'", true},
		{"the network", "smolvm machine create: getaddrinfo ENOTFOUND example.com", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log eventLog
			f := &fakeVersions{back: "1.45.1"}
			t.Cleanup(func() { hn.Use("smolvm", "") })
			hn.Use("smolvm", "1.46.0")
			h := newHarness(t, withEvents(&log), withVersions(t, f), func(_ *harness, cfg *Config) {
				cfg.VMTool = func(context.Context, *progress.Reporter) (string, error) { return hn.InUse("smolvm", "1.45.1"), nil }
			})
			h.claude("backend")
			h.vm.Fail["create"] = errors.New(c.why) // once
			if err := h.b.Up("backend"); err != nil {
				t.Fatal(err)
			}
			eventually(t, "a failed start", func() bool { h.advance(200 * time.Millisecond); return h.creates("backend-agent") == 1 })
			if _, failed := f.did(); len(failed) != 0 {
				t.Fatalf("one failure is the version's: %q", failed)
			}
			h.vm.Fail["create"] = errors.New(c.why)
			h.advance(35 * time.Second)
			if !c.back {
				if _, failed := f.did(); len(failed) != 0 {
					t.Errorf("failed %q", failed)
				}
				return
			}
			eventually(t, "going back", func() bool { h.advance(200 * time.Millisecond); _, failed := f.did(); return len(failed) == 1 })
			eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
			started, failed := f.did()
			if !strings.HasPrefix(failed[0], "1.46.0: ") || !slices.Contains(started, "smolvm 1.45.1") || slices.Contains(started, "smolvm 1.46.0") {
				t.Errorf("failed %q, started %q", failed, started)
			}
			said := false
			for _, e := range log.take("backend") {
				said = said || strings.Contains(e.Msg, "smolvm 1.46.0 can't start its microVM here") && strings.Contains(e.Msg, "agents go back to 1.45.1")
			}
			if !said {
				t.Error("it doesn't say so")
			}
		})
	}
}
