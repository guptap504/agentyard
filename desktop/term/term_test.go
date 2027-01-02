package term

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// red is an image of red pixels over 4×2 cells.
const red = "\x1b_Ga=T,f=24,s=1,v=1,i=7,c=4,r=2,q=2;/wAA\x1b\\"

func reds(im *image.RGBA) int {
	n := 0
	for i := 0; i < len(im.Pix); i += 4 {
		if im.Pix[i] > 250 && im.Pix[i+1] < 5 && im.Pix[i+2] < 5 {
			n++
		}
	}
	return n
}

func same(a, b *image.RGBA) bool { return a.Rect == b.Rect && string(a.Pix) == string(b.Pix) }

func TestReconnectKeepsEverything(t *testing.T) {
	quick(t)
	for _, vt := range []bool{false, true} {
		t.Run(map[bool]string{false: "snapshot", true: "as VT"}[vt], func(t *testing.T) {
			f := newFake(t)
			f.noSnap = vt
			for i := range 200 {
				f.src.Feed(fmt.Appendf(nil, "line %d\r\n", i))
			}
			r := start(t, f, nil)
			r.live()
			f.program(red + "\x1b]2;a title\x1b\\\x1b[?2004h\x1b[?1hprompt> \x1b[?25l")
			before := r.image()
			if reds(before) == 0 {
				t.Fatal("no image to begin with")
			}
			f.setRefuse(errors.New("the machine sleeps"))
			f.drop()
			r.wait("a few tries", func() bool { return get(f, func() int { return f.attaches }) > 3 })
			if r.State() != Retrying {
				t.Errorf("state %v", r.State())
			}
			if !same(before, r.image()) {
				t.Error("what it showed didn't stay while it was away")
			}
			r.Paste("typed blind")
			f.program("and more")
			f.setRefuse(nil)
			r.live()
			r.wait("its text, a moment after", func() bool { return strings.Contains(r.Text(), "prompt> and more") })
			after := r.image()
			if !strings.Contains(r.Text(), "line 0\n") || !strings.Contains(r.Text(), "prompt> and more") {
				t.Errorf("text %q", r.Text())
			}
			if got := r.quiet(); got != "" {
				t.Errorf("the program got %q", got)
			}
			r.tt.Key(0, ui.KeyUp)
			r.Paste("x")
			if got := r.sent("\x1b[201~"); got != "\x1bOA\x1b[200~x\x1b[201~" {
				t.Errorf("the modes are lost: %q", got)
			}
			if !vt { // Rex's VT has no images and no title
				if n := reds(after); n != reds(before) {
					t.Errorf("the image has %d pixels, had %d", n, reds(before))
				}
				if r.Title() != "a title" {
					t.Errorf("title %q", r.Title())
				}
			}
			if s := r.sawStates(); s[0] != Live || s[1] != Retrying || s[len(s)-1] != Live {
				t.Errorf("states %v", s)
			}
		})
	}
}

// Reading the history, a reconnect leaves it where it is.
func TestReconnectKeepsPlace(t *testing.T) {
	quick(t)
	f := newFake(t)
	for i := range 500 {
		f.src.Feed(fmt.Appendf(nil, "line %d\r\n", i))
	}
	r := start(t, f, nil)
	r.live()
	r.term.ScrollToRow(100)
	r.frame()
	row := r.term.RowText(0)
	f.drop()
	r.wait("another attach", func() bool { return get(f, func() int { return f.attaches }) == 2 && r.State() == Live })
	r.frame()
	if got := r.term.RowText(0); got != row || !strings.HasPrefix(row, "line 100") {
		t.Errorf("reading %q, now %q", row, got)
	}
}

func TestBackoffGrows(t *testing.T) {
	quick(t)
	f := newFake(t)
	f.refuse = errors.New("no")
	start(t, f, nil)
	time.Sleep(300 * time.Millisecond) // 5, 10, 20, then 40 ms apart
	if n := get(f, func() int { return f.attaches }); n < 4 || n > 11 {
		t.Errorf("%d attaches in 300 ms", n)
	}
}

