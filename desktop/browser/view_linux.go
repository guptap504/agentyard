package browser

import (
	"fmt"
	"image"
	"os"
	"slices"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// Picture is one in memory that the engine shares.
type Picture = *image.RGBA

// slots is how many pictures of a kind the engine paints in turn. A new one's
// number says in whose place it is.
const slots = 3

// shelf is the pictures that the engine paints, the page's and the list's.
type shelf struct{ pictures [2][slots]picture }

type picture struct {
	number int32
	of     *image.RGBA
	memory []byte // its map
}

func release(file uintptr) {
	if file != 0 {
		_ = unix.Close(int(file))
	}
}

// paper shows one of them.
type paper struct {
	of    *ui.Bitmap
	shows int32 // its number, 0 for none
}

var nothing = image.NewRGBA(image.Rect(0, 0, 1, 1))

func newPaper() paper { return paper{of: ui.NewBitmap(nothing)} }

func (p paper) image() ui.ImageSource { return p.of }

// keep has a picture that's new.
func (v *view) keep(f wire.Frame, given uintptr) {
	if given == 0 {
		return
	}
	defer release(given)
	at := &v.pictures[min(f.Kind, 1)][f.Picture%slots]
	at.free()
	memory, err := mapped(int(given), int(f.Wide), int(f.High))
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentyard: a page's picture:", err)
		return
	}
	*at = picture{f.Picture, &image.RGBA{Pix: memory, Stride: int(f.Wide) * 4, Rect: image.Rect(0, 0, int(f.Wide), int(f.High))}, memory}
}

// mapped is the pixels of a picture. Reading what's past the end of a file
// would end the app, so it has to be one that can't get shorter.
func mapped(file, wide, high int) ([]byte, error) {
	const most = 1 << 15
	if wide <= 0 || high <= 0 || wide > most || high > most {
		return nil, fmt.Errorf("%d by %d pixels", wide, high)
	}
	var is unix.Stat_t
	if err := unix.Fstat(file, &is); err != nil {
		return nil, err
	}
	seals, err := unix.FcntlInt(uintptr(file), unix.F_GET_SEALS, 0)
	if size := wide * high * 4; err != nil || seals&unix.F_SEAL_SHRINK == 0 || is.Size < int64(size) {
		return nil, fmt.Errorf("a file of %d bytes for %d by %d pixels (seals %#x)", is.Size, wide, high, seals)
	}
	return unix.Mmap(file, 0, wide*high*4, unix.PROT_READ, unix.MAP_SHARED)
}

func (p *picture) free() {
	if m := p.memory; m != nil {
		// The window's last frame has it until the next is drawn.
		time.AfterFunc(2*time.Second, func() { _ = unix.Munmap(m) })
	}
	*p = picture{}
}

// put shows the picture of f, if it's here. The engine paints none again that
// it wasn't told is done with.
func (v *view) put(f wire.Frame) (Picture, bool) {
	pic := &v.pictures[f.Kind][f.Picture%slots]
	if pic.of == nil || pic.number != f.Picture || f.Scale == 0 {
		v.done(f.Picture)
		return nil, false
	}
	p := &v.paper[f.Kind]
	p.of.Update(pic.of)
	if p.shows != f.Picture {
		v.done(p.shows)
		p.shows = f.Picture
	}
	return pic.of, true
}

func (v *view) done(number int32) {
	if number != 0 && v.p != nil {
		k := command(wire.Done, 0)
		k.ID = int(number)
		v.p.send(k)
	}
}

func (v *view) wipe(kind int) {
	p := &v.paper[kind]
	if p.shows != 0 {
		p.of.Update(nothing)
		v.done(p.shows)
		p.shows = 0
	}
}

func (v *view) drop() {
	for kind := range v.pictures {
		for i := range v.pictures[kind] {
			v.pictures[kind][i].free()
		}
	}
}

// clock keeps the page's pictures in step with the screen: Chromium's timer
// drifts against it, so the engine is told of a refresh now and then. The window
// is drawn at one, and only while something moves is there any need.
type clock struct {
	beats  int
	last   time.Time
	window ui.Size
}

const often = 30

func (v *view) refresh(seen bool) {
	if seen != v.seen {
		v.seen, v.hz = seen, 0
	}
}

// draws is before the page is drawn, and laid out.
func (v *view) draws() {
	if size := v.c.Size().Peek(); size != v.clock.window {
		if v.clock.window != (ui.Size{}) {
			stretched = time.Now()
		}
		v.clock.window = size
	}
}

func (v *view) drawn() {
	if !v.seen || v.p == nil {
		return
	}
	now := time.Now()
	idle := now.Sub(v.clock.last) > time.Second/2
	v.clock.last = now
	if v.clock.beats++; v.clock.beats < often && !idle && v.hz != 0 {
		return
	}
	v.clock.beats = 0
	hz := int(v.c.RefreshRate() + .5)
	if hz <= 0 {
		hz = 60
	}
	v.pace(hz)
}

// stretched is when a window last changed its size.
var stretched time.Time

// dragged reports whether an edge is dragged, if a size changes: the window's
// own, whose drag nobody tells of but the window's size, or one in it, by the
// mouse's button. Checks say so themselves.
var dragged = func() bool { return time.Since(stretched) < slides || pressing() }

