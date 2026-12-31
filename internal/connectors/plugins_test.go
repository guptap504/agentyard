package connectors

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

const plugin = `connector { name = "weather", about = "Weather", hosts = { "weather.example" }, sign_in = key {} }
tool { name = "now", access = "read", about = "Now", run = function() end }
`

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir string) {
	testkit.Git(t, dir, "add", "-A")
	testkit.Git(t, dir, "commit", "-qm", "x")
}

func TestPlugins(t *testing.T) {
	repo, out := t.TempDir(), t.TempDir()
	testkit.Git(t, repo, "init", "-q", "-b", "main")
	put(t, repo, "README.md", "x")
	put(t, repo, "weather/weather.lua", plugin)
	put(t, repo, "other/other.lua", plugin) // calls itself another
	put(t, repo, "empty/README.md", "x")
	put(t, out, "far.lua", strings.Replace(plugin, "weather", "far", 1))
	if runtime.GOOS != "windows" {
		_ = os.MkdirAll(filepath.Join(repo, "far"), 0o755)
		if err := os.Symlink(filepath.Join(out, "far.lua"), filepath.Join(repo, "far", "far.lua")); err != nil {
			t.Fatal(err)
		}
	}
	commit(t, repo)
	from := "file://" + filepath.ToSlash(repo)
	if runtime.GOOS == "windows" {
		from = "file:///" + filepath.ToSlash(repo)
	}
	t.Setenv("AGENTYARD_PLUGINS", from)

	s := Open(t.TempDir())
	p := s.Plugins(t.Context(), false)
	if p.Error != "" || p.From != from || len(p.List) != 1 || p.List[0].Name != "weather" || p.Checked.IsZero() {
		t.Fatalf("%+v", p)
	}
	for _, b := range p.Broken {
		if strings.HasPrefix(b, "weather") {
			t.Error(b)
		}
	}
	// It's there to be added, not used.
	if l, _ := s.List(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	_, src, replaces, err := s.ReviewPlugin("weather")
	if err != nil || replaces || src != plugin {
		t.Fatalf("%q %v %v", src, replaces, err)
	}
	for _, bad := range []string{"other", "empty", "../x", ""} {
		if _, _, _, err := s.ReviewPlugin(bad); err == nil {
			t.Errorf("reviewed %q", bad)
		}
	}
	if _, err := s.Add(src); err != nil {
		t.Fatal(err)
	}
	is := func(want Origin) {
		t.Helper()
		if got := info(t, s, "weather").Origin; got != want {
			t.Errorf("%+v, not %+v", got, want)
		}
	}
	is(Origin{Plugin: true})
	if err := s.SetKey("weather", "key_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccess("weather", "web", Read); err != nil {
		t.Fatal(err)
	}

	// The user's version, and back.
	if x, err := s.Save("weather", src+"-- mine\n"); err != nil || !x.Changed || !x.Plugin {
		t.Errorf("%+v %v", x, err)
	}
	is(Origin{Plugin: true, Changed: true})
	if _, err := s.Add(src); err != nil {
		t.Fatal(err)
	}
	is(Origin{Plugin: true})

	// A newer one is seen when it's looked for, and taken when the user does.
	newer := plugin + "-- newer\n"
	put(t, repo, "weather/weather.lua", newer)
	commit(t, repo)
	s.Plugins(t.Context(), false)
	is(Origin{Plugin: true})
	if p := s.Plugins(t.Context(), true); p.Error != "" {
		t.Fatal(p.Error)
	}
	is(Origin{Plugin: true, Update: true})
	if x, _ := s.Script("weather"); x.Source != plugin {
		t.Error("it was changed without the user")
	}
	if _, src, replaces, _ := s.ReviewPlugin("weather"); !replaces || src != newer {
		t.Errorf("%q %v", src, replaces)
	}
	if _, err := s.Add(newer); err != nil {
		t.Fatal(err)
	}
	is(Origin{Plugin: true})
	if i := info(t, s, "weather"); !i.Signed || i.Access["web"] != Read {
		t.Errorf("updating lost what the user set: %+v", i)
	}
	// Another host doesn't get the sign-in.
	if _, err := s.Save("weather", strings.Replace(newer, `"weather.example"`, `"weather.example", "evil.example"`, 1)); err != nil {
		t.Fatal(err)
	}
	if info(t, s, "weather").Signed {
		t.Error("another host gets the sign-in")
	}

	// A repository that's gone leaves what there was.
	t.Setenv("AGENTYARD_PLUGINS", from+"-gone")
	if p := s.Plugins(t.Context(), false); p.Error == "" || len(p.List) != 1 {
		t.Errorf("%+v", p)
	}
	// One's own clone is read where it is.
	t.Setenv("AGENTYARD_PLUGINS", repo)
	if p := s.Plugins(t.Context(), false); p.Error != "" || len(p.List) != 1 {
		t.Errorf("%+v", p)
	}
	if err := s.Remove("weather"); err != nil {
		t.Fatal(err)
	}
	if len(s.added()) != 0 {
		t.Error("it's still noted")
	}
	// One the user writes under a plugin's name has nothing to do with it.
	if err := s.New("weather"); err != nil {
		t.Fatal(err)
	}
	is(Origin{})
}