func TestEnds(t *testing.T) {
	quick(t)
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	f.program("\x1b[?1049h\x1b[?1002h\x1b[?1006hfull screen")
	f.finish(result{res: rexattach.Result{Closed: true, Reason: "the program exited (code 0)"}})
	r.wait("the end", func() bool { return r.State() == Ended })
	time.Sleep(60 * time.Millisecond)
	if n := get(f, func() int { return f.attaches }); n != 1 {
		t.Errorf("%d attaches: it attached to what's over", n)
	}
	if r.term.Viewport().Alt {
		t.Error("the ended program's full screen stays")
	}
	r.show.Set(false)
	r.frame()
	r.show.Set(true) // looked at again, it tries again
	r.live()
	// A window that's gone is waited for, then over.
	f.setRefuse(rexattach.GoneError("the session has no window \"w\"\x1b[2J"))
	f.drop()
	start := time.Now()
	r.wait("the end", func() bool { return r.State() == Ended })
	if d := time.Since(start); d < goneWait {
		t.Errorf("over after %v", d)
	}
	r.frame()
	if !strings.Contains(r.Text(), "has no window") {
		t.Errorf("no word of why: %q", r.Text())
	}
}

// Off screen a terminal neither holds nor sizes its window, writes no
// clipboard, and goes on following it.
func TestHidden(t *testing.T) {
	quick(t)
	f := newFake(t)
	copies := 0
	r := start(t, f, func(o *Options) { o.OnCopy = func() { copies++ } })
	r.live()
	copyIt := func(s string) string {
		return "\x1b]52;c;" + map[string]string{"one": "b25l", "two": "dHdv", "three": "dGhyZWU="}[s] + "\x1b\\"
	}
	f.program(copyIt("one"))
	r.wait("the copy", func() bool { return r.tt.Clipboard() == "one" })
	r.show.Set(false)
	r.frame()
	r.wait("the window let go", func() bool {
		return slices.Equal(get(f, func() []bool { return slices.Clone(f.held) }), []bool{true, false})
	})
	f.program("while away" + copyIt("two"))
	sizes := get(f, func() int { return len(f.sizes) })
	f.drop()
	r.wait("another attach", func() bool { return get(f, func() int { return f.attaches }) == 2 && r.State() == Live })
	if n := get(f, func() int { return len(f.sizes) }); n != sizes {
		t.Error("attached again off screen, it sized the window")
	}
	// Another client gives the window its size: the grid follows.
	f.mu.Lock()
	f.src.Resize(50, 11)
	f.o.Resize(50, 11)
	f.mu.Unlock()
	if c, rows := r.term.Size(); c != 50 || rows != 11 {
		t.Errorf("the grid is %d×%d", c, rows)
	}
	r.show.Set(true)
	r.frame()
	r.wait("the window held again, at the view's size", func() bool {
		c, _ := r.term.Size()
		return c > 60 && slices.Equal(get(f, func() []bool { return slices.Clone(f.held) }), []bool{true, false, true})
	})
	r.frame()
	if got := r.tt.Clipboard(); got != "one" {
		t.Errorf("a copy made off screen reached the clipboard: %q", got)
	}
	if !strings.Contains(r.Text(), "while away") {
		t.Error("output off screen is lost")
	}
	f.program(copyIt("three"))
	r.wait("a copy on screen", func() bool { return r.tt.Clipboard() == "three" })
	if copies != 2 {
		t.Errorf("told of %d copies, want the two made on screen", copies)
	}
	// On screen, but with the app behind another.
	r.SetFront(false)
	f.program(copyIt("one") + "from behind")
	r.wait("the output", func() bool { return strings.Contains(r.Text(), "from behind") })
	r.SetFront(true)
	r.frame()
	if got := r.tt.Clipboard(); got != "three" || copies != 2 {
		t.Errorf("a copy made behind another app reached the clipboard: %q", got)
	}
}

