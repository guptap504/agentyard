package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// field is what assistive technology reads of the terminal's view.
func field(t *testing.T, tt *tester, label string) ui.AccessInfo {
	t.Helper()
	f, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok {
		t.Fatalf("no text field named %q in the accessibility tree", label)
	}
	return f
}

// accessTester shows a terminal over a Conn the test writes to with Feed,
// having first fed it feed.
func accessTester(t *testing.T, feed string) (*Terminal, *tester) {
	t.Helper()
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	if feed != "" {
		term.Feed([]byte(feed))
	}
	tt := newTester(func() { show(term) }, 400, 200)
	return term, tt
}

// TestAccessTextField checks what the view tells assistive technology it
// is: a read-only text field of many lines, named for the terminal, that
// takes the focus.
func TestAccessTextField(t *testing.T) {
	_, tt := accessTester(t, "")
	f := field(t, tt, "Terminal")
	if !f.Multiline || !f.ReadOnly {
		t.Errorf("the terminal reads as a text field: multiline %v, read-only %v", f.Multiline, f.ReadOnly)
	}
	if !f.Focusable || !f.Focused {
		t.Errorf("the terminal does not take the focus in the tree: %+v", f)
	}
	if f.Placeholder != "" {
		t.Errorf("a placeholder the terminal never shows: %q", f.Placeholder)
	}
}

func TestAccessCustomLabel(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() {
		el := View(term).Label("Console").Style(fill)
		el.Focus()
	}, 400, 200)
	field(t, tt, "Console")
	if _, ok := tt.AccessByRole(ui.RoleTextField, "Terminal"); ok {
		t.Error("the default label is told beside the app's")
	}
}

// TestAccessLocalizedLabel checks that the default label follows the
// window's language.
func TestAccessLocalizedLabel(t *testing.T) {
	_, tt := accessTester(t, "$ ")
	field(t, tt, "Terminal")
	tt.SetLocale("zh-Hant")
	field(t, tt, "終端機")
	if _, ok := tt.AccessByRole(ui.RoleTextField, "Terminal"); ok {
		t.Error("the label did not follow the language")
	}
}

// TestAccessScreenText checks the screen's text as the value of the text
// field: its rows as lines, their trailing blanks left out, the blank rows
// at the foot with them, and wide characters and grapheme clusters as they
// read.
func TestAccessScreenText(t *testing.T) {
	_, tt := accessTester(t, "hello world   \r\nsecond line\r\n\r\nwide: 世界 é́ 👍🏽\r\nlast")
	f := field(t, tt, "Terminal")
	want := "hello world\nsecond line\n\nwide: 世界 é́ 👍🏽\nlast"
	if f.Value != want {
		t.Errorf("value = %q, want %q", f.Value, want)
	}
	if len(f.Lines) != strings.Count(want, "\n")+1 {
		t.Fatalf("%d line boxes for %q", len(f.Lines), want)
	}
	for i, l := range f.Lines {
		if l.Line != i {
			t.Errorf("line box %d tells line %d", i, l.Line)
		}
		if l.Bounds.H <= 0 || l.Bounds.W <= 0 {
			t.Errorf("line %d shows nowhere: %+v", i, l.Bounds)
		}
	}
}

// TestAccessCursor checks the cursor as the text field's insertion point,
// following it as output moves it, and reading the text's end once the
// viewport scrolls away from it.
func TestAccessCursor(t *testing.T) {
	term, tt := accessTester(t, "$ ")
	f := field(t, tt, "Terminal")
	if f.Value != "$" {
		t.Fatalf("value = %q, want %q: a row's trailing blanks say nothing", f.Value, "$")
	}
	if f.SelStart != 1 || f.SelEnd != 1 {
		t.Errorf("the caret at [%d,%d], want [1,1] at the value's end", f.SelStart, f.SelEnd)
	}
	term.Feed([]byte("ls one\r\nout\r\n"))
	tt.Frame()
	f = field(t, tt, "Terminal")
	want := "$ ls one\nout\n"
	if f.Value != want {
		t.Fatalf("value = %q, want %q", f.Value, want)
	}
	if f.SelStart != len([]rune(want)) || f.SelEnd != f.SelStart {
		t.Errorf("the caret at [%d,%d], want the value's end %d", f.SelStart, f.SelEnd, len([]rune(want)))
	}
	// A hidden cursor still tells where typing goes: row 2, column 4.
	term.Feed([]byte("\x1b[?25l\x1b[2;4H"))
	tt.Frame()
	if f = field(t, tt, "Terminal"); f.Value != "$ ls one\nout" || f.SelStart != 12 || f.SelEnd != 12 {
		t.Errorf("the hidden cursor's caret at [%d,%d] of %q, want [12,12] of \"$ ls one\\nout\"", f.SelStart, f.SelEnd, f.Value)
	}
	term.Feed([]byte("\x1b[?25h"))
	tt.Frame()
	// Scrolled into the scrollback, the caret reads at the value's end.
	for range 3 {
		x, y := cellCenter(term, 39, 0)
		tt.Wheel(x, y, 0, -120)
	}
	f = field(t, tt, "Terminal")
	if f.SelStart != len([]rune(f.Value)) || f.SelEnd != f.SelStart {
		t.Errorf("scrolled back, the caret at [%d,%d] of %d runes", f.SelStart, f.SelEnd, len([]rune(f.Value)))
	}
}

