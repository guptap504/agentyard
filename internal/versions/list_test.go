package versions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

// unlist has the other tests have all harnesses again.
func unlist(t *testing.T) { t.Cleanup(func() { shelve(nil) }) }

func (w *world) needs(names ...string) {
	w.c.Needs = func() []string { return names }
	w.m = New(w.c)
}

func offered() string { return strings.Join(harness.Names(), " ") }

// A home's first list is what its agents are and what's on the computer. With
// none of those it's all there is, so there's something to choose.
func TestFirstList(t *testing.T) {
	for _, c := range []struct {
		needs, found []string
		want         string
	}{
		{[]string{"one"}, nil, "one"},
		{nil, []string{"two"}, "two"},
		{[]string{"one"}, []string{"one", "two"}, "one two"},
		{nil, nil, strings.Join(harness.Known(), " ")},
	} {
		synctest.Test(t, func(t *testing.T) {
			unlist(t)
			w := newWorld(t)
			w.c.Found = func() []string { return c.found }
			w.needs(c.needs...)
			w.run()()
			if got := offered(); got != c.want {
				t.Errorf("%v and %v: %q, want %q", c.needs, c.found, got, c.want)
			}
			// It's made once: what's found later isn't added by itself.
			w.c.Found = func() []string { return []string{"one", "two"} }
			w.needs(c.needs...)
			w.run()()
			if got := offered(); got != c.want {
				t.Errorf("the next start: %q, want %q", got, c.want)
			}
		})
	}
}

// One that an agent is and isn't on the list is added, and can't be removed.
// Nothing of one that's removed is looked at.
func TestListFollowsAgents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		unlist(t)
		w := newWorld(t)
		w.c.Found = func() []string { return []string{"one", "two"} }
		var gone []string
		w.c.Remove = func(_ context.Context, name string) error { gone = append(gone, name); return nil }
		w.needs("one")
		stop := w.run()
		if err := w.m.Drop(t.Context(), "one"); err == nil || !strings.Contains(err.Error(), "an agent of yours is The one") {
			t.Errorf("removed what an agent is: %v", err)
		}
		if err := w.m.Drop(t.Context(), "two"); err != nil {
			t.Fatal(err)
		}
		if got := offered(); got != "one" || !slices.Equal(gone, []string{"two"}) {
			t.Errorf("%q, and removed %q", got, gone)
		}
		if err := w.m.Drop(t.Context(), "two"); err == nil {
			t.Error("removed twice")
		}
		if err := w.m.Set(t.Context(), "two", ""); err == nil {
			t.Error("chose the version of one that isn't there")
		}
		if _, ok := harness.Get("two"); !ok {
			t.Error("its name isn't known any more")
		}
		stop()
		w.needs("one", "two", "nobody")
		stop = w.run()
		if got := offered(); got != "one two" {
			t.Errorf("an agent is two: %q", got)
		}
		stop()
	})
}

// The user chooses a version. One that passed here is used at once, another
// once it has, and a newer one doesn't take its place.
func TestSetVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "chosen")
		unlist(t)
		s.write(strings.Replace(plugin(s.name, "2", "3.0.0", "0.5", ""), "isolations = { \"none\" },", `isolations = { "none" },
    release = function(get, version)
      if version == "9.9.9" then error("nobody has that") end
      return { version = version, sums = { ["linux/amd64"] = ("a"):rep(64) } }
    end,`, 1))
		stop := s.run()
		defer func() { stop() }()
		set := func(v string) {
			t.Helper()
			if err := s.m.Set(t.Context(), s.name, v); err != nil {
				t.Fatal(err)
			}
		}
		for v, why := range map[string]string{"9.9.9": "nobody has that", "x": "isn't a version", "0.1.0": "from 0.5 on", "../1": "isn't a version"} {
			if err := s.m.Set(t.Context(), s.name, v); err == nil || !strings.Contains(err.Error(), why) {
				t.Errorf("%s: %v", v, err)
			}
		}
		s.tries()
		// No agent was one yet: it's got when one is.
		set("2.0.0")
		time.Sleep(time.Hour)
		s.want("2.0.0+2", "")
		if st := s.status(); !st.Kept || st.State != Current {
			t.Errorf("%+v", st)
		}
		s.m.Started(s.name, "2.0.0")
		time.Sleep(48 * time.Hour)
		s.want("2.0.0+2", "")

		set("2.5.0")
		time.Sleep(time.Hour)
		s.want("2.5.0+2", "2.5.0+2")
		set("2.0.0") // it ran here
		s.want("2.0.0+2", "")

		// One that fails leaves the one in use, and says so until the user chooses again.
		s.runs = func(program, _ string) bool { return program != "2.7.0" }
		set("2.7.0")
		time.Sleep(time.Hour)
		if st := s.status(); st.Version != "2.0.0" || st.State != Refused || !strings.Contains(st.Text(), "2.7.0 didn't pass: it starts; 2.0.0 stays in use") {
			t.Errorf("%+v: %s", st, st.Text())
		}
		s.tries()
		time.Sleep(48 * time.Hour)
		s.want("2.0.0+2", "")

		set("")
		time.Sleep(time.Hour)
		s.want("3.0.0+2", "") // it passed before
		if st := s.status(); st.Kept || st.State != Current || st.Failed != nil {
			t.Errorf("%+v", st)
		}
	})
}