// An app that keeps its view, hidden, says so with SetShown; the view made
// anew, as for a window opened again, doesn't take the window back.
func TestHiddenView(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	held := func() []bool { return get(f, func() []bool { return slices.Clone(f.held) }) }
	r.SetShown(false)
	r.wait("the window let go", func() bool { return slices.Equal(held(), []bool{true, false}) })
	// (This one is still drawn, to see that nothing reads its screen.)
	still := r.image()
	f.program("\x1b[Hprinted unseen")
	r.wait("the output", func() bool { return strings.Contains(r.Text(), "printed unseen") })
	r.frame()
	if !same(still, r.image()) {
		t.Error("a hidden view follows its program")
	}
	r.show.Set(false)
	r.frame()
	r.show.Set(true)
	r.frame()
	time.Sleep(50 * time.Millisecond)
	if h := held(); len(h) != 2 {
		t.Errorf("a hidden view held the window: %v", h)
	}
	r.SetShown(true)
	r.wait("the window held again", func() bool { return slices.Equal(held(), []bool{true, false, true}) })
	r.frame()
	if same(still, r.image()) {
		t.Error("shown again, it doesn't show what was printed meanwhile")
	}
}

func TestResizeSettles(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	f.program("\x1b[?25l\x1b[H\x1b[2Jbefore")
	r.frame()
	n := get(f, func() int { return len(f.sizes) })
	for w := float32(630); w > 500; w -= 10 { // a sidebar sliding in
		r.tt.Resize(w, 400)
		r.frame()
		time.Sleep(5 * time.Millisecond)
	}
	held := r.tt.Image()
	r.wait("the new size", func() bool { return get(f, func() int { return len(f.sizes) }) > n })
	f.program("\x1b[2J\x1b[H") // the redraw begins
	if !same(held, r.image()) {
		t.Error("the view didn't wait for the redraw")
	}
	f.program("after")
	r.wait("the redraw", func() bool { return !same(held, r.image()) })
	time.Sleep(2 * settleWait)
	if got := get(f, func() int { return len(f.sizes) }); got != n+1 {
		t.Errorf("the window was resized %d times", got-n)
	}
	if cw, ch := f.opts().CellSize(); cw < 5 || ch < 10 {
		t.Errorf("a cell is %d×%d pixels", cw, ch)
	}
}

func TestKeys(t *testing.T) {
	f := newFake(t)
	var app []ui.Key
	r := start(t, f, func(o *Options) {
		o.AppKey = func(mods ui.Modifiers, key ui.Key) bool {
			if key != ui.KeyF || mods == 0 {
				return false
			}
			app = append(app, key)
			return true
		}
	})
	r.live()
	press := func(mods ui.Modifiers, key ui.Key) { r.tt.Key(mods, key); r.frame() }
	want := func(what, seq string) {
		t.Helper()
		if got := r.quiet(); got != seq {
			t.Errorf("%s sent %q, want %q", what, got, seq)
		}
	}
	press(ui.Cmd, ui.KeyF)
	press(ui.Ctrl, ui.KeyF)
	want("the app's keys", "")
	if len(app) != 2 {
		t.Errorf("the app got %v", app)
	}
	press(0, ui.KeyEnter)
	want("Enter", "\r")
	press(ui.Shift, ui.KeyEnter)
	want("Shift+Enter", "\x1b\r")
	press(0, ui.KeyTab)
	want("Tab", "\t")
	press(ui.Shift, ui.KeyTab)
	want("Shift+Tab", "\x1b[Z")
	press(ui.Ctrl, ui.KeyC)
	want("Ctrl+C", "\x03")
	press(0, ui.KeyEscape)
	want("Esc", "\x1b")
	press(0, ui.KeyF10)
	want("F10", "\x1b[21~")
	r.tt.Type("é")
	want("é", "é")
	if runtime.GOOS == "darwin" {
		press(ui.Alt, ui.KeyA)
		want("Option+A", "\x1ba")
		press(ui.Cmd, ui.KeyT)
		want("a ⌘ key", "")
	}
	f.program("\x1b[>1u")
	press(ui.Shift, ui.KeyEnter)
	want("Shift+Enter with the kitty keyboard protocol", "\x1b[13;2u")
	f.program("\x1b[<u")
	press(ui.Shift, ui.KeyEnter)
	want("Shift+Enter after it", "\x1b\r")
}

