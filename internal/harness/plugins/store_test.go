package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

func files(name string, version int, more string) (string, map[string][]byte) {
	f := map[string][]byte{name + ".lua": []byte(script(name, version, more)), "extension.js": []byte("// brought")}
	return luaharness.Key(string(rune('0'+version)), luaharness.Fingerprint(f)), f
}

// What's kept is what its name says, whole, or it isn't used.
func TestStore(t *testing.T) {
	home := t.TempDir()
	key, f := files("kept", 1, "")
	var wg sync.WaitGroup
	for range 8 { // the daemon and a command, at the same moment
		wg.Go(func() {
			if err := Keep(home, "kept", key, f); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	a, err := Open(home, "kept", key)
	if err != nil || a.Script() != key || a.Info().Label != "The kept" || a.Load() != nil {
		t.Fatalf("%v", err)
	}
	dir := Dir(home, "kept", key)
	left, _ := os.ReadDir(filepath.Dir(dir))
	if len(left) != 1 {
		t.Errorf("writing it left something: %v", left)
	}

	lua := filepath.Join(dir, "kept.lua")
	for what, harm := range map[string]func() error{
		"cut off":           func() error { return os.Truncate(lua, 100) },
		"changed":           func() error { return os.WriteFile(lua, []byte(script("kept", 1, "--")), 0o644) },
		"a file is gone":    func() error { return os.Remove(filepath.Join(dir, "extension.js")) },
		"a file more":       func() error { return os.WriteFile(filepath.Join(dir, "more.js"), nil, 0o644) },
		"the script's gone": func() error { return os.Remove(lua) },
		"a folder in it":    func() error { return os.Mkdir(filepath.Join(dir, "sub"), 0o755) },
		"a link": func() error {
			other := filepath.Join(t.TempDir(), "x")
			if err := errors.Join(os.Rename(lua, other), os.Symlink(other, lua)); err != nil && runtime.GOOS == "windows" {
				return os.Remove(lua) // no right to make links
			} else if err != nil {
				return err
			}
			return nil
		},
		"too long": func() error { return os.Truncate(lua, maxFile+1) },
	} {
		if err := harm(); err != nil {
			t.Fatal(what, err)
		}
		if _, err := Open(home, "kept", key); err == nil {
			t.Errorf("%s: it's used", what)
		}
		if err := Keep(home, "kept", key, f); err != nil { // got again
			t.Fatal(what, err)
		}
		if _, err := Open(home, "kept", key); err != nil {
			t.Errorf("%s, and got again: %v", what, err)
		}
	}

	for _, c := range [][2]string{{"kept", "../kept/" + key}, {"kept", ""}, {"kept", ".."}, {"../kept", key}, {"Kept", key}, {"", key}} {
		if _, err := Open(home, c[0], c[1]); err == nil {
			t.Errorf("%q is opened", c)
		}
		if err := Keep(home, c[0], c[1], f); err == nil {
			t.Errorf("%q is written", c)
		}
	}
	newer := map[string][]byte{"kept.lua": []byte(strings.Replace(script("kept", 2, ""), "api = 6", "api = 99", 1))}
	nkey := luaharness.Key("2", luaharness.Fingerprint(newer))
	if err := Keep(home, "kept", nkey, newer); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(home, "kept", nkey); !errors.Is(err, ErrNewer) {
		t.Errorf("one for a newer agentyard: %v", err)
	}

	// What a program that was killed left goes after a while, and nothing of
	// anybody else's.
	old, now := filepath.Join(filepath.Dir(dir), newPrefix+"1"), filepath.Join(filepath.Dir(dir), newPrefix+"2")
	mine := filepath.Join(filepath.Dir(dir), "notes")
	for _, d := range []string{old, now, mine} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, before, before); err != nil {
		t.Fatal(err)
	}
	Drop(home, "kept", []string{key})
	if exists(old) || !exists(now) || !exists(mine) || !exists(dir) || exists(Dir(home, "kept", nkey)) {
		t.Error("what's removed is wrong")
	}
}

// A process uses one that's taken, and one that can't be had changes nothing.
func TestTake(t *testing.T) {
	home := t.TempDir()
	Use(home)
	one, f1 := files("taken", 1, "")
	two, f2 := files("taken", 2, "")
	if err := errors.Join(Keep(home, "taken", one, f1), Keep(home, "taken", two, f2)); err != nil {
		t.Fatal(err)
	}
	if err := Take("taken", one); err != nil {
		t.Fatal(err)
	}
	was, _ := harness.Get("taken")
	if err := Take("taken", two); err != nil {
		t.Fatal(err)
	}
	if now, _ := harness.Get("taken"); harness.ScriptOf(now) != two {
		t.Errorf("it uses %s", harness.ScriptOf(now))
	}
	if then, ok := harness.At("taken", one); !ok || then != was {
		t.Error("an agent that was started with the first has another now")
	}
	if err := os.Truncate(filepath.Join(Dir(home, "taken", two), "taken.lua"), 9); err != nil {
		t.Fatal(err)
	}
	if err := Take("taken", "3-0123456789ab"); err == nil {
		t.Error("one that isn't here is taken")
	}
	if now, _ := harness.Get("taken"); harness.ScriptOf(now) != two {
		t.Error("what it uses changed")
	}
	Gone("lost") // nothing's left of it, and agentyard has none
	a, ok := harness.Get("lost")
	if !ok || a.Info().Name != "lost" || harness.Default().Info().Name == "lost" {
		t.Error("a harness whose plugin is lost isn't known, or is what new agents are")
	}
	if _, err := a.Install(harness.InstallInput{}); err == nil {
		t.Error("it can be installed")
	}
}

// Hooks use what their agent was started with, whatever else there is.
func TestStarted(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	guest := filepath.Join(home, "guest")
	Use(home)
	one, f1 := files("hooked", 1, "")
	two, f2 := files("hooked", 2, "")
	if err := errors.Join(Keep(home, "hooked", one, f1), Keep(home, "hooked", two, f2), Take("hooked", one)); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	a, _ := harness.Get("hooked")
	uses := func(want string) {
		t.Helper()
		if now, _ := harness.Get("hooked"); harness.ScriptOf(now) != want {
			t.Errorf("its hooks use %s, want %s", harness.ScriptOf(now), want)
		}
	}
	for _, in := range []struct{ guest, see string }{{"", ""}, {guest, guest}} { // with no sandbox, and in one that sees it there
		if err := Started(root, home, in.guest, in.see, a); err != nil {
			t.Fatal(err)
		}
		if err := Take("hooked", two); err != nil {
			t.Fatal(err)
		}
		if err := UseStarted(state); err != nil {
			t.Error(err)
		}
		uses(one)
	}
	if b, err := os.ReadFile(filepath.Join(state, startedFile)); err != nil || !strings.Contains(string(b), guest) {
		t.Errorf("%s %v", b, err)
	}
	if !exists(filepath.Join(Dir(guest, "hooked", one), "hooked.lua")) || exists(Dir(guest, "hooked", two)) {
		t.Error("a sandbox has another plugin than its agent's")
	}

	// What an agent writes there itself, or what's damaged: an error, and the
	// hook goes on with what it has.
	if err := Take("hooked", two); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "hooked", "hooked\n" + one + "\n.\n", "hooked\n../" + one + "\n" + guest + "\n", "../hooked\n" + one + "\n" + guest + "\n",
		"hooked\n1-aaaaaaaaaaaa\n" + guest + "\n", "hooked\n" + one + "\n" + state + "\n", strings.Repeat("x", 1<<16)} {
		if err := os.WriteFile(filepath.Join(state, startedFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := UseStarted(state); err == nil {
			t.Errorf("%.60q is taken", text)
		}
		uses(two)
	}
	// An adapter that's no script has nothing to say.
	if err := Started(root, home, "", "", plain{a}); err != nil || exists(filepath.Join(state, startedFile)) {
		t.Errorf("it says something: %v", err)
	}
	if err := UseStarted(state); err != nil {
		t.Error(err)
	}
	uses(two)
}

type plain struct{ harness.Adapter }

// index serves a list of plugins on this machine.
type index struct {
	mu    sync.Mutex
	files map[string][]byte
	asked int
}

func serve(t *testing.T) (*index, string) {
	x := &index{files: map[string][]byte{}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.asked++
		b, ok := x.files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(s.Close)
	at := s.URL + "/" + pluginindex.Name
	t.Setenv(EnvFrom, at)
	return x, at
}

// has has it serve what's published of the folder from.
func (x *index) has(t *testing.T, from string) {
	t.Helper()
	to := t.TempDir()
	if _, err := Publish(from, to); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.files = map[string][]byte{}
	err := filepath.WalkDir(to, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(to, p)
		x.files[filepath.ToSlash(rel)], err = os.ReadFile(p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	forget()
}

// change changes the list as somebody who can would.
func (x *index) change(t *testing.T, f func(p map[string]any)) {
	t.Helper()
	x.mu.Lock()
	defer x.mu.Unlock()
	var in map[string]any
	if err := json.Unmarshal(x.files[pluginindex.Name], &in); err != nil {
		t.Fatal(err)
	}
	for _, p := range in["plugins"].([]any) {
		f(p.(map[string]any))
	}
	x.files[pluginindex.Name], _ = json.Marshal(in)
	forget()
}

func forget() {
	looked.Lock()
	looked.last = nil
	looked.Unlock()
}

func TestGet(t *testing.T) {
	x, _ := serve(t)
	harness.Put("first", luaharness.New("first", luaharness.MemFS{"first.lua": []byte(strings.Replace(script("first", 1, ""), "rank = 90", "rank = 0", 1))})) // what new agents are
	home, from, ctx := t.TempDir(), t.TempDir(), context.Background()
	put(t, from, "got/got.lua", script("got", 3, ""))
	x.has(t, from)
	get := func() (*luaharness.Adapter, error) {
		l, err := Look(ctx)
		if err != nil {
			return nil, err
		}
		rel, err := l.Of("got")
		if err != nil {
			return nil, err
		}
		if rel.Version == "" {
			return nil, errors.New("it isn't there")
		}
		return l.Get(ctx, home, "got", rel.Version)
	}
	a, err := get()
	if err != nil || !strings.HasPrefix(a.Script(), "3-") || a.Info().Label != "The got" {
		t.Fatalf("%v", err)
	}
	if b, err := Open(home, "got", a.Script()); err != nil || b.Script() != a.Script() {
		t.Fatalf("it isn't kept: %v", err)
	}
	asked := x.asked
	for range 5 {
		if _, err := Look(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if x.asked != asked {
		t.Error("the list is asked for again for each harness")
	}

	for what, c := range map[string]struct {
		do   func()
		want string
	}{
		"one for a newer agentyard":            {func() { x.change(t, func(p map[string]any) { p["api"] = 99 }) }, "needs a newer agentyard"},
		"another version than its script says": {func() { x.change(t, func(p map[string]any) { p["version"] = 4 }) }, "says version 3"},
		"a file that was changed":              {func() { x.spoil(func(b []byte) []byte { return append(b, "-- and more"...) }) }, "isn't what the list says"},
		"a file that's cut off":                {func() { x.spoil(func(b []byte) []byte { return b[:len(b)/2] }) }, "isn't what the list says"},
		"a file that's gone":                   {func() { x.spoil(func(b []byte) []byte { return nil }) }, "404"},
		"a list that's cut off": {func() {
			x.mu.Lock()
			x.files[pluginindex.Name] = x.files[pluginindex.Name][:40]
			x.mu.Unlock()
			forget()
		}, ""},
		"a file somewhere else": {func() {
			x.change(t, func(p map[string]any) { p["files"].([]any)[0].(map[string]any)["at"] = "../../etc/passwd" })
		}, ""},
		"a file with a path": {func() {
			x.change(t, func(p map[string]any) { p["files"].([]any)[0].(map[string]any)["path"] = "../got.lua" })
		}, ""},
	} {
		other := t.TempDir()
		x.has(t, from)
		c.do()
		home = other
		if _, err := get(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
		if exists(filepath.Join(other, Folder)) {
			t.Errorf("%s: something of it is kept", what)
		}
	}

	// A whole one whose script wants too much. The repository's own check
	// would refuse it: here somebody got round that.
	for what, c := range map[string]struct{ text, want string }{
		"it's what new agents are": {strings.Replace(script("got", 3, ""), "rank = 90", "rank = -1", 1), "its rank"},
		"it doesn't load":          {script("got", 3, "") + "\nerror('no')", "no"},
		"it lacks a function":      {strings.Replace(script("got", 3, ""), "render = function() end,", "", 1), "render"},
	} {
		x.has(t, from)
		sum := pluginindex.Hash([]byte(c.text))
		x.change(t, func(p map[string]any) {
			f := p["files"].([]any)[0].(map[string]any)
			f["sha256"], f["at"] = sum, "files/"+sum
		})
		x.files["files/"+sum] = []byte(c.text)
		home = t.TempDir()
		_, err := get()
		if _, bad := errors.AsType[*Bad](err); !bad || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
		if exists(filepath.Join(home, Folder)) {
			t.Errorf("%s: it's kept", what)
		}
	}
}

func (x *index) spoil(f func([]byte) []byte) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for n, b := range x.files {
		if n == pluginindex.Name {
			continue
		}
		if x.files[n] = f(b); x.files[n] == nil {
			delete(x.files, n)
		}
	}
}
