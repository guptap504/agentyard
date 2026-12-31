package results_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/results"
)

func open(t *testing.T, o ...uitest.Options) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, o...)
	r.Press(keys.ViewResults)
	r.Settle()
	return r
}

func fresh(r *uitest.Rig) int { return ui.Untrack(r.App.NewResults) }

func one(kind, name string, b []byte) *coretest.Mesh {
	m := coretest.Sample()
	m.Results = []results.Result{{ID: "r-9", Agent: "web", Title: "The one", Versions: []results.Version{{N: 1, At: time.Now(), Kind: results.Kind(kind), Files: []results.File{{Name: name, Size: int64(len(b))}}}}}}
	m.ResultFiles = map[string][]byte{"r-9/1/0": b}
	return m
}

func TestResults(t *testing.T) {
	r := uitest.New(t)
	r.Until("the count", func() bool { return fresh(r) == 2 })
	r.Press(keys.ViewResults)
	r.Until("the newest one", func() bool { return r.HasText("Login form: three layouts compared") })
	r.Has("Sign-ups by week", "Cost of the cluster", "Old trace", "With the numbers from the second test", "Version 2 (newest)")
	// What's on screen has been seen, and no other.
	r.Called("SeeResult r-4 2")
	r.Until("one new left", func() bool { return fresh(r) == 1 })
	r.Shots("results")

	r.Click("Sign-ups by week")
	r.Settle()
	r.Has("sign-ups", "2026-51", "5,0%", "2 rows")
	r.Shots("results-table")

	r.Click("Old trace")
	r.Settle()
	r.Has("This kind of file doesn't show here", "gone isn't here any more")
	r.Shots("results-other")

	r.Click("Cost of the cluster, new")
	r.Settle()
	if len(r.Webs) != 1 {
		t.Fatalf("%d pages", len(r.Webs))
	}
	r.Until("none new", func() bool { return fresh(r) == 0 })
	r.Click("Old trace")
	r.Settle()
	if !r.Webs[0].Closed {
		t.Error("the page is still open")
	}
}

func TestAnOlderVersion(t *testing.T) {
	r := open(t)
	r.Click("Version")
	r.Click("Version 1")
	r.Settle()
	r.Has("A first look at them.")
	r.Hasnt("With the numbers from the second test")
	r.Fill("Ask web to change it", "  Use this one's intro again  ")
	r.Click("Send")
	r.Settle()
	r.Called("AskOfResult r-4 1 Use this one's intro again")
	r.Has("Sent to web")
}

func TestAskingFailsAndKeepsTheText(t *testing.T) {
	r := open(t)
	r.Daemon.Fail("AskOfResult", errors.New("web is stopped"))
	r.Fill("Ask web to change it", "Shorter")
	r.Click("Send")
	r.Settle()
	r.Has("web is stopped")
	if !r.HasText("Shorter") {
		t.Error("the text is gone")
	}
}

func TestDelete(t *testing.T) {
	r := open(t)
	r.Sys.Answer = func(q native.Question) int { return q.Cancel }
	r.Click("Delete this result")
	r.Settle()
	if q := r.Sys.Asked(); len(q) != 1 || !strings.Contains(q[0].Detail, "All 2 versions of agentyard's copy go, for good.") || !r.HasText("Login form: three layouts compared") {
		t.Fatalf("asked %v", q)
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Click("Delete this result")
	r.Settle()
	r.Called("DeleteResult r-4")
	r.Until("the next one", func() bool { return !r.HasText("Login form: three layouts compared") })
	r.Has("Sign-ups by week")
}

func TestSearch(t *testing.T) {
	r := open(t)
	r.Fill("Search results", "devbox cost")
	r.Settle()
	r.Has("Cost of the cluster")
	r.Hasnt("Sign-ups by week")
	r.Fill("Search results", "no such thing")
	r.Settle()
	r.Has("Nothing matches.")
}

// The agent's own tab opens as it publishes, without taking the screen.
func TestTheTab(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	r.Daemon.Push(progress.Event{Agent: "web", Op: progress.OpResult, Step: progress.StepResult, Status: progress.OK, Detail: map[string]any{"id": "r-4", "version": 2}})
	r.Until("the tab", func() bool {
		return slices.ContainsFunc(r.App.PeekTabs("web").Tabs(), func(x app.Tab) bool { return x.Pane == app.Works })
	})
	if v := r.App.View.Peek(); v.Agent != "api" {
		t.Fatalf("the screen went to %v", v)
	}
	r.App.ShowPane("web", app.Works)
	r.Go("web")
	r.Settle()
	r.Has("Login form: three layouts compared", "Sign-ups by week")
	r.Hasnt("Cost of the cluster", "Old trace")
	r.Shots("results-tab")
	r.App.ShowPane("api", app.Works)
	r.Go("api")
	r.Settle()
	r.Has("No results yet")
	r.Shots("results-empty")
}

// A machine that can't be reached takes nothing else along.
func TestMissing(t *testing.T) {
	m := coretest.Sample()
	m.NoResults = map[string]string{"devbox": "it's offline"}
	r := open(t, uitest.Options{Mesh: m})
	r.Has("Those on devbox are missing: it's offline", "Sign-ups by week")
	r.Daemon.Fail("Results", errors.New("the daemon isn't running"))
	r.Click("Try again")
	r.Settle()
	r.Has("The results couldn't be read: the daemon isn't running")
}

func TestSave(t *testing.T) {
	r := open(t)
	to := filepath.Join(t.TempDir(), "copy.zip")
	r.Sys.Save = to
	r.Click("Save a copy")
	r.Until("the copy", func() bool { _, err := os.Stat(to); return err == nil && r.HasText("Saved copy.zip") })
	z, err := zip.OpenReader(to)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) != 2 || z.File[0].Name != "index.md" || z.File[1].Name != "chart.png" {
		t.Errorf("%d files in it", len(z.File))
	}
}

