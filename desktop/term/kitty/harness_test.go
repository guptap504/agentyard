// Package kitty checks MyGo's terminal against the kitty graphics protocol
// (https://sw.kovidgoyal.net/kitty/graphics-protocol/), on the pixels its
// headless renderer paints and the bytes a program gets back.
//
//	go test ./term/kitty -run TestDirect     into the terminal's Conn
//	go test ./term/kitty -run TestRex        through term and a throwaway Rex server
//	                                         (skipped without a rex binary)
//	KITTY_CASE=regexp                        only these cases
//	KITTY_OUT=dir                            a PNG per failed case, results-*.json
//	KITTY_REX=path                           the rex binary (else PATH)
package kitty

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type RGB [3]uint8

var (
	bg      = RGB{16, 24, 32} // term's own through Rex
	red     = RGB{255, 0, 0}
	green   = RGB{0, 255, 0}
	blue    = RGB{0, 0, 255}
	yellow  = RGB{255, 255, 0}
	magenta = RGB{255, 0, 255}
	cyan    = RGB{0, 255, 255}
	white   = RGB{255, 255, 255}
)

func theme() *terminal.Theme {
	th := *terminal.DarkTheme()
	th.Background = style.RGB(bg[0], bg[1], bg[2])
	th.Foreground = style.RGB(200, 200, 200)
	return &th
}

// wire is what connects the terminal under test: out are the bytes of the
// program for it, and it answers with Write.
type wire struct {
	r   *io.PipeReader
	w   *io.PipeWriter
	mu  sync.Mutex
	in  bytes.Buffer // what the terminal wrote
	tap bytes.Buffer // what the terminal was sent
	// size
	cols, rows, cw, ch int
	sized              chan struct{}
	once               sync.Once
}

func newWire() *wire {
	r, w := io.Pipe()
	return &wire{r: r, w: w, sized: make(chan struct{})}
}
func (c *wire) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *wire) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.in.Write(p)
	c.mu.Unlock()
	return len(p), nil
}
func (c *wire) Close() error { return c.w.Close() }
func (c *wire) ResizePixels(cols, rows, cw, ch int) error {
	c.mu.Lock()
	c.cols, c.rows, c.cw, c.ch = cols, rows, cw, ch
	c.mu.Unlock()
	c.once.Do(func() { close(c.sized) })
	return nil
}
func (c *wire) feed(b []byte) {
	c.mu.Lock()
	c.tap.Write(b)
	c.mu.Unlock()
	c.w.Write(b)
}

// shown is the terminal under test: the plugin's, or term's on Rex.
type shown interface{ Title() string }

// H is a case's terminal, view and program.
type H struct {
	t      testing.TB
	path   string // direct or rex
	term   shown
	wire   *wire
	tt     *ui.Tester
	rex    *rexSession // nil when direct
	cw, ch int
	ox, oy int
	mark   int
	sent   bytes.Buffer // the program's bytes
	got    []byte       // program-side input not yet taken by Reply
	img    *image.RGBA
	fails  []string
	limit  int64

	closeTerm func()
	settled   func() // takes the view's size, of a terminal on Rex
}

var fill = style.Of(style.Width(style.Fill), style.Height(style.Fill))

const gridW, gridH = 480, 320 // DIPs

func (h *H) open() {
	h.wire = newWire()
	term, err := terminal.New(terminal.Options{Conn: h.wire, Theme: theme(), NoBlink: true, NoExitMessage: true,
		ImageLimit: h.limit, Font: terminal.Font{Size: 13}})
	if err != nil {
		h.t.Fatal(err)
	}
	h.term = term
	h.closeTerm = func() { term.Close() }
	h.view(func() { terminal.View(term).Style(fill) })
}

func (h *H) view(v func()) {
	h.tt = ui.NewTester(v, gridW, gridH)
	h.tt.Frame()
	h.tt.Frame()
	<-h.wire.sized
	h.cw, h.ch = h.wire.cw, h.wire.ch
}

