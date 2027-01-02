package canvas_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/canvas"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
)

// built skips a test that needs the page (`make canvas`).
func built(t *testing.T) {
	t.Helper()
	if _, err := fs.Stat(canvas.Files(), "canvas.html"); err != nil {
		t.Skip("the canvas's page isn't built: make canvas")
	}
}

// open is web's canvas on screen, and its page.
func open(t *testing.T, o ...uitest.Options) (*uitest.Rig, *uitest.Web) {
	t.Helper()
	built(t)
	r := uitest.New(t, o...)
	r.Go("web")
	r.App.ShowPane("web", app.Canvas)
	r.Settle()
	if len(r.Webs) != 1 {
		t.Fatalf("%d pages, want 1", len(r.Webs))
	}
	return r, r.Webs[0]
}

func count(w *uitest.Web, name string) (n int) {
	for _, m := range w.Sent {
		if m.Name == name {
			n++
		}
	}
	return n
}

func TestPageIsMadeAndFreedWithItsTab(t *testing.T) {
	r, w := open(t)
	if w.Focuses == 0 {
		t.Error("the canvas didn't get the keyboard")
	}
	// Another tab, another agent: it stays.
	r.Go("api")
	r.Go("web")
	if w.Closed || len(r.Webs) != 1 {
		t.Fatalf("closed %v, %d pages", w.Closed, len(r.Webs))
	}
	// Closed: it saves first, and only then goes.
	r.App.CloseTab("web", app.Tab{Pane: app.Canvas})
	r.App.Drain()
	r.Frame()
	if count(w, "flush") != 1 || w.Closed {
		t.Fatalf("sent %v, closed %v", w.Sent, w.Closed)
	}
	if code, _ := w.Post("/save", `{"elements":[],"files":{}}`); code != 200 {
		t.Errorf("a closing page's save: %d", code)
	}
	w.Post("/flushed", "null")
	w.Post("/flushed", "null") // a page may say it twice
	r.Settle()
	if !w.Closed {
		t.Error("the page is still there")
	}
}

func TestClosedPageThatHangsIsFreed(t *testing.T) {
	r, w := open(t)
	r.App.CloseTab("web", app.Tab{Pane: app.Canvas})
	r.Until("the page to go", func() bool { return w.Closed })
}

func TestLoadAndSave(t *testing.T) {
	r, w := open(t)
	code, body := w.Post("/load", "null")
	var sc struct {
		Scene   struct{ Elements []any }
		Version int64
	}
	if err := json.Unmarshal([]byte(body), &sc); err != nil || code != 200 || sc.Version != 3 {
		t.Fatalf("load: %d %s", code, body)
	}
	code, body = w.Post("/save", `{"elements":[{"id":"a"}],"files":{"f":{"id":"f"}}}`)
	if err := json.Unmarshal([]byte(body), &sc); err != nil || code != 200 || sc.Version != 4 || len(sc.Scene.Elements) != 1 {
		t.Fatalf("save: %d %s", code, body)
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		if got := string(m.Canvas["web"].Scene); !strings.Contains(got, `{"id":"a"}`) || !strings.Contains(got, `{"f":{"id":"f"}}`) {
			t.Errorf("saved %s", got)
		}
	})
	// The page can't name an agent, nor ask for anything else.
	for _, p := range []string{"/load/api", "/start", "/"} {
		if code, _ := w.Post(p, `{"agent":"api"}`); code != 404 {
			t.Errorf("POST %s: %d", p, code)
		}
	}
	if code, _ := w.Post("/save", `{"elements":"`+strings.Repeat("x", 17<<20)+`"}`); code == 200 {
		t.Error("saved 17 MB")
	}
	r.Settle()
	r.Has("The canvas: the drawing is too large to save: take out a picture")
}

func TestErrorsAndNotes(t *testing.T) {
	r, w := open(t)
	r.Daemon.Fail("CanvasLoad", errors.New("the scene file is damaged"))
	if code, body := w.Post("/load", "null"); code != 500 || !strings.Contains(body, "damaged") {
		t.Errorf("%d %s", code, body)
	}
	r.Settle()
	r.Has("The canvas: the scene file is damaged")
	r.Shots("canvas-error")
	r.Daemon.Fail("CanvasLoad", nil)
	r.Click("Try again")
	if count(w, "changed") != 1 {
		t.Errorf("sent %v", w.Sent)
	}
	r.Hasnt("The canvas: the scene file is damaged")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Canvas["web"] = control.CanvasScene{Scene: json.RawMessage(`{"elements":[]}`), Version: 9, Notes: []string{"2 web pages", "a script link"}}
	})
	w.Post("/load", "null")
	r.Settle()
	r.Has("Left out to keep the app safe: 2 web pages, a script link.")
	r.Shots("canvas-notes")

	w.Options.OnGone("crashed")
	r.Settle()
	r.Has("The canvas stopped")
	r.Shots("canvas-stopped")
	r.Click("Open it again")
	if len(r.Webs) != 2 || !w.Closed {
		t.Errorf("%d pages, the first closed: %v", len(r.Webs), w.Closed)
	}
}

