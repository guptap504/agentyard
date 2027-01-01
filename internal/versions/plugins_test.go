package versions

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
)

// The repository of these tests is a folder: no test asks the real one.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "aynone-")
	if err != nil {
		panic(err)
	}
	os.Setenv(plugins.EnvFrom, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// plugin is a small one that's whole. Its program's newest version is what
// newest says.
func plugin(name string, version, newest, min, more string) string {
	return strings.NewReplacer("NAME", name, "VERSION", version, "NEWEST", newest, "MIN", min, "MORE", more).Replace(`connector {
  api = 6, version = VERSION, kind = "harness", name = "NAME", title = "The NAME", about = "a coding agent",
  hosts = { "api.NAME.example" }, reads = { files = { "~/.NAME" }, keys = { "NAME_KEY" } },
}
harness {
  info = { short = "NAME", binary = "NAME", rank = 90, version = "1.0.0", min_version = "MIN", isolations = { "none" },
    newest = function() return { version = "NEWEST", sums = { ["linux/amd64"] = ("a"):rep(64) } } end },
  install = function() return {} end,
  configure = function(input) return {} end,
  render = function() end,
  has_conversation = function() return false end,
  MORE
}
`)
}

// shelf is a world with a repository.
type shelf struct {
	*world
	from, name string
	runs       func(program, plugin string) bool
}

func newShelf(t *testing.T, name string) *shelf {
	s := &shelf{from: t.TempDir(), name: name, runs: func(string, string) bool { return true }}
	t.Setenv(plugins.EnvFrom, s.from)
	s.put("1", "1.0.0", "")
	s.world = newWorld(t)
	s.agents = map[string][]string{name: nil}
	try := func(_ context.Context, bin, plugin string) (Result, error) {
		program := strings.TrimPrefix(bin, name+" ")
		s.mu.Lock()
		defer s.mu.Unlock()
		s.did = append(s.did, "try "+program+"+"+harness.Plain(plugin))
		if !s.runs(program, harness.Plain(plugin)) {
			return Result{Failed: "it starts", Why: "no"}, nil
		}
		return Result{}, nil
	}
	s.c.Try = func(ctx context.Context, n, bin string) (Result, error) {
		a, _ := harness.Get(n)
		return try(ctx, bin, harness.ScriptOf(a))
	}
	s.c.TryWith = func(ctx context.Context, _, bin, plugin string) (Result, error) { return try(ctx, bin, plugin) }
	s.c.Log = slog.New(slog.NewTextHandler(t.Output(), nil)) // shown when it fails
	s.m = New(s.c)
	if err := s.m.Add(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { noPlugin(name) })
	return s
}

// noPlugin takes one out of the other tests' way.
func noPlugin(name string) {
	publish(name, "1.0.0", nil)
	harness.Put(name, fake{name: name})
	harness.Use(name, "")
	harness.Use(harness.PluginOf(name), "")
	harness.Keep(harness.PluginOf(name), false)
}

func (s *shelf) put(version, newest, more string) {
	s.write(plugin(s.name, version, newest, "", more))
}

func (s *shelf) write(text string) {
	p := filepath.Join(s.from, s.name, s.name+".lua")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		panic(err)
	}
}

// used are the program and the plugin that the next agent has.
func (s *shelf) used() string {
	a, ok := harness.Get(s.name)
	if !ok {
		return "nothing"
	}
	return harness.Plain(harness.VersionOf(a)) + "+" + harness.Plain(harness.ScriptOf(a))
}

func (s *shelf) want(use, tried string) {
	s.t.Helper()
	if got := s.used(); got != use {
		s.t.Errorf("it's %s, want %s", got, use)
	}
	if got := s.tries(); got != tried {
		s.t.Errorf("tried %q, want %q", got, tried)
	}
}

func (s *shelf) status() Status {
	s.t.Helper()
	for _, st := range s.m.Status() {
		if st.Harness == s.name {
			if st.Plugin == nil {
				s.t.Fatal("its plugin has no status")
			}
			return st
		}
	}
	s.t.Fatal("it has no status")
	return Status{}
}

// A harness there's a plugin of is there like the others, with no release of
// agentyard. Newer plugins are tried with the program in use, once an agent
// ran it.
func TestPluginOfANewHarness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "fresh")
		s.want("1.0.0+1", "")
		stop := s.run()
		time.Sleep(time.Hour)
		if st := s.status(); st.State != Current || st.Plugin.State != Current || harness.Plain(st.Plugin.Version) != "1" {
			t.Errorf("%+v %+v", st, st.Plugin)
		}
		// Nobody ran it: what it is can be checked, and no more.
		s.put("2", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+2", "")

		s.m.Started(s.name, "1.0.0")
		s.put("3", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+3", "1.0.0+3")
		stop()

		// The next daemon has it still, and one with no network.
		t.Setenv(plugins.EnvFrom, filepath.Join(s.from, "gone"))
		s.m = New(s.c)
		s.want("1.0.0+3", "")
	})
}

