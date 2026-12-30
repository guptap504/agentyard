package browser_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/browser"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/wire"
)

var today = time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)

func been(url, title string, visits, daysAgo int, typed bool) browser.Been {
	return browser.Been{URL: url, Title: title, Visits: visits, Last: today.Add(-time.Duration(daysAgo) * 24 * time.Hour).Unix(), Typed: typed}
}

func some() browser.Past {
	return browser.PastOf(today,
		been("https://github.com/", "GitHub", 40, 0, true),
		been("https://github.com/egoist/mygo", "egoist/mygo", 9, 1, false),
		been("https://github.com/egoist/other", "other", 1, 1, false),
		been("https://www.example.com/", "Example", 5, 2, false),
		been("https://once.example.org/x", "Seen once", 1, 0, false),
		been("http://plain.test/", "Plain", 3, 0, false),
		been("http://localhost:5173/settings", "My app", 4, 0, false),
		been("https://old.dev/", "Old", 30, 700, false),
		been("https://okay.dev/", "Newer", 2, 0, false),
		been("https://xn--mnchen-3ya.de/caf%C3%A9", "Zur Stadt", 3, 0, false),
		been("https://www.google.com/search?q=go+generics", "go generics - Google Search", 1, 0, false),
	)
}

func TestCompletes(t *testing.T) {
	p := some()
	for typed, want := range map[string][2]string{
		"g":                        {"ithub.com", "https://github.com/"},
		"GitH":                     {"ub.com", "https://github.com/"},
		"github.com":               {}, // whole
		"github.com/":              {}, // whole
		"github.com/e":             {"goist/mygo", "https://github.com/egoist/mygo"},
		"github.com/egoist/o":      {}, // seen once
		"github.com/egoist/mygo":   {},
		"https://gi":               {"thub.com", "https://github.com/"},
		"http://gi":                {},
		"exam":                     {"ple.com", "https://www.example.com/"},
		"www.exam":                 {"ple.com", "https://www.example.com/"},
		"once":                     {}, // seen once: it may be a search
		"once.":                    {"example.org", "https://once.example.org/"},
		"pl":                       {"ain.test", "http://plain.test/"},
		"local":                    {"host:5173", "http://localhost:5173/"},
		"localhost:":               {"5173", "http://localhost:5173/"},
		"localhost:5173/s":         {"ettings", "http://localhost:5173/settings"},
		"o":                        {"kay.dev", "https://okay.dev/"}, // the other is two years old
		"mün":                      {"chen.de", "https://xn--mnchen-3ya.de/"},
		"MÜN":                      {"chen.de", "https://xn--mnchen-3ya.de/"},
		"":                         {},
		" g":                       {},
		"g ":                       {},
		"github.com ego":           {},
		"https://":                 {},
		"://":                      {},
		"egoist":                   {}, // a title isn't an address
		"\xff":                     {},
		strings.Repeat("g", 9_000): {},
	} {
		rest, to := p.Complete(typed)
		if rest != want[0] || to != want[1] {
			t.Errorf("%.30q goes on with %q to %q, want %q", typed, rest, to, want)
		}
	}
}

func TestFindInHistory(t *testing.T) {
	p := some()
	for typed, want := range map[string]string{
		"github":             "https://github.com/",
		"mygo":               "https://github.com/egoist/mygo",
		"ego OTHER":          "https://github.com/egoist/other",
		"generics go":        "https://www.google.com/search?q=go+generics",
		"stadt":              "https://xn--mnchen-3ya.de/caf%C3%A9",
		"café":               "https://xn--mnchen-3ya.de/caf%C3%A9",
		"münchen":            "https://xn--mnchen-3ya.de/caf%C3%A9",
		"https://www.exampl": "https://www.example.com/",
		"":                   "https://github.com/",
		"nothing has this":   "",
		"\u202e":             "",
	} {
		got := p.Find(typed)
		if first := append(got, "")[0]; first != want {
			t.Errorf("%q finds %q first, want %q", typed, first, want)
		}
	}
	if got := p.Find("e"); !slices.Contains(got, "https://once.example.org/x") {
		t.Errorf("a page seen once isn't listed: %q", got)
	}
}

