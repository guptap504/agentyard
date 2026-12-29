//go:build e2e

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

// What a person does is given to the page's view as GTK would: nothing reaches
// another app, and Wayland lets no program make input. That GTK gives the same is
// for part "real", on an X server of one's own.

func seen(*mygo.Window) {}

const (
	shift   = uint(ui.Shift)
	control = uint(ui.Ctrl)
	option  = uint(ui.Alt)
	command = control
)

func viewOf(p app.Page) browser.Driven {
	if x, ok := p.(*seenPage); ok {
		p = x.Page
	}
	return browser.ViewOf(p)
}

func pressed(p app.Page, x, y float64, button int, flags uint) {
	do(func() {
		v := viewOf(p)
		v.Active()
		v.Hover(x, y)
		v.Press(x, y, button, true, ui.Modifiers(flags))
		v.Active()
		v.Press(x, y, button, false, ui.Modifiers(flags))
	})
}

func click(p app.Page, x, y float64, flags uint) { pressed(p, x, y, 0, flags) }

// tap can't be here: no window of a program's own takes input that it makes.
// What's in front of a drawn page is found as on Windows.
func tap(app.Page, float64, float64) {}

const canTap = false

func rightClick(p app.Page, x, y float64) { pressed(p, x, y, 1, 0) }
func hover(p app.Page, x, y float64)      { do(func() { viewOf(p).Hover(x, y) }) }

type named struct {
	key  ui.Key
	code ui.KeyCode
}

var (
	enter     = named{ui.KeyEnter, ui.CodeEnter}
	backspace = named{ui.KeyBackspace, ui.CodeBackspace}
	escape    = named{ui.KeyEscape, ui.CodeEscape}
	down      = named{ui.KeyDown, ui.CodeArrowDown}
	letterK   = named{ui.KeyK, ui.CodeKeyK}
)

func stroke(p app.Page, k named, flags uint, types string) {
	do(func() {
		viewOf(p).Active()
		viewOf(p).Key(ui.KeyEvent{Key: k.key, Code: k.code, Physical: k.key, Mods: ui.Modifiers(flags)}, types)
	})
}

func press(p app.Page, k named, flags uint) { stroke(p, k, flags, "") }

func wordLeft(p app.Page)  { stroke(p, named{ui.KeyLeft, ui.CodeArrowLeft}, control, "") }
func lineStart(p app.Page) { stroke(p, named{ui.KeyHome, ui.CodeHome}, 0, "") }

func types(p app.Page, s string) {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			stroke(p, named{ui.KeyA + ui.Key(r-'a'), ui.CodeKeyA + ui.KeyCode(r-'a')}, 0, string(r))
		case r >= 'A' && r <= 'Z':
			stroke(p, named{ui.KeyA + ui.Key(r-'A'), ui.CodeKeyA + ui.KeyCode(r-'A')}, shift, string(r))
		case r == ' ':
			stroke(p, named{ui.KeySpace, ui.CodeSpace}, 0, " ")
		case r == ';':
			stroke(p, named{ui.KeySemicolon, ui.CodeSemicolon}, 0, ";")
		default: // no key has it
			insert(p, string(r))
		}
	}
}

func setMarked(p app.Page, s string) {
	do(func() { viewOf(p).Text().Compose(s, len([]rune(s)), false, 0, 0) })
}

func insert(p app.Page, s string) {
	do(func() { viewOf(p).Text().InsertText(s, false, 0, 0) })
}

// picture is what the window shows.
func picture(w *mygo.Window, file string) image.Image {
	time.Sleep(50 * time.Millisecond) // its next frame
	b, err := w.CapturePage()
	if err != nil {
		fmt.Println("CapturePage:", err)
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	_ = os.WriteFile(file, b, 0o600)
	m, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	return m
}

// running says whether the engine that keeps its profile in data does.
func running(data string) bool {
	all, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range all {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte(data)) && bytes.Contains(b, []byte("agentyard-browser")) {
			return true
		}
	}
	return false
}

func scrollBy(p *seenPage, phase ui.ScrollPhase, fling bool, x, y, dx, dy float64) {
	do(func() {
		viewOf(p).Scroll(ui.ScrollEvent{X: float32(x), Y: float32(y), DX: float32(-dx), DY: float32(-dy), Precise: true, Momentum: fling, Phase: phase})
	})
}

// wheelAt turns a mouse's wheel, up if by is over 0; a notch is 50 of MyGo's.
func wheelAt(p app.Page, notches float64, flags uint, x, y float64) {
	do(func() {
		viewOf(p).Scroll(ui.ScrollEvent{X: float32(x), Y: float32(y), DY: float32(-50 * notches), Mods: ui.Modifiers(flags)})
	})
}