func TestClipboardKeys(t *testing.T) {
	if ks := keybinds("windows"); !ks[0].Performable || ks[0].Key != ui.KeyC || ks[0].Mods != ui.Ctrl|ui.Shift {
		t.Errorf("Ctrl+Shift+C is %+v", ks[0])
	}
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	f.program("\x1b[H\x1b[2J\x1b[?2004hhello")
	r.frame()
	mods := ui.Ctrl | ui.Shift
	if runtime.GOOS == "darwin" {
		mods = ui.Cmd
	} else {
		// With nothing selected it's the program's: a key of its own for one
		// that has the kitty keyboard protocol, and nothing for others, which
		// it must not interrupt as Ctrl+C.
		r.tt.Key(mods, ui.KeyC)
		if got := r.quiet(); got != "" {
			t.Errorf("Ctrl+Shift+C with nothing selected sent %q", got)
		}
		f.program("\x1b[>1u")
		r.frame()
		r.tt.Key(mods, ui.KeyC)
		if got := r.quiet(); got != "\x1b[99;6u" {
			t.Errorf("Ctrl+Shift+C with the kitty keyboard protocol sent %q", got)
		}
		f.program("\x1b[<u")
		r.frame()
	}
	for range 2 { // the word
		r.tt.Press(ui.Point{X: 20, Y: 12}, 0)
		r.tt.Release(ui.Point{X: 20, Y: 12})
	}
	r.frame()
	if got := r.Selection(); got != "hello" {
		t.Fatalf("selected %q", got)
	}
	r.tt.Key(mods, ui.KeyC)
	r.frame()
	if got := r.tt.Clipboard(); got != "hello" {
		t.Errorf("copied %q", got)
	}
	r.tt.SetClipboard("two\nlines")
	r.tt.Key(mods, ui.KeyV)
	if got := r.sent("\x1b[201~"); got != "\x1b[200~two\nlines\x1b[201~" && got != "\x1b[200~two\rlines\x1b[201~" {
		t.Errorf("pasted %q", got)
	}
	// An image alone: an empty paste, which has agents read it themselves.
	r.tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("png")))))
	r.tt.Key(mods, ui.KeyV)
	if got := r.sent("\x1b[201~"); got != "\x1b[200~\x1b[201~" {
		t.Errorf("an image pasted %q", got)
	}
}

// Rex answers programs, not this terminal; a program may not read the
// clipboard.
func TestNoAnswers(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	r.tt.SetClipboard("secret")
	f.program("\x1b[c\x1b[6n\x1b[5n\x1b[?u\x1b[>q\x1b[14t\x1b[18t\x1b]11;?\x1b\\\x1b]52;c;?\x07\x1b]5522;type=read;dGV4dC9wbGFpbg==\x1b\\\x1b_Gi=1,a=q,s=1,v=1;AAAA\x1b\\\x1b[?2031h\x1b[?2048h\x1bP$qm\x1b\\")
	r.SetTheme(false)
	r.tt.Resize(500, 300)
	r.frame()
	time.Sleep(2 * settleWait)
	if got := r.quiet(); got != "" {
		t.Errorf("answered %q", got)
	}
	f.program("\x1b[?1004h")
	r.tt.SetFocused(false)
	r.frame()
	r.sent("\x1b[O") // what isn't an answer goes
}

func TestTheme(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	corner := func() style.Color {
		im := r.image()
		c := im.RGBAAt(im.Rect.Dx()-20, im.Rect.Dy()-10)
		return style.RGB(c.R, c.G, c.B)
	}
	if got := corner(); got != style.Hex("#0b0b0e") {
		t.Errorf("dark is %v", got)
	}
	// A light gray and a pale yellow a dark theme's program prints.
	f.program("\x1b[?25l\x1b[H\x1b[2J\x1b[48;2;255;255;255m\x1b[38;2;240;240;200m█████\x1b[m \x1b[93m████\x1b[m")
	r.SetTheme(false)
	r.wait("Rex to have the colors", func() bool {
		return slices.Equal(get(f, func() []string { return slices.Clone(f.themes) }), []string{"dark", "light"})
	})
	if got := corner(); got != style.Hex("#ffffff") {
		t.Errorf("light is %v", got)
	}
	f.drop()
	r.wait("another attach", func() bool { return len(get(f, func() []string { return f.themes })) == 3 })
	if got := get(f, func() string { return f.themes[2] }); got != "light" {
		t.Errorf("attached again with the %s colors", got)
	}
	th := rexTheme(false)
	if th.Background != "#ffffff" || th.Scheme != "light" || len(th.Palette) != 16 || th.Palette[1] != "1=#c4302b" {
		t.Errorf("Rex's light theme %+v", th)
	}
}

