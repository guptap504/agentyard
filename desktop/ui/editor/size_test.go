package editor_test

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// inkBottom is how far down a file's text goes on screen: the lowest row of
// its field that isn't all of one colour, from the field's top.
func inkBottom(r *uitest.Rig, file string) int {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleTextField, file)
	if !ok {
		r.T.Fatalf("no text of %s on screen", file)
	}
	img := r.Image()
	b := image.Rect(int(x.Bounds.X)+1, int(x.Bounds.Y)+1, int(x.Bounds.X+x.Bounds.W)-16, int(x.Bounds.Y+x.Bounds.H)-1).Intersect(img.Bounds())
	for y := b.Max.Y - 1; y >= b.Min.Y; y-- {
		for xx := b.Min.X + 1; xx < b.Max.X; xx++ {
			if img.RGBAAt(xx, y) != img.RGBAAt(b.Min.X, y) {
				return y - b.Min.Y
			}
		}
	}
	return 0
}

// The keys of the text's size change the code's too, while the editor has the
// keyboard and while a terminal has: in the files open, and in those opened
// after.
func TestTextSizeInTheEditor(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()}, "src/App.tsx")
	usual := inkBottom(r, "src/App.tsx")
	if usual < 20 {
		t.Fatalf("the text ends %d px down", usual)
	}
	if got := focusedBox(r); got != "src/App.tsx" {
		t.Fatalf("the keyboard is at %q", got)
	}
	for range 4 {
		r.Press(keys.TextLarger)
	}
	if r.App.TermSize.Peek() != app.TermSize+4 {
		t.Fatalf("the size is %v", r.App.TermSize.Peek())
	}
	larger := inkBottom(r, "src/App.tsx")
	if float32(larger) < float32(usual)*1.2 {
		t.Errorf("larger, the text ends %d px down; it ended %d px down", larger, usual)
	}
	if got := focusedBox(r); got != "src/App.tsx" {
		t.Errorf("the keyboard went to %q", got)
	}
	t.Logf("the text ends %d px down, and %d px larger", usual, larger)
	r.Shots("editor-larger")
	// A file opened now has the size too.
	show(r, "src/login/Login.tsx")
	other := inkBottom(r, "src/login/Login.tsx")
	r.Press(keys.TextUsual)
	if got := inkBottom(r, "src/login/Login.tsx"); float32(other) < float32(got)*1.2 {
		t.Errorf("a file opened at the larger size ends %d px down, and %d at the usual size", other, got)
	}
	r.Click("App.tsx")
	r.Settle()
	if got := inkBottom(r, "src/App.tsx"); got != usual {
		t.Errorf("at the usual size again the text ends %d px down; it ended %d px down", got, usual)
	}
	for range 3 {
		r.Press(keys.TextSmaller)
	}
	if got := inkBottom(r, "src/App.tsx"); float32(got) > float32(usual)*0.9 {
		t.Errorf("smaller, the text ends %d px down; it ended %d px down", got, usual)
	}
	// Nothing was typed into the file by them.
	r.Hasnt("Unsaved")
	if disk(r, "web", "src/App.tsx") == "" || r.App.PeekTabs("web").Pane != app.Editor {
		t.Error("the file or the pane went")
	}
}

func focusedBox(r *uitest.Rig) string {
	boxes, _ := r.Boxes()
	for _, b := range boxes {
		if b.Focused {
			return b.Name
		}
	}
	return ""
}