// One that fails its try isn't used, nor tried again until there's another, or
// another program.
func TestPluginThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "failing")
		stop := s.run()
		defer stop()
		s.m.Started(s.name, "1.0.0")
		time.Sleep(time.Hour)
		s.tries()
		s.runs = func(program, plugin string) bool { return plugin != "2" || program == "1.1.0" }
		s.put("2", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+1", "1.0.0+2, 1.0.0+2, 1.0.0+1")
		if p := s.status().Plugin; p.State != Refused || !strings.Contains(p.Text(), "it starts") {
			t.Errorf("%s %s", p.State, p.Text())
		}
		time.Sleep(50 * time.Hour)
		s.want("1.0.0+1", "")
		s.put("1", "1.0.0", "") // taken back
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+1", "")
		if p := s.status().Plugin; p.State != Current {
			t.Errorf("it still says %s: %s", p.State, p.Text())
		}
	})
}

// A new program that only a newer plugin runs is found with it, whichever is
// looked at first, and so is a plugin that only a newer program runs with.
func TestBothNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "pair")
		stop := s.run()
		defer stop()
		s.m.Started(s.name, "1.0.0")
		time.Sleep(time.Hour)
		s.tries()
		s.runs = func(program, plugin string) bool { return (program == "1.1.0") == (plugin == "2") }
		s.put("2", "1.1.0", "")
		time.Sleep(50 * time.Hour)
		if got := s.used(); got != "1.1.0+2" {
			t.Errorf("it's %s, tried %s", got, s.tries())
		}
		st := s.status()
		if st.State != Current || st.Plugin.State != Current {
			t.Errorf("%s, %s", st.Text(), st.Plugin.Text())
		}
		s.tries()
		time.Sleep(50 * time.Hour)
		s.want("1.1.0+2", "")
	})
}

// The new program came out first, and failed: once there's a plugin for it,
// it's tried again.
func TestPluginAfterItsProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "late")
		stop := s.run()
		defer stop()
		s.m.Started(s.name, "1.0.0")
		time.Sleep(time.Hour)
		s.runs = func(program, plugin string) bool { return program == "1.0.0" || plugin == "3" }
		s.put("2", "1.1.0", "")
		time.Sleep(50 * time.Hour)
		if got := s.used(); got != "1.0.0+2" {
			t.Errorf("it's %s, tried %s", got, s.tries())
		}
		if st := s.status(); st.State != Refused {
			t.Errorf("%s", st.Text())
		}
		s.put("3", "1.1.0", "")
		time.Sleep(50 * time.Hour)
		if got := s.used(); got != "1.1.0+3" {
			t.Errorf("it's %s, tried %s", got, s.tries())
		}
	})
}

// What can't be used at all isn't, and says why: nothing of it is run.
func TestPluginThatCantBeUsed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "bad")
		stop := s.run()
		defer stop()
		s.m.Started(s.name, "1.0.0")
		time.Sleep(time.Hour)
		s.tries()
		for _, c := range []struct{ text, want, tried string }{
			{plugin(s.name, "2", "1.0.0", "", "") + "error('no')", "no", ""},
			{strings.Replace(plugin(s.name, "2", "1.0.0", "", ""), "api = 6", "api = 99", 1), "newer agentyard", ""},
			{strings.Replace(plugin(s.name, "2", "1.0.0", "", ""), "render = function() end,", "", 1), "no function render", ""},
			{plugin(s.name, "2", "1.0.0", "1.5.0", ""), "it needs The bad 1.5.0", "1.0.0+1"},
		} {
			s.write(c.text)
			time.Sleep(25 * time.Hour)
			s.want("1.0.0+1", c.tried)
			why := ""
			if p := s.status().Plugin; p.Failed != nil {
				why = p.Failed.Why
			} else {
				why = p.Text()
			}
			if !strings.Contains(why, c.want) {
				t.Errorf("%s, want %s", why, c.want)
			}
		}
		s.put("2", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+2", "1.0.0+2")
	})
}

// An agent that can't start with a plugin that never worked here goes back to
// the last that did. The user's own choice stays.
func TestPluginBackAndChosen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "back")
		stop := s.run()
		of := harness.PluginOf(s.name)
		a, _ := harness.Get(s.name)
		one := harness.ScriptOf(a)
		s.m.Started(s.name, "1.0.0")
		s.m.Started(of, one)
		time.Sleep(time.Hour)
		s.put("2", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+2", "1.0.0+2")
		a, _ = harness.Get(s.name)
		two := harness.ScriptOf(a)
		if to := s.m.StartFailed(of, two, "it exits"); to != one {
			t.Errorf("back to %q", to)
		}
		s.want("1.0.0+1", "")
		if to := s.m.StartFailed(of, one, "it exits"); to != "" {
			t.Errorf("one that worked is given up for %q", to)
		}

		s.put("3", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+3", "1.0.0+3")
		if err := s.m.Choose(of, one); err != nil {
			t.Fatal(err)
		}
		s.put("4", "1.0.0", "")
		time.Sleep(50 * time.Hour)
		if got := s.used(); got != "1.0.0+1" {
			t.Errorf("the user chose 1, and it's %s", got)
		}
		stop()
		s.m = New(s.c)
		if got := s.used(); got != "1.0.0+1" {
			t.Errorf("after a restart it's %s", got)
		}
		if err := s.m.Choose(of, ""); err != nil {
			t.Fatal(err)
		}
		defer s.run()()
		time.Sleep(50 * time.Hour)
		if got := s.used(); got != "1.0.0+4" {
			t.Errorf("the newest again, and it's %s", got)
		}
	})
}