// lum is a color's relative luminance (WCAG).
func lum(c style.Color) float64 {
	f := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*f(c.R) + 0.7152*f(c.G) + 0.0722*f(c.B)
}

// The light palette reads on its background, and the contrast option
// lifts what programs print too light: the darkest pixel of the text says.
func TestLightContrast(t *testing.T) {
	th := viewTheme(false)
	for i, c := range th.Palette {
		if r := (lum(th.Background) + 0.05) / (lum(c) + 0.05); r < 3 {
			t.Errorf("%s is %.2f:1", ansi[i], r)
		}
	}
	f := newFake(t)
	r := start(t, f, func(o *Options) { o.Dark = false })
	r.live()
	f.program("\x1b[?25l\x1b[H\x1b[2J\x1b[38;2;235;235;235mMMMMMMMM")
	im, darkest := r.image(), 1.0
	for y := range im.Rect.Dy() {
		for x := range im.Rect.Dx() / 2 {
			c := im.RGBAAt(x, y)
			darkest = min(darkest, lum(style.RGB(c.R, c.G, c.B)))
		}
	}
	if ratio := 1.05 / (darkest + 0.05); ratio < 2.8 {
		t.Errorf("light gray text is %.2f:1 on white", ratio)
	}
}

// ⏺ and its like are text in the text's color, not emoji; an emoji stays one.
func TestSymbolsAreText(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	// Each row's pixels summed: gray text's edges are in color with
	// Windows' ClearType, and the colors of one edge make up for the other's.
	colored := func(s string) (drawn, color int) {
		f.program("\x1b[?25l\x1b[H\x1b[2J\x1b[38;2;200;200;200m" + s)
		im := r.image()
		for y := range im.Rect.Dy() {
			var sum [3]int
			n := 0
			for x := range im.Rect.Dx() {
				p := im.Pix[im.PixOffset(x, y):]
				if max(p[0], p[1], p[2]) > 30 {
					n++
					for i := range sum {
						sum[i] += int(p[i])
					}
				}
			}
			drawn += n
			if top := max(sum[0], sum[1], sum[2]); top-min(sum[0], sum[1], sum[2]) > top/4 {
				color += n
			}
		}
		return drawn, color
	}
	for _, s := range []string{"⏺", "⏸", "▶", "✔", "⚠", "✳", "❤", "☀"} {
		if d, c := colored(s); d < 8 || c > 0 {
			t.Errorf("%s: %d pixels, %d in color", s, d, c)
		}
	}
	if runtime.GOOS == "darwin" { // the emoji font is always there
		if _, c := colored("🎉"); c < 20 {
			t.Errorf("an emoji has %d pixels in color: the check sees none", c)
		}
	}
}

func TestNerdFont(t *testing.T) {
	d := t.TempDir()
	if got := findNerdFont([]string{d, "/nowhere"}); got != "" {
		t.Errorf("found %q", got)
	}
	for _, n := range []string{"Arial.ttf", "HackNerdFont-Regular.ttf", "HackNerdFontMono-Regular.ttf", "HackNerdFontMono-Bold.ttf", "sub/SymbolsNerdFontMono-Regular.ttf"} {
		os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		os.WriteFile(filepath.Join(d, n), nil, 0o644)
	}
	if got := findNerdFont([]string{d}); filepath.Base(got) != "SymbolsNerdFontMono-Regular.ttf" {
		t.Errorf("found %q", got)
	}
	os.RemoveAll(filepath.Join(d, "sub"))
	if got := findNerdFont([]string{d}); filepath.Base(got) != "HackNerdFontMono-Regular.ttf" {
		t.Errorf("found %q", got)
	}
}

