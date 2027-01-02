package plugins

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/scripts"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

// script is a small plugin that's whole, with text put in its harness { … }.
func script(name string, version int, more string) string {
	return strings.NewReplacer("NAME", name, "VERSION", string(rune('0'+version)), "MORE", more).Replace(`connector {
  api = 6, version = VERSION, kind = "harness", name = "NAME", title = "The NAME", about = "a coding agent",
  hosts = { "api.NAME.example" }, reads = { files = { "~/.NAME" }, keys = { "NAME_KEY" } },
}
harness {
  info = { short = "NAME", binary = "NAME", rank = 90, version = "1.0.0", isolations = { "none" } },
  install = function() return {} end,
  configure = function(input) return {} end,
  render = function() end,
  has_conversation = function() return false end,
  MORE
}
`)
}

func put(t *testing.T, dir, file, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPublish(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	put(t, from, "one/one.lua", script("one", 1, ""))
	put(t, from, "one/extension.js", "// brought")
	put(t, from, "one/one_test.go", "package one")
	put(t, from, "one/README.md", "what it is")
	put(t, from, "one/testdata/x.json", "{}")
	put(t, from, "two/two.lua", script("two", 3, ""))
	put(t, from, "tools/main.go", "package main") // the repository's own
	publish := func(want string) {
		t.Helper()
		_, err := Publish(from, to)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("%v, and not %q", err, want)
		}
	}
	publish("")
	b, err := os.ReadFile(filepath.Join(to, pluginindex.Name))
	if err != nil {
		t.Fatal(err)
	}
	list, broken, err := pluginindex.Read(b, pluginindex.Harness, "coding agents", luaharness.API)
	if err != nil || len(broken) > 0 || len(list) != 2 || list[0].Version != 1 || list[1].Version != 3 || list[0].Title != "The one" {
		t.Fatalf("%+v %q %v", list, broken, err)
	}
	if f := list[0].Files; len(f) != 2 || f[0].Path != "extension.js" || f[1].Path != "one.lua" {
		t.Errorf("its tests and what's written about it aren't part of it: %+v", f)
	}
	publish("") // again, with nothing changed

	put(t, from, "one/extension.js", "// another")
	publish("one: it changed since version 1 was published: say version = 2")
	put(t, from, "one/one.lua", script("one", 2, ""))
	publish("")
	put(t, from, "two/two.lua", script("two", 2, ""))
	publish("two: version 3 was published already, and this is 2")
	put(t, from, "two/two.lua", script("two", 4, "nonsense = 1,"))
	publish("nonsense")
	put(t, from, "two/two.lua", strings.Replace(script("two", 4, ""), `"~/.two"`, `"~/.one/login"`, 1))
	publish("which is two's") // whichever is asked first
	os.Rename(filepath.Join(from, "two"), filepath.Join(from, "three"))
	publish("two: it was published already")
}

// What's published, and a clone, both make agentyard's own copy.
func TestCopy(t *testing.T) {
	site, to := t.TempDir(), t.TempDir()
	if _, err := Publish(filepath.Join("..", "scripts"), site); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	put(t, to, "embed.go", "package scripts")
	put(t, to, "gone/gone.lua", "")
	names, err := Copy(t.Context(), Source{At: srv.URL + "/index.json"}, to)
	if err != nil || len(names) != len(scripts.All()) {
		t.Fatalf("%q %v", names, err)
	}
	for _, a := range scripts.All() {
		want, _ := a.Files()
		got, err := luaharness.New(a.Name(), os.DirFS(filepath.Join(to, a.Name()))).Files()
		if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s isn't what it was: %v", a.Name(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(to, "gone")); err == nil {
		t.Error("one that's no longer published is still there")
	}
	if _, err := os.Stat(filepath.Join(to, "embed.go")); err != nil {
		t.Error("the folder's own file is gone")
	}

	bad := t.TempDir()
	put(t, bad, "one/one.lua", "connector {")
	if _, err := Copy(t.Context(), Source{At: bad}, to); err == nil {
		t.Error("took one that doesn't load")
	}
	if len(scripts.All()) == 0 || !exists(filepath.Join(to, scripts.All()[0].Name())) {
		t.Error("what was there is gone, though nothing was copied")
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// What came from where the environment says is known to be from there, so that
// agentyard's own takes its place once the environment says nothing.
func TestFromTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	for at, repo := range map[string]string{dir: dir, Index: "", "https://plugins.example/index.json": "https://plugins.example/index.json"} {
		t.Setenv(EnvFrom, at)
		if all, fixed := From(); !fixed || len(all) != 1 || all[0].At != at || all[0].Repo != repo {
			t.Errorf("%s: %+v %v", at, all, fixed)
		}
	}
}