// What the agent draws reaches the page, but not what the page saved itself.
func TestAgentDraws(t *testing.T) {
	r, w := open(t)
	w.Post("/load", "null")
	r.Settle()
	draw := func(agent string, detail map[string]any) {
		r.Daemon.Push(progress.Event{Agent: agent, Op: progress.OpCanvas, Detail: detail})
	}
	draw("web", map[string]any{"version": float64(3)}) // the one it has
	draw("api", map[string]any{"version": float64(8)})
	time.Sleep(300 * time.Millisecond)
	r.Settle()
	if n := count(w, "changed"); n != 0 {
		t.Fatalf("told %d times of nothing new", n)
	}
	for v := range 5 { // a burst is one change
		draw("web", map[string]any{"version": float64(4 + v)})
	}
	r.Until("the change", func() bool { return count(w, "changed") > 0 })
	draw("web", nil) // from another machine
	r.Until("the change", func() bool { return count(w, "changed") > 1 })
	time.Sleep(200 * time.Millisecond)
	r.Settle()
	if n := count(w, "changed"); n != 2 {
		t.Errorf("told %d times, want 2", n)
	}
}

func TestThemeReachesThePage(t *testing.T) {
	r, w := open(t)
	if !strings.Contains(w.Options.Script, `"theme":"light"`) {
		t.Errorf("script %s", w.Options.Script)
	}
	w.Sent = nil
	r.SetDark(true)
	r.Settle()
	r.SetDark(false)
	r.Settle()
	if len(w.Sent) != 2 || w.Sent[0] != (uitest.Sent{Name: "theme", Value: "dark"}) || w.Sent[1] != (uitest.Sent{Name: "theme", Value: "light"}) {
		t.Errorf("sent %v", w.Sent)
	}
}

func TestLinksAskFirst(t *testing.T) {
	r, w := open(t)
	r.Sys.Answer = func(native.Question) int { return 1 } // Cancel
	w.Post("/link", `{"url":"https://example.com/a?b=c"}`)
	r.Settle()
	if len(r.Sys.Asked()) != 1 || r.Sys.Asked()[0].Detail != "https://example.com/a?b=c" || len(r.Sys.Opened()) != 0 {
		t.Fatalf("asked %v, opened %v", r.Sys.Asked(), r.Sys.Opened())
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	w.Options.OnLink("https://example.com/") // a plain link in the page
	r.Settle()
	if len(r.Sys.Opened()) != 1 || r.Sys.Opened()[0] != "https://example.com/" {
		t.Errorf("opened %v", r.Sys.Opened())
	}
	// What a page can't be let do isn't asked about; a path and another app's
	// link are, once.
	r.Sys.Answer = func(native.Question) int { return 1 }
	for i, u := range []string{"javascript:alert(1)", "data:text/html,x", "", "https://example.com/" + strings.Repeat("a", 3000), "file:///etc/passwd", "zoommtg://x"} {
		w.Post("/link", `{"url":"`+u+`"}`)
		r.Settle()
		if want := 2 + max(0, i-3); len(r.Sys.Asked()) != want || len(r.Sys.Opened()) != 1 || len(r.Sys.OpenedPaths()) != 0 {
			t.Errorf("%.40q: asked %v, opened %v", u, r.Sys.Asked(), r.Sys.Opened())
		}
	}
	if got := r.Sys.Asked()[2].Detail; got != "file:///etc/passwd" {
		t.Errorf("asked about %q", got)
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	w.Post("/link", `{"url":"zoommtg://x"}`)
	r.Settle()
	if got := r.Sys.Opened(); len(r.Sys.Asked()) != 5 || len(got) != 2 || got[1] != "zoommtg://x" {
		t.Errorf("asked %v, opened %v", r.Sys.Asked(), got)
	}
}

func TestNoWebView(t *testing.T) {
	defer func(o string) { canvas.OS = o }(canvas.OS)
	for goos, want := range map[string]string{"linux": "sudo apt install libwebkitgtk-6.0-4", "windows": "winget install Microsoft.EdgeWebView2Runtime"} {
		canvas.OS = goos
		built(t)
		r := uitest.New(t, uitest.Options{NoWebView: true})
		r.Go("web")
		r.App.ShowPane("web", app.Canvas)
		r.Settle()
		r.Has("The canvas needs a web view", want)
		r.Shots("canvas-missing-" + goos)
		r.App.CloseTab("web", app.Tab{Pane: app.Canvas})
		r.Settle()
	}
}

// The build took Excalidraw's CDN and its endless frames out (page/build.mjs
// fails when it can't), and the policy lets nothing in from elsewhere.
func TestPageStaysHome(t *testing.T) {
	built(t)
	if regexp.MustCompile(`https?:|\*|'unsafe-eval'`).MatchString(canvas.Policy) {
		t.Errorf("policy %q", canvas.Policy)
	}
	fonts := 0
	err := fs.WalkDir(canvas.Files(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(p, ".woff2") {
			fonts++
		}
		if strings.HasSuffix(p, ".js") {
			b, err := fs.ReadFile(canvas.Files(), p)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), ".ASSETS_FALLBACK_URL") {
				t.Errorf("%s loads fonts from Excalidraw's CDN", p)
			}
		}
		return nil
	})
	if err != nil || fonts == 0 {
		t.Errorf("%v, %d fonts", err, fonts)
	}
}

// A closing canvas's last save has no place left to say that it failed but
// the window's corner.
func TestLastSaveFails(t *testing.T) {
	r, w := open(t)
	r.App.CloseTab("web", app.Tab{Pane: app.Canvas})
	r.Settle()
	r.Daemon.Fail("CanvasSave", errors.New("the disk is full"))
	w.Post("/save", `{"elements":[{"id":"a"}]}`)
	r.Settle()
	r.Has("Saving web's canvas failed")
	r.Has("the disk is full")
}