// A page has its own files, and nothing else of the version or the machine.
func TestPage(t *testing.T) {
	r := open(t)
	r.Click("Cost of the cluster, new")
	r.Settle()
	o := r.Webs[0].Options
	if o.Page != "index.html" || !o.Within || !strings.Contains(o.Policy, "default-src 'none'") || strings.Contains(o.Policy, "http") {
		t.Errorf("%q %v %q", o.Page, o.Within, o.Policy)
	}
	f, err := o.Files.Open("app.js")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != "let cost = 1" {
		t.Errorf("%q", b)
	}
	for _, name := range []string{"", ".", "../r-4/index.md", "/etc/passwd", "chart.png"} {
		if _, err := o.Files.Open(name); err == nil {
			t.Errorf("%q opened", name)
		}
	}
	w := httptest.NewRecorder()
	if o.Handle.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/anything", nil)); w.Code != http.StatusNotFound {
		t.Error("the page can ask the app something")
	}
	o.OnGone("it ran out of memory")
	r.Settle()
	r.Has("The page stopped", "it ran out of memory")
	r.Click("Open it again")
	r.Settle()
	if len(r.Webs) != 2 || !r.Webs[0].Closed {
		t.Error("it didn't open again")
	}
}

// Agents write these; none may break the app, or show as what it isn't.
func TestHostile(t *testing.T) {
	bomb := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\xff\xff\x00\x00\xff\xff\x08\x06\x00\x00\x00") // 65535 by 65535
	for name, c := range map[string]struct {
		kind, file string
		b          []byte
		has        string
	}{
		"empty markdown":   {"markdown", "index.md", nil, "The one"},
		"network picture":  {"markdown", "index.md", []byte("before ![x](https://example.com/x.png) after\n\n![y](file:///etc/passwd) ![z](../../../etc/passwd)"), "before"},
		"not a picture":    {"image", "a.png", []byte("no"), "The picture can't be shown"},
		"huge picture":     {"image", "a.png", bomb, "The picture can't be shown"},
		"empty table":      {"table", "a.csv", nil, "The one"},
		"broken quotes":    {"table", "a.csv", []byte("a,b\n\"never closed,1\n2,3"), "The one"},
		"uneven rows":      {"table", "a.csv", []byte("a\n1,2,3\n\n4"), "2 rows"},
		"wide table":       {"table", "a.csv", []byte(strings.Repeat("x,", 5000)), "The one"},
		"binary text":      {"text", "a.txt", bytes.Repeat([]byte{0, 0xff, '\n', 0x1b}, 5000), "The one"},
		"one long line":    {"text", "a.txt", bytes.Repeat([]byte("abc "), 300_000), "The one"},
		"unknown kind":     {"hologram", "a.html", []byte("<h1>x"), "This kind of file doesn't show here"},
		"semicolons table": {"table", "a.csv", []byte("a;b\n1,5;2,5\n"), "1,5"},
	} {
		t.Run(name, func(t *testing.T) {
			r := open(t, uitest.Options{Mesh: one(c.kind, c.file, c.b)})
			r.Has(c.has)
			r.App.Show(app.View{Kind: app.Home})
			r.Settle()
		})
	}
}

// A version whose file list doesn't fit what it says, as from a newer daemon.
func TestOddVersions(t *testing.T) {
	for _, v := range [][]results.Version{
		{{N: 1, Kind: results.Markdown, Main: 7, Files: []results.File{{Name: "a.md"}}}},
		{{N: 1, Kind: results.Page, Main: -1}},
		{},
	} {
		m := coretest.Sample()
		m.Results = []results.Result{{ID: "r-9", Agent: "web", Title: "", Versions: v}}
		open(t, uitest.Options{Mesh: m})
	}
}

func TestTitlesAreCalm(t *testing.T) {
	m := one("text", "a.txt", []byte("x"))
	m.Results[0].Title = "fdp.\u202eexe"
	r := open(t, uitest.Options{Mesh: m})
	r.Hasnt("fdp.\u202eexe")
}

func TestReadFails(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Fail("ReadResult", errors.New("the machine went away"))
	r.Press(keys.ViewResults)
	r.Until("the reason", func() bool { return r.HasText("It couldn't be read") })
	r.Has("the machine went away")
	r.Daemon.Fail("ReadResult", nil)
	r.Click("Try again")
	r.Settle()
	r.Has("people finish it faster")
}