// notch is what CEF has for a wheel's scroll of 1: 120 a notch, of which the app
// makes 50 points.
func notch() float64 { return 120. / 50 }

// swipes: no desktop has a setting that takes two fingers from the browsers.
func swipes() bool { return true }

type drags struct{ files []string }

// takesFiles has files dropped on the page. Which they are is known only as
// they're dropped. Pages don't hear that before either: they get one without a
// name.
func (v *view) takesFiles(el ui.Element) {
	el.OnFileDragOver(func(over bool) {
		if !over && v.drags.files != nil {
			v.drags.files = nil
			v.drag("leave")
		}
	}).OnFileDragMove(v.dragged).OnFileDrop(v.dropped)
}

func (v *view) dragged(at ui.Point) {
	v.last = point{float64(at.X-v.box.X) * v.zoom, float64(at.Y-v.box.Y) * v.zoom}
	if v.drags.files == nil {
		v.drags.files = []string{"/file"}
		v.drag("enter")
	}
	v.drag("over")
}

func (v *view) dropped(files []string) {
	if len(files) == 0 || v.c == nil {
		return
	}
	v.drags.files = files
	v.drag("enter")
	v.drag("over")
	v.drags.files = nil
	v.c.After(60*time.Millisecond, func() { v.drag("drop") }) // the page says meanwhile that it takes them
}

// The text that's typed (ui.TextClient). GTK gives a key to the input method
// first, which keeps those that type and gives their text, now or in a while. A
// page is to hear of the key too, and before its text.
type typing struct {
	mods uint32 // of the last key
	come []press
	down map[ui.KeyCode]bool // the page knows
}

// press is a key that the page wasn't told of.
type press struct {
	ev ui.KeyEvent
	at time.Time
	up bool // it was let go of since
}

// KeyComes is a key before the input method has it.
func (v *view) KeyComes(ev ui.KeyEvent, down bool) {
	t, i := &v.typing, v.coming(ev.Code)
	switch {
	case !down && i >= 0:
		t.come[i].up = true
	case !down:
		v.lift(ev)
	case i < 0: // else an input method gave it back
		now := time.Now()
		for len(t.come) > 0 && now.Sub(t.come[0].at) > time.Second { // it kept them
			t.come = t.come[1:]
		}
		t.come = append(t.come, press{ev: ev, at: now})
	}
}

func (v *view) coming(code ui.KeyCode) int {
	for i, p := range v.typing.come {
		if p.ev.Code == code {
			return i
		}
	}
	return -1
}

// lift tells the page that a key was let go of, if it knows that it's down.
func (v *view) lift(ev ui.KeyEvent) {
	if v.typing.down[ev.Code] {
		delete(v.typing.down, ev.Code)
		if v.p != nil {
			v.p.send(v.key(ev, false))
		}
	}
}

// oldest is the key that a text of the input method's comes from.
func (v *view) oldest() (press, bool) {
	for i, p := range v.typing.come {
		if p.ev.Code < ui.CodeControlLeft || p.ev.Code > ui.CodeSuperRight {
			v.typing.come = slices.Delete(v.typing.come, i, i+1)
			return p, true
		}
	}
	return press{}, false
}

// tell has the page hear of a key, and which character it types, if it does
// one. then types it.
func (v *view) tell(p press, types uint16, composes bool, then func()) {
	k := v.key(p.ev, true)
	k.Char = types
	if composes {
		k.VK = vkProcess
	}
	v.p.send(k)
	if v.typing.down == nil {
		v.typing.down = map[ui.KeyCode]bool{}
	}
	v.typing.down[p.ev.Code] = true
	then()
	if p.up {
		v.lift(p.ev)
	}
}

func (v *view) InsertText(text string, _ bool, _, _ int) {
	if v.p == nil {
		return
	}
	p, ok := v.oldest()
	u := utf16.Encode([]rune(text))
	switch {
	case !ok: // from a list of characters, say
		v.commit(text)
	case v.marked == "" && len(u) == 1:
		v.tell(p, u[0], false, func() { v.typed(u[0]) })
	default:
		v.tell(p, 0, true, func() { v.commit(text) })
	}
}

func (v *view) Compose(text string, caret int, _ bool, _, _ int) {
	if v.p == nil || text == "" && v.marked == "" {
		return
	}
	if p, ok := v.oldest(); ok {
		v.tell(p, 0, true, func() { v.compose(text, caret) })
		return
	}
	v.compose(text, caret)
}

// keyDown is a key that no input method kept.
func (v *view) keyDown(ev ui.KeyEvent) bool {
	if v.p == nil {
		return false
	}
	p := press{ev: ev}
	if i := v.coming(ev.Code); i >= 0 {
		p = v.typing.come[i]
		v.typing.come = slices.Delete(v.typing.come, i, i+1)
	}
	if v.mine(ev) {
		return true
	}
	if ev.Mods&ui.Ctrl != 0 && ev.Key == ui.KeyV || ev.Mods&ui.Shift != 0 && ev.Key == ui.KeyInsert {
		v.p.gives()
	}
	v.tell(p, 0, false, func() {
		if ev.Key == ui.KeyEnter {
			v.enter(ev.Mods)
		}
	})
	return true
}

func (v *view) keyUp(ui.KeyEvent) bool { return false } // KeyComes has it
