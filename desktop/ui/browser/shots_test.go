package browser_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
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
		"https://news.example.com/": "The news", "https://music.example.com/": "Radio",
	}
	r.Click("Install")
	r.Shots("2-start")
	for i, u := range []string{"https://go.dev/doc/", "https://pkg.go.dev/net/http", "https://example.com/a/very/long", "https://news.example.com/", "https://music.example.com/", "http://localhost:5173/"} {
		p := r.visit(u)
		if i != 3 {
			p.Options.OnIcon(dot([]color.RGBA{{0, 173, 216, 255}, {0, 173, 216, 255}, {220, 60, 60, 255}, {}, {120, 70, 220, 255}, {60, 180, 90, 255}}[i]))
		}
		if i == 4 {
			p.Set(func(s *app.PageState) { s.Audible = true })
		}
	}
	r.Settle()
	r.Shots("3-tabs")
}