// TestAccessSelection checks the selection over the screen as the text
// field's selection, and the cursor back once it is let go of.
func TestAccessSelection(t *testing.T) {
	term, tt := accessTester(t, "hello world\r\nsecond line\r\nthird line")
	x, y := cellCenter(term, 0, 0)
	tt.Press(x-2, y)
	x, y = cellCenter(term, 5, 1)
	tt.Move(x+2, y)
	f := field(t, tt, "Terminal")
	want := "hello world\nsecond"
	if got := []rune(f.Value)[f.SelStart:f.SelEnd]; string(got) != want {
		t.Errorf("selection [%d,%d] = %q, want %q", f.SelStart, f.SelEnd, got, want)
	}
	tt.Release(x+2, y)
	f = field(t, tt, "Terminal")
	if got := []rune(f.Value)[f.SelStart:f.SelEnd]; string(got) != want {
		t.Errorf("after the release, selection [%d,%d] = %q, want %q", f.SelStart, f.SelEnd, got, want)
	}
	term.ClearSelection()
	tt.Frame()
	f = field(t, tt, "Terminal")
	if f.SelStart != f.SelEnd {
		t.Errorf("with no selection, the caret is not alone: [%d,%d]", f.SelStart, f.SelEnd)
	}
}

// TestAccessWideCells checks the places of wide characters and combining
// marks in the text field: the cursor on a wide character's second cell
// reads at the character itself, a selection anchored on that cell reads
// from the character and not from the row's start, whichever way the drag
// went, and a combining mark counts the runes of its cluster.
func TestAccessWideCells(t *testing.T) {
	term, tt := accessTester(t, "ab世界 cd\r\né́x second")
	// The cursor on the second cell of 世: its own place, two runes in.
	term.Feed([]byte("\x1b[?25l\x1b[1;4H"))
	tt.Frame()
	if f := field(t, tt, "Terminal"); f.Value != "ab世界 cd\né́x second" || f.SelStart != 2 || f.SelEnd != 2 {
		t.Errorf("the cursor on a wide character's second half reads at [%d,%d] of %q, want [2,2]",
			f.SelStart, f.SelEnd, f.Value)
	}
	// The cursor after a combining mark: past the runes of its cluster.
	term.Feed([]byte("\x1b[2;2H"))
	tt.Frame()
	if f := field(t, tt, "Terminal"); f.SelStart != 10 || f.SelEnd != 10 {
		t.Errorf("the cursor after a combining mark reads at [%d,%d], want [10,10]", f.SelStart, f.SelEnd)
	}
	term.Feed([]byte("\x1b[?25h"))
	tt.Frame()
	// A selection anchored on the second cell of 世, dragged both ways.
	want := "世界 c"
	for _, drag := range []struct{ from, to int }{{3, 8}, {8, 3}} {
		x, y := cellCenter(term, drag.from, 0)
		tt.Press(x, y)
		x, y = cellCenter(term, drag.to, 0)
		tt.Move(x, y)
		f := field(t, tt, "Terminal")
		if f.SelStart != 2 || string([]rune(f.Value)[f.SelStart:f.SelEnd]) != want {
			t.Errorf("a drag from cell %d to %d selected [%d,%d] = %q, want from 2: %q",
				drag.from, drag.to, f.SelStart, f.SelEnd, []rune(f.Value)[f.SelStart:f.SelEnd], want)
		}
		tt.Release(x, y)
		term.ClearSelection()
		tt.Frame()
	}
}

