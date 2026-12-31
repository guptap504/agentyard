package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestShiftClickExtendsSelection(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("hello world\r\nsecond line\r\nthird line"))
	tt := newTester(func() { show(term) }, 400, 200)
	x, y := cellCenter(term, 0, 0)
	tt.Press(x-2, y)
	x, y = cellCenter(term, 4, 0)
	tt.Move(x+2, y)
	tt.Release(x+2, y)
	if got := tt.Clipboard(); got != "hello" {
		t.Fatalf("initial selection = %q", got)
	}
	for _, step := range []struct {
		col, row int
		want     string
	}{
		{5, 1, "hello world\nsecond"},
		{9, 2, "hello world\nsecond line\nthird line"},
		{2, 0, "hel"},
	} {
		x, y = cellCenter(term, step.col, step.row)
		tt.ClickAtWith(ui.Shift, x, y)
		if got := tt.Clipboard(); got != step.want {
			t.Errorf("Shift-click (%d,%d) copied %q, want %q", step.col, step.row, got, step.want)
		}
		tt.SetClipboard("sentinel")
		tt.Command("copy")
		if got := tt.Clipboard(); got != step.want {
			t.Errorf("Copy after Shift-click = %q, want %q", got, step.want)
		}
	}
}

func TestShiftClickKeepsSelectionAnchor(t *testing.T) {
	loadLib(t)
	for _, mode := range []string{"reverse", "word", "line", "copy off", "output", "mouse tracking"} {
		t.Run(mode, func(t *testing.T) {
			term, err := New(Options{Conn: newPipe()})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			term.Feed([]byte("hello world\r\nsecond line\r\nthird line"))
			tt := newTester(func() { show(term) }, 400, 200)
			x, y := cellCenter(term, 0, 0)
			want := "hello world\nsecond"
			switch mode {
			case "reverse":
				x, y = cellCenter(term, 4, 1)
				tt.Press(x+2, y)
				x, y = cellCenter(term, 0, 1)
				tt.Move(x-2, y)
				tt.Release(x-2, y)
				want = "hello world\nsecon"
			case "word", "line":
				clicks := 2
				if mode == "line" {
					clicks = 3
				}
				for range clicks {
					tt.ClickAt(x, y)
				}
			default:
				tt.Press(x-2, y)
				x, y = cellCenter(term, 4, 0)
				tt.Move(x+2, y)
				tt.Release(x+2, y)
			}
			if mode == "output" {
				term.Feed([]byte("\r\nmore output"))
				tt.Frame()
			}
			if mode == "mouse tracking" {
				term.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
			}
			x, y = cellCenter(term, 5, 1)
			if mode == "reverse" {
				x, y = cellCenter(term, 0, 0)
			}
			tt.SetClipboard("untouched")
			tt.ClickAtWith(ui.Shift, x, y)
			if got := tt.Clipboard(); got != "untouched" {
				t.Errorf("copy-on-select disabled: clipboard = %q", got)
			}
			tt.Command("copy")
			if got := tt.Clipboard(); got != want {
				t.Errorf("extended selection = %q, want %q", got, want)
			}
			term.Feed([]byte("\x1b[?1000l\x1b[?1006l"))
			// An ordinary click clears the selection. Shift-click must not
			// revive the previous selection's anchor after it is gone.
			x, y = cellCenter(term, 3, 2)
			tt.ClickAt(x, y)
			x, y = cellCenter(term, 8, 2)
			tt.ClickAtWith(ui.Shift, x, y)
			tt.SetClipboard("untouched")
			tt.Command("copy")
			if got := tt.Clipboard(); got != "untouched" {
				t.Errorf("Shift-click revived a cleared selection: %q", got)
			}
		})
	}
}

func TestShiftClickDragAutoscroll(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for row := range 40 {
		term.Feed(fmt.Appendf(nil, "row%02d\r\n", row))
	}
	tt := newTester(func() { show(term) }, 400, 200)
	term.mu.Lock()
	term.term.ScrollToTop()
	term.mu.Unlock()
	tt.Frame()
	x, y := cellCenter(term, 0, 0)
	tt.Press(x-2, y)
	x, y = cellCenter(term, 4, 0)
	tt.Move(x+2, y)
	tt.Release(x+2, y)
	if got := tt.Clipboard(); got != "row00" {
		t.Fatalf("initial selection = %q", got)
	}
	v := term.v
	x, y = cellCenter(term, 4, 1)
	// A held Shift-click, followed by dragging beyond the bottom edge.
	// Use the view's real input handler so the button remains pressed.
	v.input(ptrEvent{kind: ui.PointerPress, mods: ui.Shift, x: x, y: y})
	v.input(ptrEvent{kind: ui.PointerMove, x: x, y: 240, button: -1})
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	v.input(ptrEvent{kind: ui.PointerRelease, x: x, y: 240})
	got := tt.Clipboard()
	if !strings.HasPrefix(got, "row00\nrow01\n") || !strings.Contains(got, fmt.Sprintf("row%02d", v.rows)) {
		t.Errorf("drag did not keep the anchor and scroll to another row: %q", got)
	}
	if v.selecting || v.ticking {
		t.Error("release left selection dragging or autoscroll active")
	}
}