func TestReadable(t *testing.T) {
	for host, want := range map[string]string{
		"example.com": "example.com", "xn--mnchen-3ya.de": "münchen.de", "xn--mnchen-3ya.de:8080": "münchen.de:8080", "www.xn--fiqs8s": "www.中国",
		"xn--r8jz45g.jp": "例え.jp", "xn--80ak6aa92e.com": "аррӏе.com", "xn--h28h.la": "xn--h28h.la", // a picture of a face, not letters
		"xn--.com": "xn--.com", "xn--99999999999999.com": "xn--99999999999999.com", "xn---.com": "xn---.com", "xn--a-\xff.com": "xn--a-\xff.com",
	} {
		if got := browser.Readable(host); got != want {
			t.Errorf("%q reads %q, want %q", host, got, want)
		}
	}
}

func FuzzReadable(f *testing.F) {
	f.Add("xn--mnchen-3ya.de")
	f.Fuzz(func(t *testing.T, host string) { browser.Readable(host) })
}

func FuzzComplete(f *testing.F) {
	for _, x := range []string{"g", "https://x", "\xff", "ß", "İ", "github.com/%"} {
		f.Add(x, "https://github.com/"+x)
	}
	f.Fuzz(func(t *testing.T, typed, url string) {
		p := browser.PastOf(today, been("https://github.com/a?b", "x", 3, 0, true), been(url, typed, 3, 0, true))
		rest, to := p.Complete(typed)
		if (rest == "") != (to == "") || to != "" && browser.Address(to) != to {
			t.Errorf("%q with %q goes on with %q to %q", typed, url, rest, to)
		}
		p.Find(typed)
	})
}

// Typing stays quick with a full history of long titles.
func TestQuick(t *testing.T) {
	var all []browser.Been
	for i := range browser.MaxHistory {
		all = append(all, been(fmt.Sprintf("https://host%d.example/%s", i%900, strings.Repeat("p", i%200)+fmt.Sprint(i)), strings.Repeat("a title é ", 30), i%50+1, i%400, i%7 == 0))
	}
	p := browser.PastOf(today, all...)
	begin := time.Now()
	const letters = "host123.example/ppp"
	for i := range letters {
		p.Complete(letters[:i+1])
		p.Find(letters[:i+1])
	}
	if each := time.Since(begin) / time.Duration(len(letters)); each > 60*time.Millisecond { // 5 here; -race and a busy computer take more
		t.Errorf("a letter takes %v", each)
	} else {
		t.Logf("a letter takes %v", each)
	}
}

// ---- its file