// calibrate finds the grid's origin: a cell of a color of its own.
func (h *H) calibrate() {
	h.Send("\x1b[?25l\x1b[H\x1b[48;2;1;254;3m \x1b[0m\x1b[H")
	im := h.Shot()
	for range 100 { // term shows the old picture until a resize is redrawn
		if h.rex == nil || slices.Contains(chunk(im.Pix), [4]byte{1, 254, 3, 255}) {
			break
		}
		time.Sleep(5 * time.Millisecond)
		h.img = nil
		h.tt.Frame()
		im = h.Shot()
	}
	for y := range im.Rect.Dy() {
		for x := range im.Rect.Dx() {
			if c := im.RGBAAt(x, y); c.R == 1 && c.G == 254 && c.B == 3 {
				h.ox, h.oy = x, y
				h.Send("\x1b[2J\x1b[H")
				h.Reply()
				return
			}
		}
	}
	savePNG("calibrate", im)
	h.t.Fatal("no calibration cell")
}

func chunk(b []byte) [][4]byte {
	out := make([][4]byte, len(b)/4)
	for i := range out {
		out[i] = [4]byte(b[4*i:])
	}
	return out
}

func (h *H) close() {
	h.closeTerm()
	if h.rex != nil {
		h.rex.close()
	}
}

// Send writes s as the program does, and waits until the terminal took it
// and the program has its answers: the title says the first, the answer to
// DSR 5 the second.
func (h *H) Send(s string) {
	h.t.Helper()
	h.sent.WriteString(s)
	h.mark++
	mark := fmt.Sprintf("mk%d", h.mark)
	h.program([]byte(s + "\x1b]2;" + mark + "\x07\x1b[5n"))
	h.wait("the terminal's title "+mark, func() bool { return h.term.Title() == mark })
	h.wait("the DSR answer", func() bool {
		b := h.programIn()
		i := bytes.Index(b, []byte("\x1b[0n"))
		if i < 0 {
			return false
		}
		h.got = append(h.got, b[:i]...)
		h.programTake(i + 4)
		return true
	})
	h.img = nil
}

func (h *H) wait(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			h.Errorf("waited 5 s for %s", what)
			panic(giveUp{})
		}
	}
}

type giveUp struct{}

func (h *H) program(b []byte) {
	if h.rex != nil {
		h.rex.program(b)
		return
	}
	h.wire.feed(b)
}

func (h *H) programIn() []byte {
	if h.rex != nil {
		return h.rex.programIn()
	}
	h.wire.mu.Lock()
	defer h.wire.mu.Unlock()
	return append([]byte(nil), h.wire.in.Bytes()...)
}

func (h *H) programTake(n int) {
	if h.rex != nil {
		h.rex.take(n)
		return
	}
	h.wire.mu.Lock()
	h.wire.in.Next(n)
	h.wire.mu.Unlock()
}

var apcG = regexp.MustCompile(`\x1b_G([^\x1b]*)\x1b\\`)

// Raw is everything the program got since the last Raw or Reply.
func (h *H) Raw() string { s := string(h.got); h.got = nil; return s }

// Reply is the graphics answers since the last one, without their framing,
// joined with "|".
func (h *H) Reply() string {
	var out []string
	for _, m := range apcG.FindAllStringSubmatch(h.Raw(), -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, "|")
}

// WantReply checks the graphics answers are exactly want.
func (h *H) WantReply(want string) {
	h.t.Helper()
	if got := h.Reply(); got != want {
		h.Errorf("reply %q, want %q", got, want)
	}
}

// WantCode checks for one answer with keys and an error code (or OK).
func (h *H) WantCode(keys, code string) {
	h.t.Helper()
	got := h.Reply()
	k, m, _ := strings.Cut(got, ";")
	if k != keys || !(m == code || strings.HasPrefix(m, code+":")) {
		h.Errorf("reply %q, want %s;%s", got, keys, code)
	}
}