// The user's own script is used at once, and no published one takes its place.
func TestOwnScript(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "mine")
		unlist(t)
		stop := s.run()
		defer func() { stop() }()
		files, err := s.m.Files(s.name)
		if err != nil {
			t.Fatal(err)
		}
		mine := map[string][]byte{s.name + ".lua": []byte(strings.Replace(string(files[s.name+".lua"]), "a coding agent", "my own", 1)), "more.js": []byte("//")}
		if err := s.m.Write(s.name, map[string][]byte{s.name + ".lua": []byte("connector {")}); err == nil {
			t.Error("a broken one is used")
		}
		if err := s.m.Write(s.name, mine); err != nil {
			t.Fatal(err)
		}
		is := func(own bool, about string) {
			t.Helper()
			for _, x := range s.m.Listed() {
				if x.Name == s.name && (x.Own != own || x.About != about || len(x.Hosts) != 1 || !slices.Equal(x.Logins, []string{"~/." + s.name, "$" + s.name + "_KEY"})) {
					t.Errorf("%+v", x)
				}
			}
		}
		is(true, "my own")
		s.put("2", "1.0.0", "")
		time.Sleep(48 * time.Hour)
		is(true, "my own")
		stop()
		s.m = New(s.c) // and by the next daemon
		stop = s.run()
		is(true, "my own")

		if err := s.m.Restore(t.Context(), s.name); err != nil {
			t.Fatal(err)
		}
		s.want("1.0.0+2", "")
		is(false, "a coding agent")
		if err := s.m.Restore(t.Context(), s.name); err == nil {
			t.Error("there's nothing to go back from")
		}
		if got := readList(s.home); !got[s.name] {
			t.Errorf("%v", got)
		}
	})
}

// What the user chose on one machine is done on another as they ask, whatever
// was chosen there before.
func TestTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "followed")
		unlist(t)
		there := New(Config{Home: t.TempDir(), Log: s.c.Log, Agents: func() map[string][]string { return nil }, Fetch: s.c.Fetch})
		if err := there.save(map[string]bool{"one": true}); err != nil {
			t.Fatal(err)
		}
		take := func(c Choice) {
			t.Helper()
			if err := there.Take(t.Context(), c); err != nil {
				t.Fatal(err)
			}
		}
		c, err := s.m.Choice(s.name)
		if err != nil || c.Version != nil || c.Files != nil {
			t.Fatalf("%+v %v", c, err)
		}
		take(c)
		if got := readList(there.c.Home); !got[s.name] || !got["one"] || len(got) != 2 {
			t.Errorf("%v", got)
		}
		is := func(want string) {
			t.Helper()
			got := "newest"
			if c, err := there.Choice("one"); err != nil {
				t.Fatal(err)
			} else if c.Version != nil {
				got = c.Version.Version
			}
			if got != want {
				t.Errorf("it stays on %s, not %s", got, want)
			}
		}
		rel := release("1.5.0")
		take(Choice{Name: "one", Version: &rel})
		is("1.5.0")
		if err := there.Set(t.Context(), "one", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		take(Choice{Name: "one", Version: &rel})
		is("1.5.0")
		take(Choice{Name: "one"})
		is("newest")

		// The user's own script goes along, and the shared one comes back.
		// (On there: the scripts of one process are where its last Manager's are.)
		mine := map[string][]byte{s.name + ".lua": []byte(strings.Replace(plugin(s.name, "1", "1.0.0", "", ""), "a coding agent", "my own", 1))}
		if err := there.Write(s.name, mine); err != nil {
			t.Fatal(err)
		}
		if c, err = there.Choice(s.name); err != nil || len(c.Files) != 1 {
			t.Fatalf("%+v %v", c, err)
		}
		for _, x := range []Choice{{Name: s.name}, c, {Name: s.name}} {
			if err := there.Take(t.Context(), x); err != nil {
				t.Fatal(err)
			}
			if got, err := there.Choice(s.name); err != nil || len(got.Files) != len(x.Files) {
				t.Errorf("%+v %v", got, err)
			}
		}

		bad := release("../x")
		for _, c := range []Choice{{Name: "../x"}, {Name: "nobody"}, {Name: "one", Version: &bad}} {
			if err := there.Take(t.Context(), c); err == nil {
				t.Errorf("%+v was done", c)
			}
		}
		if _, err := there.Choice("nobody"); err == nil {
			t.Error("there's a choice of one that isn't here")
		}
	})
}

// What there is is what's published, here or not, and what agentyard comes
// with, read from the list alone.
func TestLibrary(t *testing.T) {
	s := newShelf(t, "shown")
	unlist(t)
	nested := filepath.Join(s.from, "more", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "nested.lua"), []byte(plugin("nested", "1", "1.0.0", "", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	names := func() (out []string) {
		for _, p := range s.m.Library(t.Context(), true).List {
			if !slices.ContainsFunc(plugins.Shipped(), func(x pluginindex.Plugin) bool { return x.Name == p.Name }) {
				out = append(out, p.Folder+"/"+p.Name+" "+strings.Join(p.Harness.Hosts, ","))
			}
		}
		return out
	}
	both := []string{"more/nested api.nested.example", "/shown api.shown.example"}
	if got := names(); !slices.Equal(got, both) {
		t.Errorf("%q", got)
	}
	if err := s.m.Drop(t.Context(), s.name); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, both) {
		t.Errorf("%q", got)
	}
	t.Setenv(plugins.EnvFrom, filepath.Join(s.from, "gone"))
	if l := s.m.Library(t.Context(), true); l.Error == "" || len(l.List) != len(plugins.Shipped()) {
		t.Errorf("%+v", l)
	}
	if err := s.m.Add(t.Context(), "nested"); err == nil || errors.Is(err, context.Canceled) {
		t.Error("added one that can't be had")
	}
}