func TestHistoryFile(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "browser", "history.json")
	f := browser.FilesIn(filepath.Dir(name))
	// Many writes at the same time: the last one asked for stays, whole.
	var wg sync.WaitGroup
	for n := 1; n <= 40; n++ {
		wg.Go(func() {
			v := been("https://a.com/", strings.Repeat("x", 1000)+fmt.Sprint(n), n, 0, false)
			if err := f.Keep(n, &v); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := browser.FilesIn(filepath.Dir(name)).Read(); len(got) != 1 || got[0].Visits != 40 {
		t.Errorf("read %+v", got)
	}
	if i, err := os.Stat(name); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", i, err)
	}
	if list, _ := os.ReadDir(filepath.Dir(name)); len(list) != 1 {
		t.Errorf("left there: %v", list)
	}
	// Damaged: put aside, and gone once the history is cleared.
	for _, text := range []string{"", "{", `{"pages":7}`, "\x00\x01"} {
		_ = os.WriteFile(name, []byte(text), 0o600)
		if got := f.Read(); got != nil {
			t.Errorf("%q read %+v", text, got)
		}
		if _, err := os.Stat(name + ".damaged"); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	if err := f.Keep(41); err != nil {
		t.Error(err)
	}
	if list, _ := os.ReadDir(filepath.Dir(name)); len(list) != 0 {
		t.Errorf("cleared, there's %v", list)
	}
}

func TestStrangeEntries(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "browser", "history.json")
	_ = os.MkdirAll(filepath.Dir(name), 0o700)
	_ = os.WriteFile(name, []byte(`{"pages":[null,{},{"url":"javascript:alert(1)","visits":9},{"url":"https://me:pw@secret.com/","visits":9},{"url":"file:///etc/passwd","visits":9},
{"url":"https://good.com/","title":"Good\u202e\u0000`+strings.Repeat("long ", 5000)+`","visits":-4,"last":99999999999999},{"url":"https://big.com/`+strings.Repeat("x", 9000)+`","visits":3},{"url":"https://turn.com/\u202ex","visits":3}]}`), 0o600)
	r := browse(t, uitest.Options{StateDir: dir})
	r.letters("good")
	r.suggests("Search", "Good")
	r.key(keys.PageAddress)
	for _, w := range []string{"secret", "passwd", "alert", "big", "turn"} {
		r.letters(w)
		r.suggests()
		r.key(keys.PageAddress)
	}
}

// ---- in the pane

// letters types as a person does.
func (r *rig) letters(text string) {
	r.T.Helper()
	for _, x := range text {
		r.Type(string(x))
	}
	r.Settle()
}

func (r *rig) list() (all []ui.AccessInfo) {
	var in ui.Rect
	for _, x := range r.AccessAll() {
		if x.Name == "Suggestions" {
			in = x.Bounds
		}
		if c := center(x.Bounds); x.Role == ui.RoleListItem && c.X > in.X && c.X < in.X+in.W && c.Y > in.Y && c.Y < in.Y+in.H {
			all = append(all, x)
		}
	}
	return all
}

// suggests checks the list, from the top, by how the rows begin.
func (r *rig) suggests(want ...string) {
	r.T.Helper()
	var got []string
	for _, x := range r.list() {
		got = append(got, x.Name)
	}
	ok := len(got) == len(want)
	for i := range min(len(got), len(want)) {
		ok = ok && strings.HasPrefix(got[i], want[i])
	}
	if !ok {
		r.T.Errorf("suggested %.200q, want %q", got, want)
	}
}

// field is the address, with what's marked in [ ].
func (r *rig) field() string {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleComboBox, "Address or search")
	if !ok {
		r.T.Fatal("no address field")
	}
	v := []rune(x.Value)
	a, b := x.SelStart, x.SelEnd
	if a == b {
		return x.Value
	}
	return string(v[:a]) + "[" + string(v[a:b]) + "]" + string(v[b:])
}

func (r *rig) is(want string) {
	r.T.Helper()
	if got := r.field(); got != want {
		r.T.Errorf("the field has %q, want %q", got, want)
	}
}

func (r *rig) press(mods ui.Modifiers, key ui.Key) { r.T.Helper(); r.Key(mods, key); r.Settle() }

// typedTo goes to an address in the tab that's shown.
func (r *rig) typedTo(text string) {
	r.T.Helper()
	r.now = r.now.Add(time.Second)
	r.key(keys.PageAddress)
	r.letters(text)
	r.press(0, ui.KeyEnter)
}

func (r *rig) did() string {
	d := r.Engine.Live()[0].Did
	return append([]string{""}, d...)[len(d)]
}