func (h *H) Errorf(f string, a ...any) {
	h.t.Helper()
	h.fails = append(h.fails, fmt.Sprintf(f, a...))
	h.t.Errorf(f, a...)
}

// Shot is the window as it shows now.
func (h *H) Shot() *image.RGBA {
	if h.img == nil {
		h.tt.Frame()
		h.tt.Frame()
		h.img = h.tt.Image()
	}
	return h.img
}

// Advance moves the window's clock on.
func (h *H) Advance(d time.Duration) { h.tt.Advance(d); h.img = nil }

// At is the pixel dx, dy from the top left of cell col, row.
func (h *H) At(col, row, dx, dy int) RGB {
	c := h.Shot().RGBAAt(h.ox+col*h.cw+dx, h.oy+row*h.ch+dy)
	return RGB{c.R, c.G, c.B}
}

// Mid is the middle pixel of a cell.
func (h *H) Mid(col, row int) RGB { return h.At(col, row, h.cw/2, h.ch/2) }

func near(a, b RGB, tol int) bool {
	for i := range a {
		if d := int(a[i]) - int(b[i]); d > tol || d < -tol {
			return false
		}
	}
	return true
}

func (h *H) WantAt(col, row, dx, dy int, want RGB, why string) {
	h.t.Helper()
	if got := h.At(col, row, dx, dy); !near(got, want, 3) {
		h.Errorf("%s: cell %d,%d+%d,%d is %v, want %v", why, col, row, dx, dy, got, want)
	}
}

// Want checks the middle of a cell.
func (h *H) Want(col, row int, want RGB, why string) {
	h.t.Helper()
	h.WantAt(col, row, h.cw/2, h.ch/2, want, why)
}

// WantBox checks that the pixels of color c, within the grid, are the box
// x, y, w, h in pixels from the grid's origin (each side within tol).
func (h *H) WantBox(c RGB, x, y, w, ht, tol int, why string) {
	h.t.Helper()
	gx, gy, gw, gh, n := h.Box(c)
	abs := func(a int) int { return max(a, -a) }
	if n == 0 || abs(gx-x) > tol || abs(gy-y) > tol || abs(gx+gw-x-w) > tol || abs(gy+gh-y-ht) > tol {
		h.Errorf("%s: %v covers %d×%d at %d,%d (%d px), want %d×%d at %d,%d", why, c, gw, gh, gx, gy, n, w, ht, x, y)
	} else if n < (gw-2*tol)*(gh-2*tol) {
		h.Errorf("%s: %v is not solid: %d of %d px", why, c, n, gw*gh)
	}
}

func (h *H) Box(c RGB) (x, y, w, ht, n int) {
	im := h.Shot()
	x0, y0, x1, y1 := 1<<30, 1<<30, -1, -1
	for py := range im.Rect.Dy() {
		for px := range im.Rect.Dx() {
			p := im.RGBAAt(px, py)
			if near(RGB{p.R, p.G, p.B}, c, 3) {
				n++
				x0, y0, x1, y1 = min(x0, px), min(y0, py), max(x1, px), max(y1, py)
			}
		}
	}
	if n == 0 {
		return 0, 0, 0, 0, 0
	}
	return x0 - h.ox, y0 - h.oy, x1 - x0 + 1, y1 - y0 + 1, n
}

func savePNG(name string, im image.Image) string {
	dir := os.Getenv("KITTY_OUT")
	if dir == "" {
		return ""
	}
	os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(name, "_")+".png")
	if f, err := os.Create(p); err == nil {
		png.Encode(f, im)
		f.Close()
	}
	return p
}

type result struct {
	Group, Name string
	Pass        bool
	Fails       []string `json:",omitempty"`
	// Through Rex: the graphics commands the program sent, and those Rex's
	// stream had, where they differ.
	Bytes string `json:",omitempty"`
}