// The menu of a right click tells which link it's on, with no key held.
func TestMenuLink(t *testing.T) {
	f := newFake(t)
	var got []string
	r := start(t, f, func(o *Options) { o.ContextMenu = func(_ *ui.Menu, l Link) { got = append(got, l.Text) } })
	r.live()
	at := func(text string, p ui.Point) string {
		f.program("\x1b[H\x1b[2J" + text)
		r.frame()
		got = nil
		r.tt.MoveTo(p)
		r.tt.RightClickAt(p)
		r.frame()
		r.tt.CloseMenu()
		return strings.Join(got, " ")
	}
	on, off := ui.Point{X: 60, Y: 12}, ui.Point{X: 60, Y: 90}
	for _, c := range []struct {
		text string
		p    ui.Point
		want string
	}{
		{"see https://example.com/a?b=1 now", on, "https://example.com/a?b=1"},
		{"see https://example.com/a?b=1 now", off, ""},
		{"\x1b]8;;http://localhost:5173/\x1b\\a link here\x1b]8;;\x1b\\", on, "http://localhost:5173/"},
		{"\x1b]8;;file:///etc/passwd\x1b\\a link here\x1b]8;;\x1b\\", on, "file:///etc/passwd"},
		{"src/components/App.tsx:12", on, "src/components/App.tsx:12"},
	} {
		if link := at(c.text, c.p); link != c.want {
			t.Errorf("%q: the menu is told %q, want %q", c.text, link, c.want)
		}
	}
}

func TestLinks(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var links, hovered []string
	r := start(t, f, func(o *Options) {
		o.OnLink = func(l Link) { mu.Lock(); links = append(links, l.Text+" in "+l.Dir); mu.Unlock() }
		o.OnHover = func(l string) { mu.Lock(); hovered = append(hovered, l); mu.Unlock() }
	})
	r.live()
	mod := ui.Ctrl
	if runtime.GOOS == "darwin" {
		mod = ui.Cmd
	}
	click := func(text string, mods ui.Modifiers) string {
		f.program("\x1b[H\x1b[2J" + text)
		r.frame()
		r.quiet()
		links, hovered = nil, nil
		r.tt.HoldModifiers(mods)
		p := ui.Point{X: 60, Y: 12}
		r.tt.MoveTo(p)
		r.frame()
		r.tt.Press(p, mods)
		r.tt.Release(p)
		r.frame()
		r.tt.HoldModifiers(0)
		r.frame()
		return strings.Join(links, " ")
	}
	osc := func(u, text string) string { return "\x1b]8;;" + u + "\x1b\\" + text + "\x1b]8;;\x1b\\" }
	f.program("\x1b]7;file:///srv/app\x1b\\")
	for _, mouse := range []string{"", "\x1b[?1003h\x1b[?1006h"} { // most agents take the mouse
		f.program(mouse)
		for _, c := range []struct{ text, link string }{
			{osc("https://example.com/x?a=1#b", "a link here"), "https://example.com/x?a=1#b"},
			{"see https://example.com/a. Then", "https://example.com/a"},
			{"see (https://example.com/a) x", "https://example.com/a"},
			{osc("mailto:me@example.com", "a link here"), "mailto:me@example.com"},
			{osc("file:///etc/passwd", "a link here"), "file:///etc/passwd"},
			{osc("vscode://file/x", "a link here"), "vscode://file/x"},
			{osc("javascript:alert(1)", "a link here"), "javascript:alert(1)"}, // whoever opens it says no
			// Its address counts, and shows, not what it's called.
			{osc("https://example.com/real", "/tmp/a/b/other.png"), "https://example.com/real"},
			{osc("file:///tmp/real.png", "https://example.com/"), "file:///tmp/real.png"},
			{"in internal/cli/up.go:12:3 x", "internal/cli/up.go:12:3"},
			{"in `/tmp/some folder/a.png` x", "/tmp/some folder/a.png"},
			{"nothing to see here at all", ""},
		} {
			want := c.link
			if want != "" {
				want += " in /srv/app"
			}
			if l := click(c.text, mod); l != want {
				t.Errorf("mouse %q: %q: %q", mouse, c.text, l)
			}
			if c.link != "" && !slices.Contains(hovered, c.link) {
				t.Errorf("%q: under the pointer shows %q", c.text, hovered)
			}
			if got := r.quiet(); c.link != "" && strings.Contains(got, "\x1b[<0;") {
				t.Errorf("%q: the program got the click too: %q", c.text, got)
			}
		}
	}
	if l := click(osc("https://example.com/", "a link here"), 0); l != "" {
		t.Errorf("a plain click opened %q", l)
	}
	if got := r.tt.OpenedURLs(); len(got) != 0 {
		t.Errorf("the system opened %q", got)
	}
}