func TestSuggestions(t *testing.T) {
	r := browse(t)
	r.Engine.Titles = map[string]string{"https://github.com/": "GitHub", "https://github.com/egoist/mygo": "MyGo", "https://go.dev/doc/": "Go docs"}
	for _, u := range []string{"https://github.com/egoist/mygo", "https://go.dev/doc/", "https://github.com/"} {
		r.typedTo(u)
	}
	p := r.Engine.Live()[0]

	// It goes on as typed; Backspace takes that back, and it doesn't return.
	r.key(keys.PageAddress)
	r.letters("gi")
	r.is("gi[thub.com]")
	r.suggests("GitHub", "MyGo")
	r.letters("t")
	r.is("git[hub.com]")
	r.press(0, ui.KeyBackspace)
	r.is("git")
	r.suggests("Search the web for “git”", "GitHub", "MyGo")
	r.press(0, ui.KeyBackspace)
	r.is("gi")
	r.press(0, ui.KeyEnter)
	if d := r.did(); d != "load https://www.google.com/search?q=gi" {
		t.Errorf("Enter after Backspace did %q", d)
	}

	// Enter takes what the field shows, to where the page really is.
	r.typedTo("gi")
	if d := r.did(); d != "load https://github.com/" {
		t.Errorf("Enter did %q", d)
	}
	if !p.State.Loading && r.field() != "https://github.com/" {
		t.Errorf("then the field has %q", r.field())
	}
	r.suggests()

	// The arrows, by title too.
	r.key(keys.PageAddress)
	r.letters("mygo")
	r.suggests("Search the web for “mygo”", "MyGo")
	r.press(0, ui.KeyDown)
	r.press(0, ui.KeyEnter)
	if d := r.did(); d != "load https://github.com/egoist/mygo" {
		t.Errorf("Down and Enter did %q", d)
	}

	// Tab takes a row to go on typing.
	r.key(keys.PageAddress)
	r.letters("gi")
	r.press(0, ui.KeyTab)
	r.is("github.com")
	r.suggests()
	if !r.Focused("Address or search") {
		t.Fatal("Tab left the field")
	}
	r.letters("/eg")
	r.is("github.com/eg[oist/mygo]")
	r.press(0, ui.KeyEnter)
	if d := r.did(); d != "load https://github.com/egoist/mygo" {
		t.Errorf("Enter did %q", d)
	}

	// Esc: the list and what nobody typed, then the page's address, then the page.
	r.key(keys.PageAddress)
	r.letters("go.")
	r.is("go.[dev]")
	r.press(0, ui.KeyEscape)
	r.is("go.")
	r.suggests()
	r.press(0, ui.KeyEscape)
	r.is("[https://github.com/egoist/mygo]")
	n := p.Focuses
	r.press(0, ui.KeyEscape)
	if p.Focuses != n+1 {
		t.Error("Esc didn't go to the page")
	}

	// The pointer.
	r.key(keys.PageAddress)
	r.letters("doc")
	r.suggests("Search the web for “doc”", "Go docs")
	r.ClickAt(r.list()[1].Bounds.Center())
	r.Settle()
	if d := r.did(); d != "load https://go.dev/doc/" {
		t.Errorf("a click did %q", d)
	}
	r.suggests()

	// Down in a field where nothing was typed: the pages of most use.
	r.key(keys.PageAddress)
	r.suggests()
	r.press(0, ui.KeyDown)
	if l := r.list(); len(l) < 3 || !strings.HasPrefix(l[0].Name, "GitHub") && !strings.HasPrefix(l[0].Name, "MyGo") {
		t.Errorf("Down lists %d", len(l))
	}
	r.press(0, ui.KeyEscape)

	// Leaving the field closes it.
	r.letters("gi")
	r.ClickAt(ui.Point{X: 500, Y: 400})
	r.Settle()
	r.suggests()
	r.is("https://go.dev/doc/")
}

// What isn't in the history does as without one.
func TestNoSuggestions(t *testing.T) {
	r := browse(t)
	r.typedTo("https://github.com/")
	for typed, want := range map[string]string{"two words": "https://www.google.com/search?q=two+words", "example.org": "https://example.org", "localhost:3000": "http://localhost:3000"} {
		r.key(keys.PageAddress)
		r.letters(typed)
		r.is(typed)
		r.suggests()
		r.press(0, ui.KeyEnter)
		if d := r.did(); d != "load "+want {
			t.Errorf("%q did %q", typed, d)
		}
	}
}

