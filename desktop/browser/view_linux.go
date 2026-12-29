package browser

import (
	"slices"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
)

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
