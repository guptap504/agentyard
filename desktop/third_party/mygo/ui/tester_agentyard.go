package ui

import (
	"slices"
	"time"

	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/style"
)

// TestBox is an element as a test that tries everything in a window sees it
// (Tester.Boxes). (agentyard)
type TestBox struct {
	ID     uint32 // tells it from the others, also from those there before
	Parent int    // the one around it, by its place in the list; -1 none
	Layer  int    // 0 the window's own view, then the dialogs and popups
	Role   AccessRole
	// Name is its label, Text what it shows itself, Value what a text field
	// holds, Tip its tooltip.
	Name, Text, Value, Tip string
	// Rect is its box in the window, Shown what the clips and scrolls around
	// it leave of that.
	Rect, Shown Rect
	// Lost is how much of it, across and down, a clip hides with nothing to
	// scroll it into view.
	LostX, LostY float32
	// Ellipsis: its text is cut, and says so. Cut: it is cut and doesn't.
	Ellipsis, Cut bool
	Clicks        bool // takes clicks
	Focusable     bool
	Focused       bool
	Field         bool // takes text
	Disabled      bool
	Menu          bool // a right click opens a menu of its own
	Pointer       bool // follows presses itself: a drag, a slider
	Absolute      bool // out of its parent's flow
	Stack         bool // lays its children over each other
	Sticky        bool // stays in view while what's around it scrolls under it
	Scrolls       bool
	// ScrollX and ScrollY are where it is scrolled to, MaxX and MaxY how far
	// it goes.
	ScrollX, ScrollY, MaxX, MaxY float32
}

// TestLayer is a dialog, popup, tooltip or toast over the window, the last on
// top. (agentyard)
type TestLayer struct {
	Modal, Escape, Outside bool // blocks what's under it; Escape, a press outside closes it
	Box                    int  // its root's place in Boxes, -1 while it's empty
}

// Boxes returns the elements the window shows, in paint order but for
// z-indexes, and the layers over the window. (agentyard)
func (t *Tester) Boxes() ([]TestBox, []TestLayer) {
	e := t.e
	window := Rect{0, 0, e.width, e.height}
	var out []TestBox
	var walk func(id nodeID, parent, layer int, clip, hard Rect, off bool)
	walk = func(id nodeID, parent, layer int, clip, hard Rect, off bool) {
		n := e.n(id)
		if n.flags&(flagHidden|flagExiting|flagRemoved) != 0 || !n.laid && n.kind != kindGroup {
			return
		}
		if n.kind == kindGroup {
			for c := n.first; c != 0; c = e.n(c).next {
				walk(c, parent, layer, clip, hard, off)
			}
			return
		}
		st, x := e.style(id), e.ext[id]
		if st.Invisible {
			return
		}
		r := e.shownBox(id)
		off = off || n.flags&flagDisabled != 0
		sx, sy := st.scrolls()
		b := TestBox{ID: uint32(id)<<8 ^ n.gen, Parent: parent, Layer: layer, Rect: e.windowRect(r), Shown: e.windowRect(clip.Intersect(r)),
			Clicks: n.flags&flagClickable != 0, Focusable: n.flags&flagFocusable != 0, Focused: id == e.focused,
			Field: n.flags&flagTextInput != 0, Disabled: off, Absolute: st.Position == style.Absolute || st.Attach != 0,
			Sticky: st.Position == style.Sticky, Stack: st.Direction == style.Stacked, Scrolls: sx || sy}
		if in := hard.Intersect(r); r.W > 0 && r.H > 0 {
			b.LostX, b.LostY = r.W-max(in.W, 0), r.H-max(in.H, 0)
		}
		if n.kind == kindText {
			b.Text = e.texts[id]
			if tl := e.shape(id, contentWidth(e, id)); tl != nil && tl.Truncated {
				b.Ellipsis = true
			} else {
				b.Cut = e.truncated(id)
			}
		}
		if x != nil {
			b.Name, b.Role, b.Tip = x.label, x.role, x.acc.desc
			b.Menu, b.Pointer = x.more.onMenu != nil, x.more.onPointer != nil && !x.fingerPans
			if x.tipCut && e.truncated(id) {
				b.Tip = "its text"
			}
			if ed, ok := x.widget.(*textEdit); ok {
				b.Value = ed.shown()
			}
			if x.scroll.onScroll != nil {
				b.Scrolls = true
			}
			if b.Scrolls {
				b.ScrollX, b.ScrollY = x.scroll.scrollX, x.scroll.scrollY
				b.MaxX, b.MaxY = e.scrollMax(id)
			}
		}
		at := len(out)
		out = append(out, b)
		if st.clips() {
			c := st.clipTo(r)
			clip, hard = clip.Intersect(c), hard.Intersect(c)
		}
		// What a scroll container hides can be scrolled into view.
		const far = 1 << 24
		if sx || x != nil && x.scroll.virt != nil {
			hard.X, hard.W = -far, 2*far
		}
		if sy || x != nil && x.scroll.virt != nil {
			hard.Y, hard.H = -far, 2*far
		}
		for c := n.first; c != 0; c = e.n(c).next {
			walk(c, at, layer, clip, hard, off)
		}
	}
	walk(e.root, -1, 0, window, window, false)
	var layers []TestLayer
	for _, l := range e.layers {
		if !l.open || l.ghost || l.muted {
			continue
		}
		at := len(out)
		walk(l.root, -1, len(layers)+1, window, window, false)
		if at == len(out) {
			at = -1
		}
		layers = append(layers, TestLayer{Modal: l.flags&layerModal != 0, Escape: l.flags&layerEscape != 0, Outside: l.flags&layerOutside != 0, Box: at})
	}
	return out, layers
}

func contentWidth(e *engine, id nodeID) float32 {
	l, _, r, _ := e.style(id).edges()
	return max(e.n(id).w-l-r, 0)
}

// PressAt returns the ID (TestBox.ID) of what a press at p goes to, 0 for
// nothing. (agentyard)
func (t *Tester) PressAt(p Point) uint32 {
	e := t.e
	h := e.hit(p)
	e.hitScroller = 0
	if h = e.pressTarget(h); h == 0 {
		return 0
	}
	return uint32(h)<<8 ^ e.n(h).gen
}

// MenuPaths returns the items of the system's menu showing that can be
// chosen, each as ChooseMenuItem takes it. (agentyard)
func (t *Tester) MenuPaths() [][]string {
	var out [][]string
	var walk func(m *platform.Menu, under []string)
	walk = func(m *platform.Menu, under []string) {
		for _, it := range m.Items {
			switch p := append(slices.Clone(under), it.Label); {
			case !it.Enabled || it.Label == "" || it.Type == platform.MenuItemSeparator:
			case it.Submenu != nil:
				walk(it.Submenu, p)
			default:
				out = append(out, p)
			}
		}
	}
	if t.h.menu != nil {
		walk(t.h.menu, nil)
	}
	return out
}

// Between moves the clock on by d, and runs what was posted and the timers
// due with no frame, as a window does between two, or out of sight
// (agentyard).
func (t *Tester) Between(d time.Duration) {
	for _, fn := range t.h.takePosted() {
		t.e.handle(fn)
	}
	t.now = t.now.Add(d)
	t.h.clock = t.now
	t.e.runTimers(t.now)
}