func TestSearchWithSuggestions(t *testing.T) {
	r := browse(t)
	r.typedTo("https://go.dev/")
	// A word that starts an address, and goes on as a search.
	r.key(keys.PageAddress)
	r.letters("go")
	r.is("go[.dev]")
	r.letters(" ")
	r.is("go ")
	r.letters("generics")
	r.is("go generics")
	r.press(0, ui.KeyEnter)
	if d := r.did(); d != "load https://www.google.com/search?q=go+generics" {
		t.Errorf("it did %q", d)
	}
	// In the middle of a text nothing is added, nor to what's pasted.
	r.key(keys.PageAddress)
	r.letters("xo")
	r.press(0, ui.KeyLeft)
	r.press(0, ui.KeyBackspace)
	r.letters("g")
	r.is("go")
	r.key(keys.PageAddress)
	r.SetClipboard("go")
	mod := ui.Cmd
	if runtime.GOOS != "darwin" {
		mod = ui.Ctrl
	}
	r.press(mod, ui.KeyV)
	r.is("go")
	// An input method composes by itself.
	r.key(keys.PageAddress)
	r.Compose("go", 2)
	r.Settle()
	if v := r.field(); strings.Contains(v, ".dev") {
		t.Errorf("composing, the field has %q", v)
	}
}

func TestForget(t *testing.T) {
	dir := t.TempDir()
	r := browse(t, uitest.Options{StateDir: dir})
	r.Engine.Titles = map[string]string{"https://a.test/one": "One", "https://a.test/two": "Two"}
	r.typedTo("https://a.test/one")
	r.typedTo("https://a.test/two")
	r.key(keys.PageAddress)
	r.letters("a.test")
	r.suggests("a.test", "Two", "One")
	if err := r.Tester.Click("Forget Two, a.test/two"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.suggests("a.test", "One")
	if d := r.did(); d != "load https://a.test/two" || !r.Focused("Address or search") {
		t.Errorf("a click on the cross did %q", d)
	}
	r.press(0, ui.KeyDown)
	r.press(ui.Shift, ui.KeyDelete)
	r.suggests()
	r.is("a.test")
	r.press(0, ui.KeyEscape)

	// All of it, with the file.
	file := filepath.Join(dir, "browser", "history.json")
	r.typedTo("https://a.test/one")
	r.Pass(time.Minute)
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "a.test/one") || strings.Contains(string(b), "a.test/two") {
		t.Errorf("the file has %s", b)
	}
	answer := 1
	r.Sys.Answer = func(q native.Question) int { return answer }
	clear := func() {
		r.Click("More")
		if err := r.ChooseMenuItem("Clear the history…"); err != nil {
			t.Fatal(err)
		}
		r.Settle()
		r.Pass(time.Minute)
	}
	clear()
	if _, err := os.Stat(file); err != nil {
		t.Errorf("cancelled: %v", err)
	}
	answer = 0
	clear()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("cleared: %v", err)
	}
	r.key(keys.PageAddress)
	r.letters("a.te")
	r.suggests()
}