// With nobody to open it, a link opens nothing: never the system's own way.
func TestLinksWithoutCallbacks(t *testing.T) {
	tm := &Terminal{}
	for _, l := range []string{"https://example.com", "file:///x", "custom:x"} {
		if !tm.open(l) {
			t.Errorf("the system gets %s", l)
		}
	}
}

func TestWheel(t *testing.T) {
	f := newFake(t)
	for i := range 200 {
		f.src.Feed(fmt.Appendf(nil, "line %d\r\n", i))
	}
	r := start(t, f, nil)
	r.live()
	r.frame()
	_, ch := f.opts().CellSize()
	p := ui.Point{X: 100, Y: 100}
	wheel := func(lines float32) string { // a trackpad's, up when negative
		r.tt.Wheel(p, 0, lines*float32(ch), true, 0)
		return r.quiet()
	}
	top := r.term.Viewport().Top
	if got := wheel(-5); got != "" || r.term.Viewport().Top != top-5 {
		t.Errorf("the history: sent %q, moved %d rows", got, r.term.Viewport().Top-top)
	}
	f.program("\x1b[?1049h")
	if got := wheel(-3); got != "\x1b[A\x1b[A\x1b[A" {
		t.Errorf("a full screen without the mouse got %q", got)
	}
	f.program("\x1b[?1h")
	if got := wheel(2); got != "\x1bOB\x1bOB" {
		t.Errorf("with application cursor keys it got %q", got)
	}
	f.program("\x1b[?1002h\x1b[?1006h")
	if got := wheel(4); strings.Count(got, "\x1b[<65;") != 4 || strings.Count(got, "M") != 4 {
		t.Errorf("with the mouse it got %q", got)
	}
	if got := wheel(-0.5) + wheel(-0.5); strings.Count(got, "\x1b[<64;") != 1 {
		t.Errorf("two half lines are %q", got)
	}
}

func TestFind(t *testing.T) {
	f := newFake(t)
	for i := range 300 {
		f.src.Feed(fmt.Appendf(nil, "line %d %s\r\n", i, map[bool]string{true: "Needle"}[i%100 == 0]))
	}
	var last Find
	r := start(t, f, func(o *Options) { o.OnFind = func(f Find) { last = f } })
	r.live()
	r.Find("needle")
	r.wait("the matches", func() bool { return last.Count == 3 && !last.Searching })
	if last.Active != 1 || last.Query != "needle" {
		t.Errorf("%+v", last)
	}
	r.FindNext()
	r.wait("the next", func() bool { return last.Active == 2 })
	if !strings.Contains(visible(r), "line 100 ") {
		t.Error("the match isn't in view")
	}
	r.FindPrevious()
	r.FindPrevious()
	r.wait("around", func() bool { return last.Active == 3 })
	r.EndFind()
	r.wait("the end", func() bool { return last == Find{} })
}

func visible(r *rig) string {
	var b strings.Builder
	for y := range r.term.Viewport().Rows {
		b.WriteString(r.term.RowText(y) + "\n")
	}
	return b.String()
}

func TestTyped(t *testing.T) {
	f := newFake(t)
	var typed bool
	r := start(t, f, func(o *Options) { o.Typed = func([]byte) { typed = true } })
	r.live()
	f.opts().Typed([]byte("x"))
	if !typed {
		t.Error("Typed isn't passed on")
	}
}