// TestDragAutoscrollBoundsAndThrottle verifies that dragging inside the view's
// top/bottom padding or sub-row remainder does not autoscroll, and that
// dragging outside the view scrolls at most once per autoscrollPeriod even
// under frequent pointer moves without starving the tick timer.
func TestDragAutoscrollBoundsAndThrottle(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for row := range 60 {
		term.Feed(fmt.Appendf(nil, "row%02d hello world\r\n", row))
	}
	const viewH = 200
	tt := newTester(func() { show(term) }, 400, viewH)
	defer tt.Close()
	term.mu.Lock()
	term.term.ScrollToRow(10)
	term.mu.Unlock()
	term.redraw()
	tt.Frame()

	offset := func() int {
		term.mu.Lock()
		defer term.mu.Unlock()
		return int(term.term.Scrollbar().Offset)
	}

	v := term.v
	gridBottom := float32(v.oy+v.rows*v.cellH) / v.scale
	if gridBottom >= viewH {
		t.Fatalf("expected bottom margin inside view: gridBottom=%v viewH=%v", gridBottom, viewH)
	}
	marginY := (gridBottom + viewH) / 2
	x, y0 := cellCenter(term, 0, 2)

	// Dragging into the bottom margin inside the view (past the last row's
	// bottom edge, still inside the view box) must not autoscroll.
	v.input(ptrEvent{kind: ui.PointerPress, x: x, y: y0})
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: marginY, button: -1})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if got := offset(); got != 10 || v.ticking {
		t.Fatalf("drag into bottom margin scrolled: offset=%d ticking=%v, want 10 false", got, v.ticking)
	}
	// Inside the top padding (below libghostty-vt's 2px top edge zone) must not autoscroll.
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: 3, button: -1})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if got := offset(); got != 10 || v.ticking {
		t.Fatalf("drag into top padding scrolled: offset=%d ticking=%v, want 10 false", got, v.ticking)
	}

	// Dragging past the bottom edge must not scroll immediately on each move,
	// must scroll 1 row (not 2) per 40ms tick, and continuous moves every
	// 16ms frame must neither accelerate nor starve the tick timer.
	// Note: tt.Tester.Frame() advances the test clock by one 16ms frame.
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: viewH + 20, button: -1})
	tt.Tester.Frame() // refresh at t=0 sets tickAt=40ms; clock advances to 16ms
	if got := offset(); got != 10 {
		t.Fatalf("autoscroll moved immediately on first drag past edge: offset=%d, want 10", got)
	}
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 41, y: viewH + 20, button: -1})
	tt.Tester.Frame() // refresh at t=16ms (< 40ms); clock advances to 32ms
	if got := offset(); got != 10 {
		t.Fatalf("move before 40ms scrolled early: offset=%d, want 10", got)
	}
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 42, y: viewH + 20, button: -1})
	tt.Tester.Frame() // refresh at t=32ms (< 40ms); clock advances to 48ms -> fires 40ms tick once
	if got := offset(); got != 11 {
		t.Fatalf("first 40ms tick scrolled to offset=%d, want 11 (1 row per tick)", got)
	}
	// Keep sending moves every 16ms across 3 more 48ms (3-frame) tick intervals
	// (t=48ms -> t=192ms): ticks fire at 96ms, 144ms, 192ms -> 3 more rows (offset 14).
	for i := range 9 {
		v.input(ptrEvent{kind: ui.PointerMove, x: x + float32(43+i), y: viewH + 20, button: -1})
		tt.Tester.Frame()
	}
	if got := offset(); got != 14 {
		t.Fatalf("after 144ms of 16ms moves past bottom edge: offset=%d, want 14", got)
	}

	// Moving back inside stops autoscroll cleanly.
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: marginY, button: -1})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if got := offset(); got != 14 || v.ticking {
		t.Fatalf("moving back inside kept scrolling: offset=%d ticking=%v, want 14 false", got, v.ticking)
	}

	// Dragging past the top edge scrolls up 1 row per 40ms tick.
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: -20, button: -1})
	tt.Tester.Frame() // t=0 -> 16ms (tickAt=40ms)
	if got := offset(); got != 14 {
		t.Fatalf("top autoscroll moved immediately: offset=%d, want 14", got)
	}
	tt.Tester.Advance(120 * time.Millisecond) // crosses 3 ticks (40ms, 80ms, 120ms)
	if got := offset(); got != 11 {
		t.Fatalf("after 120ms past top edge: offset=%d, want 11", got)
	}
	v.input(ptrEvent{kind: ui.PointerRelease, x: x + 40, y: -20})
	tt.Frame()
	if v.selecting || v.ticking {
		t.Error("release left selection dragging or autoscroll active")
	}

	// Shift-click drag uses the same view bounds.
	v.input(ptrEvent{kind: ui.PointerPress, mods: ui.Shift, x: x, y: y0})
	v.input(ptrEvent{kind: ui.PointerMove, x: x + 40, y: marginY, button: -1})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if got := offset(); got != 11 || v.ticking {
		t.Fatalf("shift-drag into bottom margin scrolled: offset=%d ticking=%v, want 11 false", got, v.ticking)
	}
	v.input(ptrEvent{kind: ui.PointerRelease, x: x + 40, y: marginY})
}