// What's in the history, and what isn't.
func TestWhatIsKept(t *testing.T) {
	dir := t.TempDir()
	r := browse(t, uitest.Options{StateDir: dir})
	kept := func() map[string]int {
		r.Settle()
		r.Pass(time.Minute)
		var v struct{ Pages []browser.Been }
		b, _ := os.ReadFile(filepath.Join(dir, "browser", "history.json"))
		_ = json.Unmarshal(b, &v)
		out := map[string]int{}
		for _, x := range v.Pages {
			out[x.URL] = x.Visits
		}
		return out
	}
	check := func(what string, want map[string]int) {
		t.Helper()
		if got := kept(); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: kept %v, want %v", what, got, want)
		}
	}
	want := map[string]int{}
	r.Engine.Slow = true
	p := r.visit("https://a.test/")
	check("on its way", want)
	p.Set(func(s *app.PageState) { s.URL = "https://b.test/" })
	p.Loaded()
	r.Settle()
	want["https://b.test/"] = 1
	check("a redirect", want)
	p.Set(func(s *app.PageState) { s.Title = "(1) b" })
	p.Set(func(s *app.PageState) { s.Loading = true })
	p.Set(func(s *app.PageState) { s.Loading = false }) // a frame of it, or the page again
	check("again", want)
	p.Set(func(s *app.PageState) { s.URL = "https://b.test/@1,2" })
	check("a map that's dragged", want)
	p.Set(func(s *app.PageState) { s.URL = "https://b.test/watch" })
	p.Set(func(s *app.PageState) { s.Title = "A film" })
	want["https://b.test/watch"] = 1
	check("an app of one page", want)
	for _, bad := range []string{"https://me:pw@c.test/", "https://c.test/" + strings.Repeat("x", 3000), "data:text/html,x"} {
		p.Set(func(s *app.PageState) { *s = app.PageState{URL: bad, Title: "bad", Loading: true} })
		p.Set(func(s *app.PageState) { s.Loading = false })
	}
	check("what isn't an address to keep", want)
	p.Set(func(s *app.PageState) { *s = app.PageState{URL: "https://d.test/", Error: "it isn't there"} })
	check("a page that failed", want)
	p.Set(func(s *app.PageState) { *s = app.PageState{URL: "https://file.test/x.zip", Loading: true} })
	p.Set(func(s *app.PageState) { s.Loading = false })
	check("a download", want)
	p = r.visit("https://d.test/")
	p.Loaded()
	want["https://d.test/"] = 1
	r.key(keys.PageAddress)
	r.letters("https://file.test/y.zip")
	r.press(0, ui.KeyEnter)
	p.Set(func(s *app.PageState) { s.URL, s.Title, s.Loading = "https://d.test/", "Page https://d.test/", true })
	p.Loaded()
	check("a page that's left for a download and stays", want)

	// The agent's own, though the user looks at it.
	r.Engine.Slow = false
	if a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://agents.test/"}); a.Error != "" {
		t.Fatal(a.Error)
	}
	r.clickRow("Page https://agents.test/, the agent's")
	check("the agent's", want)

	// Another agent's browser has the same one; after a start too, and a tab
	// that's loaded again wasn't visited again.
	r.App.ShowAgent("api")
	r.show("api")
	r.visit("https://e.test/")
	want["https://e.test/"] = 1
	check("another agent's", want)
	r.App.Quitting(false)
	r = browse(t, uitest.Options{StateDir: dir})
	check("after a start", want)
	r.key(keys.PageAddress)
	r.letters("e.te")
	r.suggests("Page https://e.test/")
	r.press(0, ui.KeyEnter)
	r.App.Quitting(false) // a moment later
	r = browse(t, uitest.Options{StateDir: dir})
	want["https://e.test/"] = 2
	check("just before quitting", want)
}

// The list opens under a pointer that rests there: Enter still takes the
// first row.
func TestRestingPointer(t *testing.T) {
	r := browse(t)
	r.typedTo("https://a.test/one")
	r.typedTo("https://a.test/two")
	x, _ := r.AccessByRole(ui.RoleComboBox, "Address or search")
	r.MoveTo(ui.Point{X: x.Bounds.X + 40, Y: x.Bounds.Y + x.Bounds.H + 60})
	r.key(keys.PageAddress)
	r.letters("a.t")
	r.press(0, ui.KeyEnter)
	if d := r.did(); d != "load https://a.test/" {
		t.Errorf("Enter did %q", d)
	}
}

// Deleting agentyard's data has the folder's parent gone, and what the app
// writes as it quits doesn't bring it back.
func TestFilesStayDeleted(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	v := been("https://a.com/", "A", 1, 0, false)
	if err := browser.FilesIn(filepath.Join(home, "browser")).Keep(1, &v); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(home); err == nil {
		t.Error("the write made the home again")
	}
}