// One that's damaged on the disk gives way to the last that worked, and comes
// back; with none left the harness is there, and says what's wrong.
func TestDamagedPlugin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "harmed")
		of := harness.PluginOf(s.name)
		stop := s.run()
		s.m.Started(s.name, "1.0.0")
		a, _ := harness.Get(s.name)
		one := harness.ScriptOf(a)
		s.m.Started(of, one)
		time.Sleep(time.Hour)
		s.put("2", "1.0.0", "")
		time.Sleep(25 * time.Hour)
		s.want("1.0.0+2", "1.0.0+2")
		a, _ = harness.Get(s.name)
		two := harness.ScriptOf(a)
		stop()
		harm := func(script string) {
			if err := os.Truncate(filepath.Join(plugins.Dir(s.home, s.name, script), s.name+".lua"), 50); err != nil {
				t.Fatal(err)
			}
		}
		harm(two)
		if err := plugins.Take(s.name, one); err != nil { // another process, which read none of it
			t.Fatal(err)
		}
		harness.Forget(s.name, two)
		s.m = New(s.c)
		if got := s.used(); got != "1.0.0+1" {
			t.Errorf("it's %s", got)
		}
		stop = s.run()
		time.Sleep(25 * time.Hour)
		if got := s.used(); got != "1.0.0+2" {
			t.Errorf("it isn't got again: %s", got)
		}
		stop()
	})
}

// A record of an agentyard that had no plugins, or one that's nonsense, is
// read still.
func TestRecordWithPlugins(t *testing.T) {
	home := t.TempDir()
	for _, text := range []string{
		`{"one":{"in_use":{"version":"1.0.0"}}}`,
		`{"one-plugin":{"in_use":{"version":"../../x"}},"-plugin":{},"nobody-plugin":null}`,
		`{"NoBody-plugin":{"in_use":{"version":"1-0123456789ab"}}}`, `[]`, ``, `{"one-plugin":`,
	} {
		if err := os.WriteFile(filepath.Join(home, File), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Read(home, map[string][]string{"one": nil}); len(got) != 1 || got[0].Version != "1.0.0" || got[0].Plugin != nil {
			t.Errorf("%s: %+v", text, got)
		}
	}
	if err := os.WriteFile(filepath.Join(home, File), []byte(`{"vanished-plugin":{"in_use":{"version":"1-0123456789ab"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { noPlugin("vanished") })
	Load(home)
	a, ok := harness.Get("vanished")
	if !ok || harness.Default().Info().Name == "vanished" {
		t.Fatal("a harness whose plugin is gone isn't known, or is the default")
	}
	if _, err := a.Install(harness.InstallInput{}); err == nil {
		t.Error("it can be used")
	}
}

// What a plugin is compared with, of the harnesses in Go.
func (fake) UI() harness.UI         { return harness.UI{} }
func (fake) Auth() harness.Auth     { return harness.Auth{} }
func (fake) Status() harness.Status { return harness.Status{} }

// A newer agentyard whose own copy is newer uses that at once, unless the user
// chose another; an older one's is kept to go back to.
func TestNewerAgentyardsOwnPlugin(t *testing.T) {
	old, own, next := "1-aaaaaaaaaaaa", "2-bbbbbbbbbbbb", "3-cccccccccccc"
	sums := map[string]string{"files": strings.Repeat("a", 64)}
	rel := func(v string) harness.Release { return harness.Release{Version: v, Sums: sums} }
	for _, c := range []struct {
		name  string
		r     record
		gone  string // what can't be had
		takes string // "" is its own
	}{
		{"nothing was got", record{}, "", ""},
		{"an older one was", record{InUse: rel(old), Worked: []string{old}}, "", ""},
		{"an older one was chosen", record{InUse: rel(old), Kept: true}, "", old},
		{"a newer one was", record{InUse: rel(next)}, "", next},
		{"a newer one is damaged, and an older one is there", record{InUse: rel(next), Passed: []harness.Release{rel(old)}, Worked: []string{old}}, next, ""},
		{"the chosen one is damaged", record{InUse: rel(old), Kept: true}, old, ""},
	} {
		took := "nothing"
		tool := Tool{Name: "x-plugin", Of: "x", BuiltIn: rel(own), has: func(string) bool { return true }, take: func(v string) error {
			if v == c.gone && v != "" {
				return os.ErrNotExist
			}
			took = v
			return nil
		}}
		if c.r.take(tool); took != c.takes && !(c.takes == "" && took == own) {
			t.Errorf("%s: it takes %q, want %q", c.name, took, c.takes)
		}
	}
}
