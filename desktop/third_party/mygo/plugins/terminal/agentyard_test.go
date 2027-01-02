package terminal

import (
	"fmt"
	"image"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// splitImage is an image of a red left and a blue right pixel,
// over 4×2 cells.
func splitImage(id int) string {
	return fmt.Sprintf("\x1b_Ga=T,f=24,s=2,v=1,i=%d,c=4,r=2,q=2;/wAAAAD/\x1b\\", id)
}

func pair(t *testing.T, opts Options) (*Terminal, *pipe) {
	t.Helper()
	conn := newPipe()
	opts.Conn, opts.NoBlink = conn, true
	term, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	term.Resize(40, 8)
	return term, conn
}

// next is what OnTitle tells next, "" after a while.
func next(titles chan string) string {
	select {
	case s := <-titles:
		return s
	case <-time.After(5 * time.Second):
		return ""
	}
}

func shot(t *testing.T, term *Terminal) *image.RGBA {
	t.Helper()
	tt := newTester(func() { show(term) }, 420, 200)
	tt.Frame()
	tt.Frame()
	return tt.Image()
}

func samePixels(a, b *image.RGBA) bool {
	return a.Rect == b.Rect && string(a.Pix) == string(b.Pix)
}

// TestRestore: a terminal made of another's snapshot shows and sends what
// the other does: modes, cursor, colors, links, scrollback and images.
func TestRestore(t *testing.T) {
	loadLib(t)
	var b strings.Builder
	for i := range 60 {
		fmt.Fprintf(&b, "line %d \x1b[1;3%dmcolored\x1b[0m\r\n", i, i%8)
	}
	b.WriteString("\x1b]8;;https://example.com/a\x1b\\link\x1b]8;;\x1b\\ \x1b[4:3;58;2;255;0;0mcurly\x1b[0m\r\n")
	b.WriteString(splitImage(7))
	b.WriteString("\x1b]2;the title\x1b\\\x1b]7;file:///srv/dir\x1b\\")
	b.WriteString("\x1b]4;1;#123456\x1b\\\x1b]11;#102030\x1b\\\x1b]12;#00ff00\x1b\\")
	b.WriteString("\x1b[?1h\x1b=\x1b[?2004h\x1b[?1002h\x1b[?1006h\x1b[?1004h\x1b[>5u\x1b[3 q\x1b[2;7r\x1b[5;9H\x1b[31mX")
	for _, alt := range []bool{false, true} {
		t.Run(fmt.Sprint("alt=", alt), func(t *testing.T) {
			src, srcConn := pair(t, Options{Scrollback: 100 << 10})
			src.Feed([]byte(b.String()))
			if alt {
				src.Feed([]byte("\x1b[?1049h\x1b[2J\x1b[Hfull screen" + splitImage(8) + "\x1b[>1u\x1b[?25l"))
			}
			snap, err := src.EncodeSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			titles := make(chan string, 4)
			dst, dstConn := pair(t, Options{Scrollback: 100 << 10, OnTitle: func(s string) { titles <- s }})
			dst.Feed([]byte("what it showed before\x1b[?1000h"))
			if err := dst.Restore(snap); err != nil {
				t.Fatal(err)
			}
			if got := next(titles); got != "the title" || dst.Title() != got {
				t.Errorf("title %q, %q", got, dst.Title())
			}
			if dst.Dir() != src.Dir() || src.Dir() != "/srv/dir" {
				t.Errorf("Dir %q, was %q", dst.Dir(), src.Dir())
			}
			compare := func(when string) {
				t.Helper()
				if a, b := src.Snapshot(), dst.Snapshot(); string(a) != string(b) {
					t.Errorf("%s: as VT it is\n%q\nwas\n%q", when, b, a)
				}
				if a, b := src.Text(), dst.Text(); a != b || !strings.Contains(a, "line 0 ") && !alt {
					t.Errorf("%s: text %q, was %q", when, b, a)
				}
				if !samePixels(shot(t, src), shot(t, dst)) {
					t.Errorf("%s: it paints otherwise", when)
				}
			}
			compare("restored")
			// What it sends.
			for _, term := range []*Terminal{src, dst} {
				tt := newTester(func() { show(term) }, 420, 200)
				tt.Frame()
				tt.Key(0, ui.KeyUp)
				term.v.keyDown(ui.KeyEvent{Mods: ui.Ctrl, Key: ui.KeyA})
				term.Paste("pasted")
				tt.ClickAt(60, 60)
			}
			a, b := srcConn.take(src), dstConn.take(dst)
			if a != b || !strings.Contains(a, "\x1b[200~pasted\x1b[201~") || !strings.Contains(a, "\x1b[<0;") || !strings.Contains(a, "\x1b[97;5") {
				t.Errorf("sent %q, the first %q", b, a)
			}
			// And what comes next goes on as it would have.
			more := "\x1b7 more\x1b[1m\r\n\r\n\r\nbold\x1b8<\x1b[?1049l\x1b[<u$ "
			src.Feed([]byte(more))
			dst.Feed([]byte(more))
			compare("after more output")
			more = "\x1b[6n\x1b[>q\x1b[2J\x1b[H" + splitImage(9) + strings.Repeat("filler filler filler\r\n", 30000) + "\x1b]2;new\x1b\\" + "👩‍🚀|" + splitImage(10)
			src.Feed([]byte(more))
			dst.Feed([]byte(more))
			if a, b := srcConn.take(src), dstConn.take(dst); a != b || a == "" {
				t.Errorf("answered %q, the first %q", b, a)
			}
			if got := next(titles); got != "new" {
				t.Errorf("a later title is %q", got)
			}
			// The limit is by the page, whose sizes differ.
			if a, b := src.Viewport().Total, dst.Viewport().Total; b < a*3/4 || b > a*4/3 {
				t.Errorf("a full scrollback is %d rows, was %d", b, a)
			}
			if !samePixels(shot(t, src), shot(t, dst)) {
				t.Error("later output paints otherwise")
			}
		})
	}
}

// TestRestoreRefuses: broken bytes leave the terminal as it was.
func TestRestoreRefuses(t *testing.T) {
	loadLib(t)
	term, _ := pair(t, Options{})
	term.Feed([]byte("still here"))
	snap, err := term.EncodeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	flipped := append([]byte(nil), snap...)
	flipped[len(flipped)/2] ^= 0xff
	for name, b := range map[string][]byte{"empty": nil, "not one": []byte("GHOSTSNPxxxxxxxxxxxxxxxx"), "cut short": snap[:len(snap)/2], "flipped": flipped} {
		if err := term.Restore(b); err == nil {
			t.Errorf("%s: taken", name)
		}
		if !strings.Contains(term.Text(), "still here") {
			t.Errorf("%s: the terminal shows %q", name, term.Text())
		}
	}
}

// queries are what a terminal answers by itself.
const queries = "\x1b[c\x1b[>c\x1b[=c\x1b[5n\x1b[6n\x1b[?6n\x1b[?996n\x1b[?2004$p\x1b[4$p\x1b[?u\x1b[14t\x1b[16t\x1b[18t\x1b[21t\x1b[>q" +
	"\x1b]4;1;?\x1b\\\x1b]10;?\x07\x1b]11;?\x1b\\\x1b]12;?\x1b\\\x1b]52;c;?\x07\x1b]5522;type=read;dGV4dC9wbGFpbg==\x1b\\" +
	"\x1bP$qm\x1b\\\x1bP+q544e\x1b\\\x05\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\" +
	"\x1b_Gi=9,a=p\x1b\\\x1b]21;foreground=?\x1b\\\x1b]66;w=2;x\x1b\\\x1b[?2031h\x1b[?2048h"

// TestNoReplies: no query is answered, no size or scheme told, and what
// the user does still goes to the program.
func TestNoReplies(t *testing.T) {
	loadLib(t)
	for _, quiet := range []bool{false, true} {
		term, conn := pair(t, Options{NoReplies: quiet})
		tt := newTester(func() { show(term) }, 420, 200)
		tt.Frame()
		conn.take(term)
		term.Feed([]byte(queries))
		tt.Frame()
		dark := *DarkTheme()
		dark.Background = style.Hex("#000000")
		light := *LightTheme()
		term.SetTheme(&light, nil)
		tt.Frame()
		term.SetTheme(&dark, nil)
		tt.Frame()
		got := conn.take(term)
		if quiet != (got == "") {
			t.Errorf("NoReplies %v: it sent %q", quiet, got)
		}
		if !quiet {
			for _, want := range []string{"\x1b[0n", "\x1b]11;", "\x1b_Gi=31", "\x1b[?997;", "\x1b[48;", "\x1bP"} {
				if !strings.Contains(got, want) {
					t.Errorf("without it, no %q in %q: the test checks nothing", want, got)
				}
			}
		}
		term.Feed([]byte("\x1b[?1004h\x1b[?1002h\x1b[?1006h"))
		tt.Key(0, ui.KeyUp)
		tt.ClickAt(60, 60)
		term.Paste("text")
		got = conn.take(term)
		if !strings.Contains(got, "\x1b[A") || !strings.Contains(got, "\x1b[<0;") || !strings.Contains(got, "text") {
			t.Errorf("NoReplies %v: the user's own input is %q", quiet, got)
		}
		// A paste offered to the program, which reads it.
		term.Feed([]byte("\x1b[?5522h"))
		term.Paste("offered")
		if got := conn.take(term); !strings.Contains(got, "\x1b]5522;") {
			t.Errorf("NoReplies %v: the paste's offer is %q", quiet, got)
		}
	}
}

// TestDeadKeySendsNothing: a dead key on Windows (AltGr's too) composes
// with the next key; it is not sent as the key itself.
func TestDeadKeySendsNothing(t *testing.T) {
	loadLib(t)
	defer func(was string) { goos = was }(goos)
	goos = "windows"
	term, conn := pair(t, Options{})
	tt := newTester(func() { show(term) }, 400, 200)
	tt.Frame()
	v := term.v
	altGr := ui.Ctrl | ui.Alt
	v.keyDown(ui.KeyEvent{Mods: altGr, Key: ui.KeyE})
	v.Compose("", 0, false, 0, 0) // WM_DEADCHAR
	v.KeyReleased(ui.KeyEvent{Mods: altGr, Key: ui.KeyE})
	if got := conn.take(term); got != "" {
		t.Errorf("the dead key sent %q", got)
	}
	v.keyDown(ui.KeyEvent{Key: ui.KeyO})
	v.InsertText("ó", false, 0, 0)
	v.KeyReleased(ui.KeyEvent{Key: ui.KeyO})
	if got := conn.take(term); got != "ó" {
		t.Errorf("the composed letter sent %q", got)
	}
}

// TestRestoreKeepsOptions: the options and the theme are the terminal's,
// not the snapshot's.
func TestRestoreKeepsOptions(t *testing.T) {
	loadLib(t)
	src, _ := pair(t, Options{})
	src.Feed([]byte("from the snapshot"))
	snap, err := src.EncodeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	th := *LightTheme()
	th.Background = style.RGB(250, 240, 10)
	dst, _ := pair(t, Options{Scrollback: 100 << 10, ImageLimit: -1, Theme: &th})
	shot(t, dst)
	if err := dst.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if c := shot(t, dst).RGBAAt(300, 100); c.R != 250 || c.G != 240 || c.B != 10 {
		t.Errorf("the background is %v", c)
	}
	out := []byte(strings.Repeat("filler filler filler\r\n", 30000))
	src.Feed(out)
	dst.Feed(out)
	if a, b := src.Viewport().Total, dst.Viewport().Total; b > a/4 {
		t.Errorf("the scrollback is %d rows, as the snapshot's terminal's %d", b, a)
	}
	before := shot(t, dst)
	dst.Feed([]byte("\x1b7\x1b[H" + splitImage(3) + "\x1b8"))
	if !samePixels(before, shot(t, dst)) {
		t.Error("an image shows, which ImageLimit refuses")
	}
}

// TestHold: the view stays at what it showed, a second at most, and a
// program's own synchronized update isn't ended by it.
func TestHold(t *testing.T) {
	loadLib(t)
	term, _ := pair(t, Options{})
	term.Feed([]byte("before"))
	tt := newTester(func() { show(term) }, 420, 200)
	tt.Frame()
	img := tt.Image()
	term.Hold(true)
	term.Resize(30, 6)
	term.Feed([]byte("\x1b[2J\x1b[Hafter"))
	tt.Frame()
	if !samePixels(img, tt.Image()) {
		t.Error("held, the view went on")
	}
	term.Hold(false)
	tt.Frame()
	after := tt.Image()
	if samePixels(img, after) {
		t.Error("let go, the view stayed")
	}
	term.Hold(true)
	term.Feed([]byte("\x1b[H\x1b[2J"))
	tt.Frame()
	tt.Advance(1100 * time.Millisecond)
	tt.Frame()
	if samePixels(after, tt.Image()) {
		t.Error("the view stayed held for over a second")
	}
	after = tt.Image()
	term.Feed([]byte("\x1b[?2026hprogram"))
	term.Hold(true)
	term.Hold(false)
	tt.Frame()
	if !samePixels(after, tt.Image()) {
		t.Error("Hold ended the program's synchronized update")
	}
}

// talker is a Conn whose program writes what comes in say.
type talker struct {
	*pipe
	say chan string
}

func (c *talker) Read(b []byte) (int, error) {
	select {
	case s := <-c.say:
		return copy(b, s), nil
	case <-c.closed:
		return 0, io.EOF
	}
}

// A panic as output comes in ends the terminal, as its program going does,
// and one while its lock is held leaves it to the others.
func TestPanicsCaught(t *testing.T) {
	loadLib(t)
	heard := make(chan *ui.PanicError, 10)
	ui.OnPanic(func(p *ui.PanicError) { heard <- p })
	defer ui.OnPanic(nil)
	c := &talker{newPipe(), make(chan string, 1)}
	term, err := New(Options{Conn: c, NoBlink: true, OnTitle: func(string) { panic("title") }})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(20, 4)
	if p := ui.Catch(func() { term.mu.Lock(); term.rmu.Lock(); panic("held") }); p == nil || p.Value != "held" {
		t.Fatalf("Catch: %v", p)
	}
	<-heard
	term.Feed([]byte("still there"))
	if s := term.Text(); !strings.Contains(s, "still there") {
		t.Fatalf("text %q", s)
	}
	c.say <- "\x1b]2;x\x07"
	select {
	case p := <-heard:
		if p.Value != "title" {
			t.Fatalf("heard %v", p.Value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing heard")
	}
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on")
	}
}

// TestWindowFocusTold: a program that asked hears that the window lost the
// keyboard and has it again, once each, and nothing from a terminal that
// hasn't the focus.
func TestWindowFocusTold(t *testing.T) {
	loadLib(t)
	term, conn := pair(t, Options{NoReplies: true})
	other := ui.NewSignal("")
	tt := newTester(func() {
		show(term)
		ui.TextInput(other).Label("other")
	}, 420, 260)
	tt.Frame()
	term.Feed([]byte("\x1b[?1004h"))
	conn.take(term)
	told := func(when, want string) {
		t.Helper()
		if got := conn.take(term); got != want {
			t.Errorf("%s: it got %q, not %q", when, got, want)
		}
	}
	tt.SetFocused(false)
	told("the window behind", "\x1b[O")
	tt.SetFocused(false)
	told("still behind", "")
	tt.SetFocused(true)
	told("in front again", "\x1b[I")
	tt.Click("other")
	told("the focus elsewhere", "\x1b[O")
	tt.SetFocused(false)
	tt.SetFocused(true)
	told("there and back without the focus", "")
}

// A program's output is read once for a frame however many pieces it comes
// in, and the frame shows the last of it. With no frame coming, as in a
// window out of sight, it's still read now and then.
func TestOneRefreshAFrame(t *testing.T) {
	loadLib(t)
	term, _ := pair(t, Options{})
	tt := newTester(func() { show(term) }, 600, 300)
	tt.Frame()
	tt.Frame()
	shows := func() string { return fmt.Sprint(term.v.lines[0].key) }
	// A piece alone, as a key's echo, is read at once.
	n := term.v.refreshed
	was := shows()
	term.Feed([]byte("\r1"))
	tt.Between(0)
	if term.v.refreshed != n+1 || shows() == was {
		t.Errorf("a piece alone: %d refreshes, want 1 at once", term.v.refreshed-n)
	}
	for i := range 500 {
		term.Feed(fmt.Appendf(nil, "\r%d ", i))
		tt.Between(0)
	}
	was = shows()
	tt.Frame()
	if n = term.v.refreshed - n; n > 2 {
		t.Errorf("501 pieces before a frame: %d refreshes, want 2", n)
	}
	if shows() == was {
		t.Error("the frame doesn't show what came before it")
	}
	was = shows()
	tt.Frame()
	if shows() != was {
		t.Error("a frame late")
	}
	// No frame comes.
	was = shows()
	term.Feed([]byte("\rfirst"))
	tt.Between(0)
	term.Feed([]byte("\rthen "))
	tt.Between(0)
	n = term.v.refreshed
	tt.Between(lateRefresh)
	if term.v.refreshed == n || shows() == was {
		t.Error("never read without a frame")
	}
}

// The view of a terminal at rest reads nothing, and shows all there is in
// the first frame after it.
func TestRest(t *testing.T) {
	loadLib(t)
	term, _ := pair(t, Options{})
	hidden := ui.NewSignal(false)
	tt := newTester(func() {
		ui.Column().Style(fill).Hidden(hidden.Get).Children(func() { show(term) })
	}, 600, 300)
	term.Feed([]byte("before"))
	tt.Frame()
	before := tt.Image()
	term.Rest(true)
	hidden.Set(true)
	tt.Frame()
	n := term.v.refreshed
	for i := range 100 {
		term.Feed(fmt.Appendf(nil, "\r\nline %d", i))
		tt.Advance(20 * time.Millisecond)
	}
	if got := term.v.refreshed - n; got != 0 {
		t.Errorf("%d refreshes at rest", got)
	}
	if !strings.Contains(term.Text(), "line 99") {
		t.Error("it took no output at rest")
	}
	hidden.Set(false)
	term.Rest(false)
	tt.Tester.Frame()
	first := tt.Image()
	tt.Frame()
	if !slices.Equal(first.Pix, tt.Image().Pix) || slices.Equal(first.Pix, before.Pix) {
		t.Error("the first frame shown isn't up to date")
	}
	// Closed at rest, its view lets go of it.
	term.Rest(true)
	term.Close()
	tt.Frame()
	if len(term.v.lines) != 0 {
		t.Error("a terminal closed at rest still shows")
	}
}

// TestLinkScreenHyperlink: an app that finds links in the text can tell a
// hyperlink, whose address the built-in detection then opens.
func TestLinkScreenHyperlink(t *testing.T) {
	loadLib(t)
	var opened, seen []string
	var kept LinkScreen
	term, err := New(Options{
		Conn: newPipe(),
		LinkAt: func(screen LinkScreen, col, row int) (Link, bool) {
			kept = screen
			at := screen.Hyperlink(col, row)
			seen = append(seen, at)
			if screen.Hyperlink(-1, 0)+screen.Hyperlink(0, 999)+screen.Hyperlink(999, 0) != "" {
				t.Error("a cell out of the screen has a hyperlink")
			}
			return Link{Text: "the text", Spans: []LinkSpan{{Row: row, Col0: 0, Col1: 20}}}, at == ""
		},
		OpenLink: func(link string) bool { opened = append(opened, link); return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 480, 200)
	defer tt.Close()
	term.Feed([]byte("\x1b]8;;https://example.com/real\x1b\\/tmp/other.png\x1b]8;;\x1b\\\r\n/tmp/plain.png"))
	tt.Frame()
	v := term.v
	for row, want := range []string{"https://example.com/real", "the text"} {
		opened = nil
		p := ui.Point{X: float32(v.ox+3*v.cellW) / v.scale, Y: (float32(v.oy) + (float32(row)+0.5)*float32(v.cellH)) / v.scale}
		tt.HoldModifiers(ui.Cmd)
		tt.MoveTo(p)
		tt.Press(p.X, p.Y)
		tt.Release(p.X, p.Y)
		tt.Frame()
		if !slices.Equal(opened, []string{want}) {
			t.Errorf("row %d opened %q, want %q", row, opened, want)
		}
	}
	if !slices.Contains(seen, "https://example.com/real") || !slices.Contains(seen, "") {
		t.Errorf("told %q", seen)
	}
	if kept.Hyperlink(3, 0) != "" {
		t.Error("a screen kept after the call still answers")
	}
}
