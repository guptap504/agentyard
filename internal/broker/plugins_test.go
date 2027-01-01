package broker

import (
	"slices"
	"strings"
	"testing"
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/state"
)

// scripted is a harness as one of its plugins has it.
type scripted struct {
	hn.Adapter
	script string
}

func (s scripted) Script() string { return s.script }

const plugin1, plugin2 = "1-aaaaaaaaaaaa", "2-bbbbbbbbbbbb"

// withPlugins has the default harness be a plugin, and gives what puts another
// one into use.
func withPlugins(t *testing.T) (name string, use func(script string)) {
	a := hn.Default()
	name = a.Info().Name
	use = func(script string) { hn.Put(name, scripted{a, script}) }
	hn.SetPast(func(n, script string) (hn.Adapter, bool) { return scripted{a, script}, n == name })
	t.Cleanup(func() { hn.Put(name, a); hn.SetPast(nil) })
	use(plugin1)
	return name, use
}

func (h *harness) runs(addr string) string {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	a := h.b.agents[addr]
	if got := hn.ScriptOf(adapterOf(a.spec)); got != a.spec.Script {
		h.t.Errorf("%s: its spec says %s, and its adapter is %s", addr, a.spec.Script, got)
	}
	return a.spec.Script
}

// An agent that runs goes on with the plugin it was started with, through a
// restart of the daemon too. What starts after has the new one.
func TestPluginWhileAnAgentRuns(t *testing.T) {
	name, use := withPlugins(t)
	f := &fakeVersions{plugins: true}
	h := newHarness(t, withStore(), withVersions(t, f))
	h.up("backend")
	use(plugin2)
	h.b.Refresh()
	if got := h.runs("backend"); got != plugin1 {
		t.Errorf("after the switch it runs with %s", got)
	}
	h.restartBroker()
	eventually(t, "adopted", func() bool { h.advance(200 * time.Millisecond); return h.b.HarnessVersions()[hn.PluginOf(name)] != nil })
	if got := h.runs("backend"); got != plugin1 {
		t.Errorf("after a restart of the daemon it runs with %s", got)
	}
	h.up("frontend")
	if got := h.runs("frontend"); got != plugin2 {
		t.Errorf("one that starts now has %s", got)
	}
	got := h.b.HarnessVersions()[hn.PluginOf(name)]
	slices.Sort(got)
	if !slices.Equal(got, []string{plugin1, plugin2}) {
		t.Errorf("in use are %v", got)
	}
	started, _ := f.did()
	for _, p := range []string{plugin1, plugin2} {
		if !slices.Contains(started, hn.PluginOf(name)+" "+p) {
			t.Errorf("nothing says that %s worked: %v", p, started)
		}
	}
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "restarted", func() bool {
		h.advance(200 * time.Millisecond)
		return h.state("backend") == state.Idle && h.runs("backend") == plugin2
	})
}

// back goes back from a plugin, and from no program.
type back struct {
	*fakeVersions
	use func(string)
}

func (b back) StartFailed(name, v, why string) string {
	b.fakeVersions.StartFailed(name, v, why)
	if _, ok := hn.IsPlugin(name); ok && v == plugin2 {
		b.use(plugin1)
		return plugin1
	}
	return ""
}

// An agent that can't start with a new plugin starts with the one before.
func TestPluginDoesntStart(t *testing.T) {
	_, use := withPlugins(t)
	use(plugin2)
	var log eventLog
	f := &fakeVersions{plugins: true}
	h := newHarness(t, withEvents(&log), func(_ *harness, c *Config) { c.Versions = back{f, use} })
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 1, []string{"error: unknown option"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if got := h.runs("backend"); got != plugin1 {
		t.Errorf("it runs with %s", got)
	}
	said := ""
	for _, e := range log.take("backend") {
		if strings.Contains(e.Msg, "go back to") {
			said = e.Msg
		}
	}
	if !strings.Contains(said, "doesn't start here with its plugin 2") || !strings.Contains(said, "agents go back to 1,") {
		t.Errorf("said %q", said)
	}
}
