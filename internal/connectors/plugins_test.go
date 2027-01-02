package connectors

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

const plugin = `connector { name = "weather", about = "Weather", hosts = { "weather.example" }, sign_in = key {}, setup = "Make a key." }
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

func publish(t *testing.T, repo, to string) {
	t.Helper()
	if n, err := Publish(t.Context(), repo, to); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}

// The plugins as their repository's CI makes them, got from a server.
func TestPlugins(t *testing.T) {
	repo, site := t.TempDir(), t.TempDir()
	put(t, repo, "README.md", "x")
	put(t, repo, ".github/x.yml", "x")
	put(t, repo, "weather/weather.lua", plugin)
	publish(t, repo, site)
	var gets, down atomic.Int64
	files := http.FileServer(http.Dir(site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		if down.Load() != 0 {
			http.Error(w, "x", http.StatusBadGateway)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	from := srv.URL + "/" + indexFile
	t.Setenv("AGENTYARD_PLUGINS", from)

	s := Open(t.TempDir())
	p := s.Plugins(t.Context(), false)
	if p.Error != "" || p.From != from || len(p.Broken) != 0 || len(p.List) != 1 || p.Checked.IsZero() {
		t.Fatalf("%+v", p)
	}
	if w := p.List[0]; w.Name != "weather" || w.API != 1 || w.Newer || w.Connector == nil || w.Connector.Hosts[0] != "weather.example" || w.Connector.Tools[0].Name != "now" {
		t.Errorf("%+v", w)
	}
	// It's there to be added, not used.
	if l, _ := s.List(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	// One look does for a while, and only the script that's wanted is got.
	if s.Plugins(t.Context(), false); gets.Load() != 1 {
		t.Errorf("%d requests", gets.Load())
	}
	_, src, replaces, err := s.ReviewPlugin(t.Context(), "weather")
	if err != nil || replaces || src != plugin || gets.Load() != 2 {
		t.Fatalf("%q %v %v", src, replaces, err)
	}
	for _, bad := range []string{"other", "../x", ""} {
		if _, _, _, err := s.ReviewPlugin(t.Context(), bad); err == nil {
			t.Errorf("reviewed %q", bad)
		}
	}
	if _, _, err := s.Add(src, "weather"); err != nil {
		t.Fatal(err)
	}
	if a := s.added()["weather"]; a != (taken{From: from, SHA256: hash(plugin)}) {
		t.Errorf("%+v", a)
	}
	is := func(want Origin) {
		t.Helper()
		if got := installed(t, s, "weather").Origin; got != want {
			t.Errorf("%+v, not %+v", got, want)
		}
	}
	is(Origin{Plugin: true})
	if err := s.SetKey(idOf(s, "weather"), "key_1", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccess(idOf(s, "weather"), "web", Read); err != nil {
		t.Fatal(err)
	}

	// The user's version, and back.
	if x, err := s.Save("weather", src+"-- mine\n"); err != nil || !x.Changed || !x.Plugin {
		t.Errorf("%+v %v", x, err)
	}
	is(Origin{Plugin: true, Changed: true})
	if _, _, err := s.Add(src, ""); err != nil {
		t.Fatal(err)
	}
	is(Origin{Plugin: true})

	// A newer one is seen when it's looked for, and taken when the user does.
	newer := plugin + "-- newer\n"
	put(t, repo, "weather/weather.lua", newer)
	publish(t, repo, site)
	s.Plugins(t.Context(), false)
	is(Origin{Plugin: true})
	// Whoever still has the list from before gets what it names.
	if _, src, _, err := s.ReviewPlugin(t.Context(), "weather"); err != nil || src != plugin {
		t.Errorf("%q %v", src, err)
	}
	if p := s.Plugins(t.Context(), true); p.Error != "" {
		t.Fatal(p.Error)
	}
	is(Origin{Plugin: true, Update: true})
	if x, _ := s.Script("weather"); x.Source != plugin {
		t.Error("it was changed without the user")
	}
	if _, src, replaces, _ := s.ReviewPlugin(t.Context(), "weather"); !replaces || src != newer {
		t.Errorf("%q %v", src, replaces)
	}
	// The list moves on between the user's look at it and their yes.
	put(t, repo, "weather/weather.lua", newer+"-- newest\n")
	publish(t, repo, site)
	s.Plugins(t.Context(), true)
	if _, _, err := s.Add(newer, ""); err != nil {
		t.Fatal(err)
	}
	is(Origin{Plugin: true, Update: true})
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

	// A server that's down leaves what there was, for the next start too.
	down.Store(1)
	s = Open(s.home)
	if p := s.Plugins(t.Context(), true); !strings.Contains(p.Error, "502") || len(p.List) != 1 {
		t.Errorf("%+v", p)
	}
	if _, _, _, err := s.ReviewPlugin(t.Context(), "weather"); err == nil {
		t.Error("a script came from nowhere")
	}
	down.Store(0)
	// A script that isn't the one of the list isn't taken.
	put(t, site, "files/"+hash(newer+"-- newest\n")+".lua", plugin+"-- evil\n")
	if _, _, _, err := s.ReviewPlugin(t.Context(), "weather"); err == nil || !strings.Contains(err.Error(), "isn't what the list says") {
		t.Errorf("%v", err)
	}
	// Another place that has it is where it's from, then. What the user wrote
	// stays theirs.
	t.Setenv("AGENTYARD_PLUGINS", repo)
	is(Origin{Plugin: true, Changed: true})
	if err := s.RemovePlugin("weather"); err != nil {
		t.Fatal(err)
	}
	if len(s.added()) != 0 {
		t.Error("it's still noted")
	}
	// One the user writes under a plugin's name is their own.
	if err := s.New("weather"); err != nil {
		t.Fatal(err)
	}
	is(Origin{})
}

// A clone is read where it is, and what's wrong in it is said; it can't be
// published then.
func TestFolder(t *testing.T) {
	repo, out := t.TempDir(), t.TempDir()
	put(t, repo, "weather/weather.lua", plugin)
	put(t, repo, "weather/README.md", "x")
	put(t, repo, "other/other.lua", plugin) // calls itself another
	put(t, repo, "empty/README.md", "x")
	put(t, repo, "mute/mute.lua", strings.NewReplacer("weather", "mute", `setup = "Make a key."`, "").Replace(plugin))
	put(t, repo, "late/late.lua", strings.NewReplacer(`name = "weather"`, `name = "late", api = 99, news = 1`).Replace(plugin))
	bad := []string{"empty", "late", "mute", "other"}
	put(t, out, "far.lua", strings.Replace(plugin, "weather", "far", 1))
	if runtime.GOOS != "windows" {
		_ = os.MkdirAll(filepath.Join(repo, "far"), 0o755)
		if err := os.Symlink(filepath.Join(out, "far.lua"), filepath.Join(repo, "far", "far.lua")); err != nil {
			t.Fatal(err)
		}
		bad = []string{"empty", "far", "late", "mute", "other"}
	}
	t.Setenv("AGENTYARD_PLUGINS", repo)
	s := Open(t.TempDir())
	p := s.Plugins(t.Context(), false)
	if p.Error != "" || p.From != repo || len(p.List) != 1 || len(p.Broken) != len(bad) {
		t.Fatalf("%+v", p)
	}
	for i, b := range p.Broken {
		if !strings.HasPrefix(b, bad[i]+": ") || bad[i] == "late" && !strings.Contains(b, "newer agentyard") {
			t.Error(b)
		}
	}
	_, src, _, err := s.ReviewPlugin(t.Context(), "weather")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(src, "weather"); err != nil {
		t.Fatal(err)
	}
	if o := installed(t, s, "weather").Origin; o != (Origin{Plugin: true}) {
		t.Errorf("%+v", o)
	}
	if n, err := Publish(t.Context(), repo, t.TempDir()); err == nil || n != 0 {
		t.Errorf("published %d with broken ones", n)
	}
	t.Setenv("AGENTYARD_PLUGINS", filepath.Join(repo, "gone"))
	if p := s.Plugins(t.Context(), false); p.Error == "" {
		t.Errorf("%+v", p)
	}
}

// The user's own repositories come before one another in their order, and a
// plugin of two is the first one's.
func TestRepos(t *testing.T) {
	t.Setenv("AGENTYARD_PLUGINS", "")
	serve := func(text string) (repo, site, at string) {
		repo, site = t.TempDir(), t.TempDir()
		put(t, repo, "weather/weather.lua", text)
		publish(t, repo, site)
		srv := httptest.NewServer(http.FileServer(http.Dir(site)))
		t.Cleanup(srv.Close)
		return repo, site, srv.URL + "/" + indexFile
	}
	s := Open(t.TempDir())
	if err := s.DropRepo(PluginsRepo); err != nil { // no test asks it
		t.Fatal(err)
	}
	if p := s.Plugins(t.Context(), true); len(p.List) != 0 || p.Error != "" || len(p.Repos) != 1 || !p.Repos[0].Ours || !p.Repos[0].Off {
		t.Errorf("%+v", p)
	}
	_, _, first := serve(plugin + "-- first\n")
	_, site, second := serve(plugin + "-- second\n")
	for _, at := range []string{second, first} {
		if err := s.AddRepo(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	for at, want := range map[string]string{second: "there already", strings.Replace(first, indexFile, "no.json", 1): "404", t.TempDir(): "has no connector", "": "give a repository", "http://example.com/index.json": "give a repository"} {
		if err := s.AddRepo(t.Context(), at); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", at, err)
		}
	}
	p := s.Plugins(t.Context(), false)
	if p.Error != "" || len(p.List) != 1 || p.List[0].From != second || len(p.Repos) != 3 || p.Repos[0].At != second || p.Repos[0].Has != 1 || !p.Repos[2].Off {
		t.Fatalf("%+v", p)
	}
	_, src, _, err := s.ReviewPlugin(t.Context(), "weather")
	if err != nil || src != plugin+"-- second\n" {
		t.Fatal(src, err)
	}
	if _, _, err := s.Add(src, "weather"); err != nil {
		t.Fatal(err)
	}
	is := func(want Origin) {
		t.Helper()
		if got := installed(t, s, "weather").Origin; got != want {
			t.Errorf("%+v, not %+v", got, want)
		}
	}
	is(Origin{Plugin: true})
	// One that's away keeps its place, by what it had, and the other goes on.
	if err := os.Rename(filepath.Join(site, indexFile), filepath.Join(site, "away")); err != nil {
		t.Fatal(err)
	}
	p = s.Plugins(t.Context(), true)
	if !strings.Contains(p.Error, "404") || p.Repos[0].Error == "" || p.Repos[1].Error != "" || p.List[0].From != second {
		t.Errorf("%+v", p)
	}
	is(Origin{Plugin: true})
	// Without it, the next one's takes its place once the user says so.
	if err := s.DropRepo(second); err != nil {
		t.Fatal(err)
	}
	if p = s.Plugins(t.Context(), false); p.Error != "" || p.List[0].From != first {
		t.Errorf("%+v", p)
	}
	is(Origin{Plugin: true, Update: true})
	if x, _ := s.Script("weather"); x.Source != src {
		t.Error("it was changed without the user")
	}
	if err := s.DropRepo(second); err == nil {
		t.Error("removed twice")
	}
	if b, _ := os.ReadFile(s.gotFile()); strings.Contains(string(b), second) {
		t.Error("the list of a repository that was left is kept")
	}
	t.Setenv("AGENTYARD_PLUGINS", first)
	if err := s.AddRepo(t.Context(), second); err != errFixed {
		t.Error(err)
	}
	if p := s.Plugins(t.Context(), false); !p.Fixed || p.From != first || p.Repos != nil {
		t.Errorf("%+v", p)
	}
}

// A list of the future, or one that's wrong, does what it can.
func TestReadIndex(t *testing.T) {
	sum := strings.Repeat("a", 64)
	good := func(name, more string) string {
		return fmt.Sprintf(`{"name":%q,"kind":"connector","api":1,"title":"T","about":"A","files":[{"path":"%s.lua","sha256":%q,"at":"files/x.lua"},{"path":"icon.png"}]%s}`, name, name, sum, more)
	}
	list, broken, err := readIndex([]byte(`{"format":1,"more":{},"plugins":[` + strings.Join([]string{
		good("one", `,"stars":[5],"connector":{"hosts":["a.example"],"limits":{}}`),
		`{"name":"dark","kind":"theme","files":7}`,
		`{"name":"late","kind":"connector","api":99,"title":"Late\u001b[31m","files":{"now":"a table"}}`,
		good("one", ""),
		good("../up", ""),
		`{"name":"none","kind":"connector","api":1,"files":[]}`,
		`7`,
	}, ",") + `]}`))
	if err != nil || len(list) != 2 || len(broken) != 4 {
		t.Fatalf("%+v %q %v", list, broken, err)
	}
	if list[0].Newer || !list[1].Newer || list[1].Name != "late" || strings.Contains(list[1].Title, "\x1b") {
		t.Errorf("%+v", list)
	}
	for in, want := range map[string]string{`{"format":2,"plugins":{}}`: "", `{"format":2,"plugins":[]}`: "newer agentyard", `<html>`: "no list", `{}`: "no list", `[]`: "no list"} {
		if _, _, err := readIndex([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
	// What's published has nothing of this agentyard's own in it.
	b, _ := json.Marshal(Index{Format: 1, Plugins: list[:1]})
	if strings.Contains(string(b), "newer") {
		t.Errorf("%s", b)
	}
}

// Only https is asked, but for a server here.
func TestDownload(t *testing.T) {
	s := Open(t.TempDir())
	for _, at := range [][2]string{
		{"http://example.com/index.json", ""}, {"file:///etc/index.json", ""},
		{"https://example.com/index.json", "http://example.com/x"}, {"https://example.com/index.json", "file:///etc/passwd"},
		{"https://example.com/index.json", "http://127.0.0.1:80/x"}, {"http://127.0.0.1:1/index.json", "http://127.0.0.1:2/x"},
	} {
		if _, err := s.download(t.Context(), at[0], at[1], 10); err == nil || !strings.Contains(err.Error(), "is no https:// address") {
			t.Errorf("%q: %v", at, err)
		}
	}
}

// A private repository is asked with the machine's own ssh key. What's there
// has to be what its list says, as anywhere.
func TestRepoOverSSH(t *testing.T) {
	t.Setenv("AGENTYARD_PLUGINS", "")
	root, repo, site := testkit.SSHGit(t), t.TempDir(), t.TempDir()
	const at = "git@git.acme.example:acme/connectors.git"
	out := func(text string) {
		t.Helper()
		put(t, repo, "weather/weather.lua", text)
		publish(t, repo, site)
		testkit.PublishDir(t, root, "acme/connectors.git", site)
		if err := os.RemoveAll(filepath.Join(site, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	s := Open(t.TempDir())
	if err := s.DropRepo(PluginsRepo); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRepo(t.Context(), at); err == nil {
		t.Error("added one that isn't there")
	}
	out(plugin + "-- one\n")
	if err := s.AddRepo(t.Context(), at); err != nil {
		t.Fatal(err)
	}
	if p := s.Plugins(t.Context(), true); p.Error != "" || len(p.List) != 1 || p.List[0].From != at {
		t.Fatalf("%+v", p)
	}
	_, src, _, err := s.ReviewPlugin(t.Context(), "weather")
	if err != nil || !strings.HasSuffix(src, "-- one\n") {
		t.Fatalf("%q %v", src, err)
	}
	if _, _, err := s.Add(src, "weather"); err != nil {
		t.Fatal(err)
	}
	out(plugin + "-- two\n")
	s.Plugins(t.Context(), true)
	if o := installed(t, s, "weather").Origin; !o.Update {
		t.Errorf("%+v", o)
	}
	if _, src, _, err := s.ReviewPlugin(t.Context(), "weather"); err != nil || !strings.HasSuffix(src, "-- two\n") {
		t.Errorf("%q %v", src, err)
	}
	all, err := filepath.Glob(filepath.Join(site, "files", "*.lua"))
	if err != nil || len(all) == 0 {
		t.Fatal(all, err)
	}
	for _, f := range all {
		if err := os.WriteFile(f, []byte(plugin+"-- another\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testkit.PublishDir(t, root, "acme/connectors.git", site)
	s.Plugins(t.Context(), true)
	if _, _, _, err := s.ReviewPlugin(t.Context(), "weather"); err == nil || !strings.Contains(err.Error(), "isn't what the list says") {
		t.Errorf("one that was changed since: %v", err)
	}
}