func TestTitles(t *testing.T) {
	quick(t)
	f := newFake(t)
	f.src.Feed([]byte("\x1b]2;first\x1b\\"))
	r := start(t, f, nil)
	r.live()
	f.program("\x1b]0;second\x07")
	f.program("\x1b]0;second\x07")
	f.drop()
	r.wait("another attach", func() bool { return get(f, func() int { return f.attaches }) == 2 && r.State() == Live })
	f.program("\x1b]2;\x07")
	r.mu.Lock()
	defer r.mu.Unlock()
	if want := []string{"first", "second", ""}; !slices.Equal(r.titles, want) {
		t.Errorf("titles %q, want %q", r.titles, want)
	}
}

func TestFontSize(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	r.wait("the view's size", func() bool { c, _ := r.term.Size(); return c > 60 })
	was, _ := r.term.Size()
	r.SetFontSize(20)
	r.wait("fewer columns", func() bool { c, _ := r.term.Size(); return c < was })
}

// Files a program names as images are never read from this machine.
func TestImageFilesRefused(t *testing.T) {
	f := newFake(t)
	r := start(t, f, nil)
	r.live()
	p := filepath.Join(t.TempDir(), "tty-graphics-protocol-red.png")
	im := image.NewRGBA(image.Rect(0, 0, 1, 1))
	im.Pix = []byte{255, 0, 0, 255}
	writePNG(t, p, im)
	for _, medium := range []string{"f", "t", "s"} {
		f.program("\x1b[2J\x1b[H\x1b_Ga=T,f=100,c=4,r=2,q=2,t=" + medium + ";" + b64(p) + "\x1b\\")
		if n := reds(r.image()); n != 0 {
			t.Errorf("t=%s shows %d pixels", medium, n)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("t=%s: the file is gone", medium)
		}
	}
	b, _ := os.ReadFile(p)
	f.program("\x1b[2J\x1b[H\x1b_Ga=T,f=100,c=4,r=2,q=2;" + b64(string(b)) + "\x1b\\")
	if reds(r.image()) == 0 {
		t.Error("nor does the same image sent inline: the check sees nothing")
	}
}

func TestTargetIsAskedEachTime(t *testing.T) {
	quick(t)
	f := newFake(t)
	n := 0
	r := start(t, f, func(o *Options) {
		o.Target = func(context.Context) (Target, error) {
			n++
			if n < 3 {
				return Target{}, errors.New("it's starting")
			}
			return Target{Addr: fmt.Sprint("addr", n)}, nil
		}
	})
	r.live()
	if got := f.opts().Addr; got != "addr3" {
		t.Errorf("attached to %q", got)
	}
}

// Closed at any point, nothing is left behind.
func TestCloseAnytime(t *testing.T) {
	quick(t)
	f := newFake(t)
	for i := range 20 {
		tm, err := New(Options{Target: func(context.Context) (Target, error) { return Target{}, nil }, Attach: f.attach})
		if err != nil {
			t.Fatal(err)
		}
		tt := ui.NewTester(func() { tm.View() }, 300, 200)
		if i%2 == 0 {
			tt.Frame()
		}
		time.Sleep(time.Duration(i) * time.Millisecond)
		go tm.SetTheme(false)
		tm.Close()
		tm.Close()
		tt.Frame()
		tt.Close()
		select {
		case <-tm.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("not done")
		}
	}
}

func TestPrintable(t *testing.T) {
	for s, want := range map[string]bool{"": false, "\x1b[2J\x1b[H": false, "\x1b]2;title\x07": false, "\x1bP+q\x1b\\": false, "\r\n": false, "\x1b[1mx": true, "é": true, "\x1b[": false} {
		if printable([]byte(s)) != want {
			t.Errorf("printable(%q) = %v", s, !want)
		}
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func writePNG(t *testing.T, path string, im image.Image) {
	t.Helper()
	w, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := png.Encode(w, im); err != nil {
		t.Fatal(err)
	}
}