// runCases runs the cases. Those in known fail for a reason of Ghostty's or
// Rex's: one that passes is taken out of the list, one more is a bug.
func runCases(t *testing.T, path string, known map[string]string, start func(t testing.TB, h *H)) {
	only := regexp.MustCompile(os.Getenv("KITTY_CASE"))
	var results []result
	for _, c := range cases {
		if !only.MatchString(c.group + "/" + c.name) {
			continue
		}
		t.Run(c.group+"/"+c.name, func(t *testing.T) {
			h := &H{t: t, path: path, limit: c.limit}
			why, isKnown := known[c.group+"/"+c.name]
			if isKnown {
				h.t = &silentTB{TB: t}
				defer func() {
					if t.Skipped() {
						return // this system can't run it
					}
					if len(h.fails) == 0 {
						t.Errorf("it passes now: take it out of the known failures (%s)", why)
					} else {
						t.Skipf("known: %s: %s", why, strings.Join(h.fails, "; "))
					}
				}()
			}
			start(t, h)
			defer h.close()
			func() {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(giveUp); !ok {
							panic(r)
						}
					}
				}()
				h.calibrate()
				h.sent.Reset()
				h.wire.mu.Lock()
				h.wire.tap.Reset()
				h.wire.mu.Unlock()
				c.fn(h)
			}()
			r := result{Group: c.group, Name: c.name, Pass: len(h.fails) == 0, Fails: h.fails}
			if h.rex != nil {
				r.Bytes = h.diffAPC()
				if !r.Pass {
					t.Logf("bytes: %s", r.Bytes)
				}
			}
			results = append(results, r)
			if !r.Pass || os.Getenv("KITTY_ALL") != "" {
				savePNG(path+"-"+c.group+"-"+c.name, h.Shot())
			}
		})
	}
	if dir := os.Getenv("KITTY_OUT"); dir != "" {
		b, _ := json.MarshalIndent(results, "", " ")
		os.WriteFile(filepath.Join(dir, "results-"+path+".json"), b, 0o644)
	}
	n := 0
	for _, r := range results {
		if r.Pass {
			n++
		}
	}
	t.Logf("%s: %d of %d cases pass, %d known not to", path, n, len(results), len(known))
}

// diffAPC compares the graphics commands the program sent with those in
// the stream the terminal got.
func (h *H) diffAPC() string {
	h.wire.mu.Lock()
	tap := append([]byte(nil), h.wire.tap.Bytes()...)
	h.wire.mu.Unlock()
	a, b := apcG.FindAllString(h.sent.String(), -1), apcG.FindAllString(string(tap), -1)
	if strings.Join(a, "") == strings.Join(b, "") {
		return "passed unchanged"
	}
	cut := func(s []string) string {
		var out []string
		for _, x := range s {
			out = append(out, fmt.Sprintf("%.90q", x))
		}
		return strings.Join(out, " ")
	}
	return "sent " + cut(a) + " / stream has " + cut(b)
}

// TestDirect runs the cases into the terminal itself.
func TestDirect(t *testing.T) {
	runCases(t, "direct", knownDirect, func(t testing.TB, h *H) { h.open() })
}

// TestChecksCanFail runs a case with expectations that are wrong on purpose:
// it passes only when the checks report them.
func TestChecksCanFail(t *testing.T) {
	probe := &silentTB{TB: t}
	h := &H{t: probe, path: "direct"}
	h.open()
	defer h.close()
	h.calibrate()
	h.Send(at(2, 1) + gfx("a=T,f=24,i=7,"+wh(2*h.cw, h.ch), solid3(2*h.cw, h.ch, red)))
	h.Want(2, 1, blue, "broken on purpose: a red image wanted blue")
	h.WantBox(red, 0, 0, h.cw, h.ch, 1, "broken on purpose: wrong box")
	h.WantReply("i=7;ENOENT")
	if len(h.fails) != 3 {
		t.Fatalf("%d of 3 broken expectations were reported", len(h.fails))
	}
	for _, f := range h.fails {
		t.Logf("reported, as it should: %s", f)
	}
}

type silentTB struct{ testing.TB }

func (silentTB) Errorf(string, ...any) {}
