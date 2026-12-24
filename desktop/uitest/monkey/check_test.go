package monkey

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// view is what's on screen, with what a person would call each element.
type view struct {
	boxes  []ui.TestBox
	layers []ui.TestLayer
	names  []string // by the place in boxes
}

func look(t *ui.Tester) view {
	b, l := t.Boxes()
	v := view{b, l, make([]string, len(b))}
	for i := range b {
		v.names[i] = b[i].Name
	}
	for i, x := range b {
		if x.Text == "" {
			continue
		}
		for p := i; p >= 0; p = b[p].Parent {
			if b[p].Name == "" && len(v.names[p]) < 80 {
				v.names[p] = strings.TrimSpace(v.names[p] + " " + clip(x.Text))
			}
		}
	}
	return v
}

func clip(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return s
}

func (v view) name(i int) string { return clip(v.names[i]) }

// where names an element and what it's in, for a failure's message.
func (v view) where(i int) string {
	var out []string
	last := ""
	for ; i >= 0 && len(out) < 4; i = v.boxes[i].Parent {
		if n := v.name(i); n != "" && n != last {
			out, last = append(out, fmt.Sprintf("%q", n)), n
		}
	}
	return strings.Join(out, " in ")
}

// under says whether i is in j.
func (v view) under(i, j int) bool {
	for ; i >= 0; i = v.boxes[i].Parent {
		if i == j {
			return true
		}
	}
	return false
}

// modal is the topmost layer that blocks the others, from 1, or 0.
func (v view) modal() int {
	for i := len(v.layers) - 1; i >= 0; i-- {
		if v.layers[i].Modal {
			return i + 1
		}
	}
	return 0
}

func (v view) modals() (n int) {
	for _, l := range v.layers {
		if l.Modal {
			n++
		}
	}
	return n
}

func takes(b ui.TestBox) bool { return b.Clicks || b.Field || b.Focusable }

// tip says whether the element or one around it shows its whole text as a
// tooltip.
func (v view) tip(i int) bool {
	for ; i >= 0; i = v.boxes[i].Parent {
		if v.boxes[i].Tip != "" {
			return true
		}
	}
	return false
}

// problems are what's wrong with how it looks: outside the window, cut off,
// or over something else. Look once nothing moves any more.
func (v view) problems() []string {
	var out []string
	say := func(what string, i int) {
		b := v.boxes[i]
		out = append(out, fmt.Sprintf("%s: %s at %.0f,%.0f %.0f×%.0f, shown %.0f×%.0f", what, v.where(i), b.Rect.X, b.Rect.Y, b.Rect.W, b.Rect.H, b.Shown.W, b.Shown.H))
	}
	var solid []int // what shows on its own: texts, and what takes a click or a key
	for i, b := range v.boxes {
		leaf := strings.TrimSpace(b.Text) != "" || takes(b) && !b.Scrolls && v.names[i] != ""
		if !leaf || b.Rect.W <= 0 || b.Rect.H <= 0 {
			continue
		}
		if b.Text != "" && b.Cut && !v.tip(i) {
			say("text cut without an ellipsis", i)
		} else if (b.LostX > 1.5 || b.LostY > 1.5) && !v.lostAround(i) {
			say("cut off", i)
		}
		if b.Shown.W > 1 && b.Shown.H > 1 {
			solid = append(solid, i)
		}
	}
	for n, i := range solid {
		for _, j := range solid[n+1:] {
			x, y := v.boxes[i], v.boxes[j]
			if x.Layer != y.Layer || v.under(i, j) || v.under(j, i) {
				continue
			}
			if both := x.Shown.Intersect(y.Shown); both.W > 2.5 && both.H > 2.5 && !v.stacked(i, j) {
				say("over "+v.where(i), j)
			}
		}
	}
	return out
}

// lostAround says that what's around an element is cut off already, which is
// told once.
func (v view) lostAround(i int) bool {
	for p := v.boxes[i].Parent; p >= 0; p = v.boxes[p].Parent {
		if b := v.boxes[p]; takes(b) && !b.Scrolls && v.names[p] != "" && (b.LostX > 1.5 || b.LostY > 1.5) {
			return true
		}
	}
	return false
}

// stacked says that two elements are meant to be over each other: laid out
// so (a ZStack's).
func (v view) stacked(i, j int) bool {
	in := map[int]bool{}
	for p := i; p >= 0; p = v.boxes[p].Parent {
		in[p] = true
	}
	for p := j; p >= 0; p = v.boxes[p].Parent {
		if in[p] {
			return v.boxes[p].Stack
		}
	}
	return false
}

// focus says what's wrong with where the keyboard is.
func (v view) focus() string {
	at := -1
	for i, b := range v.boxes {
		if b.Focused {
			at = i
		}
	}
	m := v.modal()
	switch {
	case at < 0:
		return ""
	case m > 0 && v.boxes[at].Layer < m:
		return "the keyboard is under a dialog, on " + v.where(at)
	case v.boxes[at].Disabled:
		return "the keyboard is on something disabled, " + v.where(at)
	}
	return ""
}
