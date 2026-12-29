package browser_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// dot is an icon of one colour.
func dot(c color.RGBA) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			if (x-16)*(x-16)+(y-16)*(y-16) < 220 {
				m.Set(x, y, c)
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// The pane as it looks (AGENTYARD_SHOTS): look at the pictures.
func TestLooks(t *testing.T) {
	r := browse(t, uitest.Options{NoBrowser: app.ErrNoEngine})
	r.Shots("1-install")
	r.Engine.Titles = map[string]string{
		"https://go.dev/doc/": "Documentation - The Go Programming Language", "https://pkg.go.dev/net/http": "http package - net/http - Go Packages",
		"https://example.com/a/very/long": "A title that is much too long for the narrow list at the right of the page", "http://localhost:5173/": "My app",
		"https://news.example.com/": "The news", "https://music.example.com/": "Radio", "http://plain.example.com/": "Not encrypted",
	}
	r.Click("Install")
	r.Shots("2-start")
	var last *uitest.Page
	for i, u := range []string{"https://go.dev/doc/", "https://pkg.go.dev/net/http", "https://example.com/a/very/long", "https://news.example.com/", "https://music.example.com/", "http://plain.example.com/", "http://localhost:5173/"} {
		p := r.visit(u)
		if i != 3 {
			p.Options.OnIcon(dot([]color.RGBA{{0, 173, 216, 255}, {0, 173, 216, 255}, {220, 60, 60, 255}, {}, {120, 70, 220, 255}, {200, 140, 20, 255}, {60, 180, 90, 255}}[i]))
		}
		if i == 4 {
			p.Set(func(s *app.PageState) { s.Audible = true })
		}
		last = p
	}
	r.Settle()
	for _, f := range []string{"Go", "Research"} {
		r.Click("New folder")
		r.Type(f)
		r.Key(0, ui.KeyEnter)
		r.Settle()
	}
	r.menu("Documentation - The Go Programming Language", "Move to folder", "Go")
	r.menu("http package - net/http - Go Packages", "Move to folder", "Go")
	r.menu("A title that is much too long for the narrow list at the right of the page", "Move to folder", "Research")
	r.clickRow("Research, folder")
	r.clickRow("My app")
	r.App.CloseToast("task:t-15")
	r.Shots("3-tabs")

	last.Options.OnDownload(app.Download{ID: 1, Name: "report-2027.pdf", Got: 2_400_000, All: 2_400_000, Done: true, Path: "/x/report-2027.pdf"})
	last.Options.OnDownload(app.Download{ID: 2, Name: "dataset.tar.gz", Got: 31_000_000, All: 120_000_000})
	last.Options.OnDownload(app.Download{ID: 3, Name: "a-name-that-is-much-too-long-for-the-list-of-downloads.zip", Got: 1, Err: "the disk is full"})
	r.key(keys.PageLarger)
	r.Click("Downloads")
	r.Shots("4-downloads")
	r.Key(0, ui.KeyEscape)
	r.key(keys.PageFind)
	r.Type("agent")
	r.Settle()
	last.Options.OnFind(app.TermFind{Query: "agent", Active: 3, Count: 12})
	last.Options.OnHover("https://example.com/where/it/goes")
	r.Settle()
	r.Advance(300 * time.Millisecond)
	r.Shots("5-find-and-link")
	r.Key(0, ui.KeyEscape)
	last.Options.OnHover("")
	last.Ask(app.PageQuestion{Kind: "login", From: "localhost:5173"})
	r.Settle()
	r.Shots("6-login")
	r.Click("Cancel")
	last.Ask(app.PageQuestion{Kind: "confirm", From: "localhost:5173", Text: "Delete the draft?\nIt can't be undone."})
	r.Settle()
	r.Click("OK")
	last.Ask(app.PageQuestion{Kind: "prompt", From: "localhost:5173", Text: "What should it be called?", First: "Draft 2"})
	r.Settle()
	r.Shots("7-question")
	r.Click("Cancel")
	r.Fill("Search tabs", "go")
	r.Shots("8-search")
	r.Fill("Search tabs", "")
	r.clickRow("Not encrypted")
	r.Engine.Live()[0].Set(func(s *app.PageState) {})
	for _, p := range r.Engine.Live() {
		if p.State.URL == "http://plain.example.com/" {
			p.Set(func(s *app.PageState) { s.Error = "plain.example.com refused the connection: nothing listens there." })
		}
	}
	r.Settle()
	r.Click("Hide the tabs")
	r.Shots("9-error-tabs-hidden")
	r.Click("Show the tabs")
	r.menu("Not encrypted", "Move to folder", "New folder…")
	r.Shots("10-folder")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	a, b := center(r.row("Radio")), r.row("Not encrypted")
	r.Tester.Press(a, 0)
	for y := a.Y; y < b.Y+b.H*0.9; y += 4 {
		r.MoveTo(ui.Point{X: a.X, Y: y})
	}
	r.Settle()
	r.Shots("11-drag")
	r.Release(ui.Point{X: a.X, Y: b.Y + b.H*0.9})
	r.key(keys.PageAddress)
	r.letters("g")
	r.Shots("13-suggestions")
	r.letters("o p")
	r.Shots("14-suggestions-of-a-search")
	r.Key(0, ui.KeyEscape)
	r.Key(0, ui.KeyEscape)
	r.Resize(760, 460)
	r.Settle()
	r.Shots("12-smallest-window")
}
