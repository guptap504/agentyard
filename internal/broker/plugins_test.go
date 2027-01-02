package broker

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// plugin1 and plugin2 are the default harness's own plugin, and a newer one.
var plugin1, plugin2 string

// withPlugins gives what puts another one of the two into use.
func withPlugins(t *testing.T) (name string, use func(script string)) {
	was := hn.Default()
	name = was.Info().Name
	files, err := plugins.Own(name).Files()
	if err != nil {
		t.Fatal(err)
	}
	files[name+".lua"] = regexp.MustCompile(`\bversion = \d+,`).ReplaceAll(files[name+".lua"], []byte("version = 99,"))
	newer := luaharness.New(name, luaharness.MemFS(files))
	plugin1, plugin2 = plugins.Own(name).Script(), newer.Script()
	if hn.Plain(plugin2) != "99" {
		t.Fatalf("the newer one is %s", plugin2)
	}
	all := map[string]hn.Adapter{plugin1: plugins.Own(name), plugin2: newer}
	use = func(script string) { hn.Put(name, all[script]) }
	hn.SetPast(func(n, script string) (hn.Adapter, bool) { return all[script], n == name && all[script] != nil })
	t.Cleanup(func() { hn.Put(name, was); hn.SetPast(nil) })
	use(plugin1)
	return name, use
}

// hooksOf is the plugin that the agent's hooks are told to use, and where.
func (h *harness) hooksOf(addr string) (script, at string) {
	b, err := os.ReadFile(filepath.Join(h.cfg.Dir, "state", addr, "agentyard-plugin"))
	if err != nil {
		h.t.Error(err)
		return "", ""
	}
	f := strings.Split(string(b), "\n")
	return f[1], f[2]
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
	t.Run("in a sandbox", func(t *testing.T) { pluginWhileAnAgentRuns(t, true) })
	t.Run("with none", func(t *testing.T) { pluginWhileAnAgentRuns(t, false) })
}

func pluginWhileAnAgentRuns(t *testing.T, sandbox bool) {
	name, use := withPlugins(t)
	f := &fakeVersions{plugins: true}
	opts := []option{withStore(), withVersions(t, f)}
	if !sandbox {
		opts = append(opts, withHost())
	}
	h := newHarness(t, opts...)
	see, kept := spec.GuestMount, filepath.Join(h.cfg.Dir, "guest")
	if !sandbox {
		see, kept = h.cfg.Dir, h.cfg.Dir
	}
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
	for addr, want := range map[string]string{"backend": plugin1, "frontend": plugin2} {
		if got, at := h.hooksOf(addr); got != want || at != see {
			t.Errorf("%s's hooks use %s in %s, want %s in %s", addr, got, at, want, see)
		}
		if _, err := plugins.Open(kept, name, want); err != nil {
			t.Errorf("%s's hooks can't have it: %v", addr, err)
		}
	}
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
	if !strings.Contains(said, "doesn't start here with its plugin 99") || !strings.Contains(said, "agents go back to "+hn.Plain(plugin1)+",") {
		t.Errorf("said %q", said)
	}
}
