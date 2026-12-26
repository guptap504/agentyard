package changes_test

import (
	"image"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// inkBottom is how far down the page what a file's change shows goes: the
// lowest row of the side of before, right of the list of files, that isn't
// all of one colour.
func inkBottom(r *uitest.Rig) int {
	r.T.Helper()
	head, ok := r.Find("HEAD")
	if !ok {
		r.T.Fatal("no change on screen")
	}
	img := r.Image()
	b := image.Rect(int(head.X)+8, int(head.Y)+12, int(head.X)+300, 540).Intersect(img.Bounds())
	for y := b.Max.Y - 1; y >= b.Min.Y; y-- {
		for x := b.Min.X + 1; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) != img.RGBAAt(b.Min.X, y) {
				return y - b.Min.Y
			}
		}
	}
	return 0
}

// The keys of the text's size change what a change shows too, in the one on
// screen and in the next one shown.
func TestTextSizeInAChange(t *testing.T) {
	r := open(t)
	r.Click("src/App.tsx, modified")
	r.Settle()
	usual := inkBottom(r)
	if usual < 20 {
		t.Fatalf("the change ends %d px down", usual)
	}
	for range 4 {
		r.Press(keys.TextLarger)
	}
	larger := inkBottom(r)
	t.Logf("the change ends %d px down, and %d px larger", usual, larger)
	if r.App.TermSize.Peek() != app.TermSize+4 || float32(larger) < float32(usual)*1.15 {
		t.Errorf("at %v the change ends %d px down; it ended %d px down", r.App.TermSize.Peek(), larger, usual)
	}
	r.Shots("changes-larger")
	// A change shown now has the size too.
	r.Click("src/login/Login.tsx, added")
	r.Settle()
	r.Click("src/App.tsx, modified")
	r.Settle()
	if got := inkBottom(r); got != larger {
		t.Errorf("shown again, the change ends %d px down; it ended %d px down", got, larger)
	}
	r.Press(keys.TextUsual)
	if got := inkBottom(r); got != usual {
		t.Errorf("at the usual size again the change ends %d px down; it ended %d px down", got, usual)
	}
}
