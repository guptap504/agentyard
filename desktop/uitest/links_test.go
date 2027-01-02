package uitest

import (
	"cmp"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/internal/wire"
)

// did is what the system was asked to do with links since the last call.
func (r *Rig) did() func() string {
	a, b, c, d := 0, 0, 0, 0
	return func() string {
		r.Settle()
		var out []string
		for _, q := range r.Sys.Asked()[d:] {
			out = append(out, "ask "+q.Detail)
		}
		for _, x := range r.Sys.Opened()[a:] {
			out = append(out, "link "+x)
		}
		for _, x := range r.Sys.OpenedPaths()[b:] {
			out = append(out, "open "+filepath.Base(x))
		}
		for _, x := range r.Sys.Revealed()[c:] {
			out = append(out, "show "+filepath.Base(x))
		}
		a, b, c, d = len(r.Sys.Opened()), len(r.Sys.OpenedPaths()), len(r.Sys.Revealed()), len(r.Sys.Asked())
		return strings.Join(out, ", ")
	}
}

// A click in a terminal opens a file, a link or the editor, or a word says why
// not: nothing is silent.
func TestFollowFromATerminal(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pic, tool := filepath.Join(dir, "a picture.png"), filepath.Join(dir, "run.command")
	for _, f := range []string{pic, tool} {
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := coretest.Sample()
	m.Tabs["docs"] = wire.TabState{Agent: "docs", Running: true, Isolation: "vm"}
	m.Files["web"]["src/links.ts"] = "one\ntwo\nthree\n"
	r := New(t, Options{Mesh: m, StateDir: t.TempDir()})
	did := r.did()
	yes := false
	r.Sys.Answer = func(q native.Question) int {
		if yes {
			return 0
		}
		return q.Cancel
	}
	for _, c := range []struct {
		agent string
		link  core.Link
		want  string // what the system did
		says  string
	}{
		{"web", core.Link{Text: pic}, "open a picture.png", ""},
		{"web", core.Link{Text: dir}, "open " + filepath.Base(dir), ""},
		{"web", core.Link{Text: pic + "x", Or: []string{dir + "/no", pic}}, "open a picture.png", ""},
		{"web", core.Link{Text: tool}, map[bool]string{true: "show run.command", false: "open run.command"}[runtime.GOOS == "darwin"], map[bool]string{true: "run.command could run something"}[runtime.GOOS == "darwin"]},
		{"web", core.Link{Text: dir + "/gone.png", Or: []string{dir + "/too"}}, "", "That isn't there"},
		{"web", core.Link{Text: "https://example.com/a"}, "link https://example.com/a", ""},
		{"web", core.Link{Text: "localhost:5173/x"}, "link http://localhost:5173/x", ""},
		{"web", core.Link{Text: "mailto:ann@example.com"}, "link mailto:ann@example.com", ""},
		{"web", core.Link{Text: "javascript:alert(1)"}, "", "That isn't a link that opens"},
		{"web", core.Link{Text: "zoommtg://x/y"}, "ask zoommtg://x/y", ""},
		// The same path in a VM is another file.
		{"docs", core.Link{Text: pic}, "", "That's in docs's VM"},
	} {
		r.Go(c.agent)
		r.Showing().Options.OnLink(c.link)
		if got := did(); got != c.want && !(runtime.GOOS == "linux" && c.link.Text == tool) {
			t.Errorf("%s: %s: %s, want %s", c.agent, c.link.Text, got, c.want)
		}
		if c.says != "" {
			r.Has(c.says)
		}
		r.App.CloseToast("hint")
		r.Settle()
	}
	yes = true
	r.Go("web")
	r.Showing().Options.OnLink(core.Link{Text: "zoommtg://x/y"})
	if got := did(); got != "ask zoommtg://x/y, link zoommtg://x/y" {
		t.Errorf("after a yes: %s", got)
	}
	// Text of the project, at its line.
	r.Showing().Options.OnLink(core.Link{Text: "src/links.ts:2:1", Dir: "/workspace"})
	if got := did(); got != "" || r.App.PeekTabs("web").Pane != app.Editor {
		t.Errorf("text of the project: %s, pane %v", got, r.App.PeekTabs("web").Pane)
	}
	r.Has("Ln 2, Col 1")
	r.Shots("links-editor")
}

// A right click offers every way to open what it's on.
func TestLinkMenus(t *testing.T) {
	r := New(t, Options{})
	did := r.did()
	menu := func(agent string, l core.Link) (out []string) {
		x := r.App.NewTerminal(agent, "w")
		defer x.Close()
		for _, i := range x.Terminal.(*Term).Options.Menu(l) {
			if i.Text == "Find…" {
				break
			}
			if i.Text != "" {
				out = append(out, i.Text)
			}
		}
		return out
	}
	const inApp, inEditor, inFolder, copyPath = "Open in its default app", "Open in the editor", "Show in its folder", "Copy the path"
	for _, c := range []struct {
		agent, text string
		want        []string
	}{
		{"web", "", nil},
		{"web", "#part", nil},
		{"web", "https://example.com", []string{"Open in your browser", app.BrowseLabel, "Copy the link"}},
		{"web", "localhost:5173", []string{"Open in your browser", app.BrowseLabel, "Copy the link"}},
		{"web", "mailto:a@example.com", []string{"Open the link", "Copy the link"}},
		{"web", "src/App.tsx:3", []string{inApp, inEditor, inFolder, copyPath}},
		{"web", "docs/logo.png", []string{inApp, inFolder, copyPath}},
		{"web", "/private/tmp/a.png", []string{inApp, inFolder, copyPath}},
		{"infra@devbox", "src/a.go", []string{inApp, inEditor, copyPath}},
		{"infra@devbox", "/var/log/x.log", []string{inApp, copyPath}},
	} {
		if got := menu(c.agent, core.Link{Text: c.text}); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q: %q, want %q", c.agent, c.text, got, c.want)
		}
	}
	pick := func(text, item string) {
		r.Go("web")
		for _, i := range r.Showing().Options.Menu(core.Link{Text: text}) {
			if i.Text == item {
				i.Run()
			}
		}
	}
	f := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for item, want := range map[string]string{inApp: "open a.txt", inFolder: "show a.txt"} {
		if pick(f, item); did() != want {
			t.Errorf("%s: want %s", item, want)
		}
	}
	pick("src/App.tsx:3", copyPath)
	r.Settle()
	if got := r.Clipboard(); got != "src/App.tsx:3" {
		t.Errorf("copied %q", cmp.Or(got, "nothing"))
	}
	pick("src/App.tsx:3", inEditor)
	r.Settle()
	if r.App.PeekTabs("web").Pane != app.Editor {
		t.Error("the editor isn't on screen")
	}
}

// A sign-in on another machine has that one's paths.
func TestFollowFromASignIn(t *testing.T) {
	r := New(t, Options{})
	did := r.did()
	f := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"": "open a.txt", "devbox": ""} {
		x := r.App.SignInTerminal(core.SignInRun{Host: host, Window: "w"})
		o := x.Terminal.(*Term).Options
		o.OnLink(core.Link{Text: f})
		if got := did(); got != want {
			t.Errorf("on %q: %s", host, got)
		}
		if host != "" {
			r.Has("That's on devbox")
		}
		o.OnLink(core.Link{Text: "https://example.com/login"})
		if got := did(); got != "link https://example.com/login" {
			t.Errorf("on %q: %s", host, got)
		}
		x.Close()
	}
}