// TestAccessAnnounce checks that new output is read out as it arrives,
// once every rate limit at most, and that neither the screen as the view
// came to it, the alternate screen, nor an idle terminal is read.
func TestAccessAnnounce(t *testing.T) {
	term, tt := accessTester(t, "$ ")
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("the screen as the view came to it was read: %q", got)
	}
	term.Feed([]byte("job started\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "$ job started" {
		t.Errorf("new output was read as %q, want [\"$ job started\"]", got)
	}
	// Output faster than the rate limit is one telling of its newest lines.
	term.Feed([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive\r\nsix\r\n"))
	tt.Frame()
	term.Feed([]byte("seven\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "four\nfive\nsix\nseven" {
		t.Errorf("a burst was read as %q, want [\"four\\nfive\\nsix\\nseven\"]", got)
	}
	// Nothing further, nothing said.
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("an idle terminal was read: %q", got)
	}
	// A full-screen program's redraws are not read.
	term.Feed([]byte("\x1b[?1049h\x1b[Hmenu item one\r\nmenu item two"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("the alternate screen was read: %q", got)
	}
}

// TestAccessAnnounceScroll checks that output which scrolls the screen is
// read as the lines it brought, not as the whole screen.
func TestAccessAnnounceScroll(t *testing.T) {
	term, tt := accessTester(t, "")
	tt.UseScreenReader()
	for i := range 30 {
		term.Feed([]byte(fmt.Sprintf("row %d\r\n", i)))
	}
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || !strings.HasSuffix(got[0], "row 29") {
		t.Fatalf("the screen filling was read as %q", got)
	}
	term.Feed([]byte("new one\r\nnew two\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "new one\nnew two" {
		t.Errorf("the scroll was read as %q, want [\"new one\\nnew two\"]", got)
	}
}

// TestAnnounceDelta checks what of a screen's lines is new since the last
// telling: lines added, a scroll's newest, a line changed where it was, and
// nothing when a screen lost more lines than it gained, as a clear, a
// window shrunk or an alternate screen left does.
func TestAnnounceDelta(t *testing.T) {
	for _, c := range []struct {
		name     string
		old, cur []string
		want     string
	}{
		{"nothing told yet", nil, []string{"first"}, "first"},
		{"nothing showing", []string{"a"}, nil, ""},
		{"a line added", []string{"a", "b"}, []string{"a", "b", "c"}, "c"},
		{"a scroll", []string{"a", "b", "c"}, []string{"b", "c", "d"}, "d"},
		{"a line changed", []string{"a", "b"}, []string{"a", "x"}, "x"},
		{"lines only lost", []string{"a", "b"}, []string{"a"}, ""},
		{"cleared to one line", []string{"1", "2", "3", "4", "5"}, []string{"new"}, "new"},
		{"cleared to two", []string{"1", "2", "3", "4", "5", "6", "7", "8"}, []string{"x", "y"}, "x\ny"},
		{"blanks say nothing", []string{"a", "", "b"}, []string{"a", "", "b", "", ""}, ""},
		{"the newest lines alone", []string{"a"}, []string{"a", "1", "2", "3", "4", "5", "6"}, "3\n4\n5\n6"},
		{"the newest runes alone", []string{"a"}, []string{"a", strings.Repeat("x", 150), strings.Repeat("y", 100)},
			"…" + strings.Repeat("x", 99) + "\n" + strings.Repeat("y", 100)},
	} {
		if got := announceDelta(c.old, c.cur); got != c.want {
			t.Errorf("%s: announceDelta(%q, %q) = %q, want %q", c.name, c.old, c.cur, got, c.want)
		}
	}
}

// TestAccessAnnounceAltScreen checks that a full-screen program is not read
// while it draws, that the screen it leaves is not read again, and that
// output after it is read as before.
func TestAccessAnnounceAltScreen(t *testing.T) {
	term, tt := accessTester(t, "$ ")
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Fatalf("the screen as the view came to it was read: %q", got)
	}
	term.Feed([]byte("\x1b[?1049h\x1b[H"))
	for i := range 30 {
		term.Feed([]byte(fmt.Sprintf("tui line %d\r\n", i)))
	}
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Fatalf("the alternate screen was read: %q", got)
	}
	// Back on a primary screen shorter than the one the program drew.
	term.Feed([]byte("\x1b[?1049l"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("the screen a program left was read again: %q", got)
	}
	term.Feed([]byte("back\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "$ back" {
		t.Errorf("output after the alternate screen was read as %q, want [\"$ back\"]", got)
	}
}

// TestAccessAnnounceClear checks that a screen cleared to far fewer lines
// than were told of is told quietly, without anything going wrong.
func TestAccessAnnounceClear(t *testing.T) {
	term, tt := accessTester(t, "")
	tt.UseScreenReader()
	for i := range 30 {
		term.Feed([]byte(fmt.Sprintf("line %d\r\n", i)))
	}
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	tt.Announcements() // the screen filling was told
	term.Feed([]byte("\x1b[H\x1b[2J$ ready"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "$ ready" {
		t.Errorf("a cleared screen was read as %q, want [\"$ ready\"]", got)
	}
}

// TestAccessAnnounceResize checks the same of a window shrunk below the
// lines a screen had, and that output after it is read as before.
func TestAccessAnnounceResize(t *testing.T) {
	term, tt := accessTester(t, "")
	tt.UseScreenReader()
	for i := range 30 {
		term.Feed([]byte(fmt.Sprintf("line %d\r\n", i)))
	}
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	tt.Announcements() // the screen filling was told
	tt.Resize(400, 100)
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 1 {
		t.Errorf("the shrunk screen was read as %q", got)
	}
	term.Feed([]byte("after the resize\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || !strings.Contains(got[0], "after the resize") {
		t.Errorf("output after a resize was read as %q", got)
	}
}

// TestAccessAnnounceStopsOnUnmount checks that a view gone before the rate
// limit came says nothing.
func TestAccessAnnounceStopsOnUnmount(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("$ "))
	shown := ui.NewSignal(true)
	tt := newTester(func() {
		ui.Show(shown.Get, func() { show(term) })
	}, 400, 200)
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Fatalf("the screen as the view came to it was read: %q", got)
	}
	term.Feed([]byte("too late\r\n"))
	tt.Frame()
	shown.Set(false)
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("a view gone was read: %q", got)
	}
}

// TestAccessAnnounceCap checks that a telling of output longer than anyone
// would listen reads only its newest runes.
func TestAccessAnnounceCap(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 1200, 200)
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	tt.Announcements()
	long := strings.Repeat("x", 300) + strings.Repeat("y", 40)
	term.Feed([]byte(long + "\r\n" + long + "\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	got := tt.Announcements()
	if len(got) != 1 {
		t.Fatalf("the burst was read as %d tellings, want 1", len(got))
	}
	if r := []rune(got[0]); len(r) > announceRunes+1 || !strings.HasPrefix(got[0], "…") || !strings.HasSuffix(got[0], "y") {
		t.Errorf("the telling read %d runes, want the newest %d with an ellipsis: %q", len(r), announceRunes, got[0])
	}
}

// TestAccessClosedTerminal checks that a closed terminal's view tells
// assistive technology nothing.
func TestAccessClosedTerminal(t *testing.T) {
	term, tt := accessTester(t, "$ ")
	term.Close()
	tt.Frame()
	if f, ok := tt.AccessByRole(ui.RoleTextField, "Terminal"); !ok || f.Value != "" || f.SelStart != 0 || f.SelEnd != 0 {
		t.Errorf("a closed terminal reads as %+v (%v)", f, ok)
	}
}

// TestAccessAndTextInput checks that telling assistive technology the view
// is read-only keeps neither the keys nor the input methods from the
// program: what is typed and composed still goes to it, and the methods
// still compose where the cursor is.
func TestAccessAndTextInput(t *testing.T) {
	loadLib(t)
	conn := newPipe()
	term, err := New(Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("$ "))
	tt := newTester(func() { show(term) }, 400, 200)
	field(t, tt, "Terminal") // what a screen reader reads is told
	tt.Type("ls")
	if got := conn.take(term); got != "ls" {
		t.Errorf("typed %q, want \"ls\"", got)
	}
	tt.Frame()
	caret, ok := tt.TextCaret()
	x, y := cellCenter(term, 2, 0) // the typed text went to the program, not the screen
	if !ok || !caret.Contains(pt(x, y)) {
		t.Errorf("input methods compose at %+v (%v), not in the cell of the cursor at %v, %v", caret, ok, x, y)
	}
	tt.Compose("ni", 2)
	if got := conn.take(term); got != "" {
		t.Errorf("composing sent %q", got)
	}
	tt.Compose("你", 1)
	tt.Type("你")
	if got := conn.take(term); got != "你" {
		t.Errorf("committing sent %q, want \"你\"", got)
	}
}

// TestAccessSpacerHeadSelection checks that selecting up to the last cell
// before a wide character soft-wrapped onto the next row (SpacerHead) keeps
// that character in the reported selection.
func TestAccessSpacerHeadSelection(t *testing.T) {
	term, tt := accessTester(t, "")
	cols, _ := term.Size()
	if cols < 6 {
		t.Fatalf("too narrow: %d", cols)
	}
	prefix := strings.Repeat("a", cols-2) + "d"
	term.Feed([]byte(prefix + "世"))
	tt.Frame()
	x0, y0 := cellCenter(term, 0, 0)
	x1, y1 := cellCenter(term, cols-2, 0)
	tt.Press(x0-2, y0)
	tt.Move(x1+2, y1)
	tt.Release(x1+2, y1)
	f := field(t, tt, "Terminal")
	if got := string([]rune(f.Value)[f.SelStart:f.SelEnd]); got != prefix {
		t.Errorf("SpacerHead selection = %q, want %q", got, prefix)
	}
}

// TestAccessSyncOutputHeld checks that reading or announcing during a
// synchronized update sees the last committed frame rather than uncommitted
// partial output, and does not mark the view's render state stale.
func TestAccessSyncOutputHeld(t *testing.T) {
	term, tt := accessTester(t, "$ ")
	tt.Advance(announceEvery + time.Second)
	term.Feed([]byte("step1\r\n"))
	tt.Frame()
	term.Feed([]byte("\x1b[?2026hpartial"))
	tt.Frame()
	tt.Advance(announceEvery + 100*time.Millisecond)
	f := field(t, tt, "Terminal")
	term.mu.Lock()
	stale := term.rsStale
	term.mu.Unlock()
	if stale {
		t.Error("reading during a synchronized update marked rsStale")
	}
	if f.Value != "$ step1\n" {
		t.Errorf("during sync output, value = %q, want %q", f.Value, "$ step1\n")
	}
	term.Feed([]byte("\x1b[?2026l"))
	tt.Frame()
	if f = field(t, tt, "Terminal"); f.Value != "$ step1\npartial" {
		t.Errorf("after sync output, value = %q, want %q", f.Value, "$ step1\npartial")
	}
}

// TestAccessAnnounceStartsInAltScreen checks that mounting a terminal already
// on the alternate screen does not announce the pre-existing primary screen
// once the program leaves it, and announces output after that.
func TestAccessAnnounceStartsInAltScreen(t *testing.T) {
	term, tt := accessTester(t, "old primary\r\n\x1b[?1049hmenu item")
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Fatalf("the alternate screen at mount was read: %q", got)
	}
	term.Feed([]byte("\x1b[?1049l"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("leaving a pre-existing alternate screen read %q", got)
	}
	term.Feed([]byte("after\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "after" {
		t.Errorf("output after leaving alt screen was read as %q, want [\"after\"]", got)
	}
}

// TestAccessAnnounceRemount checks that hiding and showing a terminal again
// does not announce output written while hidden, and keeps announcing new
// output after remount even when nothing arrived while hidden.
func TestAccessAnnounceRemount(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("initial\r\n"))
	shown := ui.NewSignal(true)
	tt := newTester(func() {
		ui.Show(shown.Get, func() { show(term) })
	}, 400, 200)
	tt.UseScreenReader()
	tt.Advance(announceEvery + time.Second)
	tt.Announcements()

	// Hide, write nothing, show again, then write new output.
	shown.Set(false)
	tt.Frame()
	shown.Set(true)
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("remount with no output read %q", got)
	}
	term.Feed([]byte("after quiet remount\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "after quiet remount" {
		t.Errorf("output after quiet remount was read as %q, want [\"after quiet remount\"]", got)
	}

	// Hide, write while hidden, show again: hidden output is not announced,
	// later output is.
	shown.Set(false)
	tt.Frame()
	term.Feed([]byte("while hidden\r\n"))
	shown.Set(true)
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) > 0 {
		t.Errorf("output while hidden was read on remount: %q", got)
	}
	term.Feed([]byte("after busy remount\r\n"))
	tt.Frame()
	tt.Advance(announceEvery + time.Second)
	if got := tt.Announcements(); len(got) != 1 || got[0] != "after busy remount" {
		t.Errorf("output after busy remount was read as %q, want [\"after busy remount\"]", got)
	}
}
