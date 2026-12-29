package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/caught"
	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/style"
)

// hearPanics has the test hear of panics, and returns what it heard.
func hearPanics(t *testing.T) *[]*PanicError {
	t.Helper()
	var got []*PanicError
	OnPanic(func(p *PanicError) { got = append(got, p) })
	t.Cleanup(func() { OnPanic(nil) })
	return &got
}

func showsText(tt *Tester, text string) bool {
	return slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, text) })
}

// errored is content in an Errored whose fallback says "broken".
func errored(content func()) {
	Errored(func(err error, reset func()) {
		Text("broken: " + err.Error())
		ButtonBase().Label("again").OnClick(reset).Children(func() { Text("again") })
	}, content)
}

func TestOnPanicHandler(t *testing.T) {
	got := hearPanics(t)
	n := NewSignal(0)
	ups := 0
	tt := NewTester(func() {
		ButtonBase().Label("bad").OnClick(func() { n.Set(1); panic("boom") }).Children(func() { Text("bad") })
		ButtonBase().Label("good").OnClick(func() { n.Update(func(i int) int { return i + 1 }) }).Children(func() { Text("good") })
		Row().Label("drag").Style(style.Size(50, 50)).OnPointer(func(ev PointerEvent) {
			switch ev.Kind {
			case PointerMove:
				panic("drag")
			case PointerRelease:
				ups++
			}
		})
		Text(func() string { return "n is " + string(rune('0'+n.Get())) })
	}, 300, 300)
	tt.Click("bad")
	if !showsText(tt, "n is 1") || len(*got) != 1 || !strings.Contains(string((*got)[0].Stack), "TestOnPanicHandler") {
		t.Fatalf("after a panic: %q, heard %d", tt.Texts(), len(*got))
	}
	tt.Click("good")
	if !showsText(tt, "n is 2") {
		t.Fatalf("the next click: %q", tt.Texts())
	}
	r, _ := tt.Find("drag")
	tt.Drag(Point{X: r.X + 5, Y: r.Y + 5}, Point{X: r.X + 30, Y: r.Y + 30})
	if ups != 1 || tt.e.pressed != 0 || tt.e.gesture != nil {
		t.Fatalf("the drag didn't end: %d releases", ups)
	}
	if len(current) != 0 {
		t.Fatalf("%d contexts left current", len(current))
	}
}

// What a handler wrote before it panicked wakes its readers, all of them,
// also when one of those panics.
func TestOnPanicEffects(t *testing.T) {
	got := hearPanics(t)
	n := NewSignal(0)
	seen := 0
	tt := NewTester(func() {
		Watch(n.Get, func(v, _ int) {
			if v != 0 {
				panic("first")
			}
		})
		Watch(n.Get, func(v, _ int) { seen = v })
		Text(func() string { return "n is " + string(rune('0'+n.Get())) })
		ButtonBase().Label("go").OnClick(func() { n.Set(3) }).Children(func() { Text("go") })
	}, 300, 300)
	tt.Click("go")
	if seen != 3 || !showsText(tt, "n is 3") || len(*got) == 0 {
		t.Fatalf("seen %d, %q, heard %d", seen, tt.Texts(), len(*got))
	}
}

func TestOnPanicTimersAndFrames(t *testing.T) {
	got := hearPanics(t)
	bad, loops, after, good := NewSignal(false), 0, 0, 0
	tt := NewTester(func() {
		c := here()
		c.After(time.Second, func() { panic("timer") })
		c.After(time.Second, func() { good++ })
		c.Post(func() { panic("post") })
		OnFrame(func(Frame) bool { loops++; panic("loop") })
		AfterFrame(func() { after++; panic("after frame") })
		AfterFrame(func() { good++ })
		Text(func() string {
			if bad.Get() {
				return "x"
			}
			return "y"
		})
	}, 300, 300)
	tt.Advance(2 * time.Second)
	for i := range 10 {
		bad.Set(i%2 == 0)
		tt.Frame()
	}
	if loops != 1 || after != 3 || good < 5 {
		t.Fatalf("the loop ran %d times, the AfterFrame function %d, the others %d", loops, after, good)
	}
	if len(*got) != 1+3+2 {
		t.Fatalf("heard %d", len(*got))
	}
}

type badPlacer struct{ size, place func() bool }

func (p badPlacer) ContentSize() (float32, float32) {
	if p.size() {
		panic("content size")
	}
	return 20, 20
}

func (p badPlacer) Place(w, h float32) {
	if p.place() {
		panic("place")
	}
}

// A frame that breaks off shows the fallback of the part it broke in, and
// the rest as it is; Try again has it back.
func TestOnPanicDrawing(t *testing.T) {
	no := func() bool { return false }
	for name, view := range map[string]func(is func() bool){
		"Draw": func(is func() bool) {
			Row().Style(style.Size(20, 20)).Draw(func(p *Painter, r Rect) {
				p.Clip(r, 3, func() {
					if is() {
						panic("draw")
					}
				})
			})
		},
		"DrawOver": func(is func() bool) {
			Row().Style(style.Size(20, 20), style.Opacity(0.5)).DrawOver(func(p *Painter, r Rect) {
				if is() {
					panic("draw over")
				}
			})
		},
		"Measure": func(is func() bool) {
			Row().Measure(func(w, h float32) (float32, float32) {
				if is() {
					panic("measure")
				}
				return 10, 10
			})
		},
		"ContentSize": func(is func() bool) { Row().Placer(badPlacer{is, no}) },
		"Place":       func(is func() bool) { Row().Style(style.Size(20, 20)).Placer(badPlacer{no, is}) },
		"in a layer": func(is func() bool) {
			open := NewSignal(true)
			DialogBase(open, func(back, panel Element) {
				panel.Style(style.Size(50, 50)).Draw(func(p *Painter, r Rect) {
					if is() {
						panic("layer")
					}
				})
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := hearPanics(t)
			broken, side := NewSignal(false), NewSignal(0)
			calls := 0
			is := func() bool {
				if broken.Peek() {
					calls++
				}
				return broken.Peek()
			}
			var els Element
			tt := NewTester(func() {
				els = Column()
				els.Children(func() {
					Text(func() string { return "side " + string(rune('0'+side.Get())) })
					errored(func() { view(is) })
					errored(func() { Text("another part") })
				})
			}, 300, 300)
			if showsText(tt, "broken") || len(*got) != 0 {
				t.Fatalf("before: %q", tt.Texts())
			}
			broken.Set(true)
			tt.e.markAll(dirtyLayout | dirtyPaint | dirtyWindow)
			tt.Frame()
			for range 5 {
				tt.Frame()
			}
			if !showsText(tt, "broken") || !showsText(tt, "another part") {
				t.Fatalf("broken: %q", tt.Texts())
			}
			if calls > 2 || len(*got) != calls {
				t.Fatalf("it ran %d times, and %d were heard", calls, len(*got))
			}
			side.Set(4)
			tt.Frame()
			if !showsText(tt, "side 4") {
				t.Fatalf("the rest stands still: %q", tt.Texts())
			}
			tt.Click("again") // still broken
			tt.Frame()
			if !showsText(tt, "broken") {
				t.Fatalf("still broken: %q", tt.Texts())
			}
			broken.Set(false)
			tt.Click("again")
			tt.Frame()
			if showsText(tt, "broken") || len(current) != 0 || tt.e.arranging != 0 || tt.e.painting {
				t.Fatalf("mended: %q", tt.Texts())
			}
		})
	}
}

// Rows are made as the list lays out.
func TestOnPanicRow(t *testing.T) {
	got := hearPanics(t)
	items := NewSignal(1)
	bad := true
	tt := NewTester(func() {
		Text("rest")
		errored(func() {
			List(func() []int { return []int{1, 2}[:items.Get()] }, func(i int) int { return i }, func(i int, _ ListRow) {
				if i == 2 && bad {
					panic("row")
				}
				Text("row")
			}).Style(style.Height(60))
		})
	}, 300, 300)
	items.Set(2)
	tt.Frame()
	tt.Frame()
	if !showsText(tt, "broken: row") || !showsText(tt, "rest") || len(*got) > 2 {
		t.Fatalf("%q, heard %d", tt.Texts(), len(*got))
	}
	bad = false
	tt.Click("again")
	tt.Frame()
	if showsText(tt, "broken") {
		t.Fatalf("%q", tt.Texts())
	}
}

// With no Errored to show, the panic goes on: a window that can't draw
// doesn't try for ever.
func TestOnPanicNoErrored(t *testing.T) {
	hearPanics(t)
	bad := NewSignal(false)
	tt := NewTester(func() {
		Row().Style(style.Size(20, 20)).Draw(func(p *Painter, r Rect) {
			if bad.Peek() {
				panic("draw")
			}
		})
	}, 100, 100)
	bad.Set(true)
	tt.e.markAll(dirtyPaint)
	n := 0
	defer func() {
		if recover() == nil || n != maxBroken-1 {
			t.Fatalf("it went on after %d frames", n)
		}
	}()
	for ; n < 10; n++ {
		tt.Frame()
	}
}

// Without OnPanic everything is MyGo's.
func TestNoOnPanic(t *testing.T) {
	boom := errors.New("boom")
	tt := NewTester(func() {
		ButtonBase().Label("bad").OnClick(func() { panic(boom) }).Children(func() { Text("bad") })
	}, 300, 300)
	defer func() {
		if r := recover(); r != boom {
			t.Fatalf("recovered %v", r)
		}
	}()
	tt.Click("bad")
	t.Fatal("the panic didn't go on")
}

func TestCaughtMutex(t *testing.T) {
	hearPanics(t)
	var a, b, other caught.Mutex
	a.Lock()
	taken, leave := make(chan bool), make(chan bool)
	go func() { other.Lock(); taken <- true; <-leave; other.Unlock(); leave <- true }()
	<-taken
	if caught.Do(func() { b.Lock(); panic("held") }) == nil {
		t.Fatal("no panic")
	}
	b.Lock() // released
	b.Unlock()
	a.Unlock() // still held: it would throw otherwise
	leave <- true
	<-leave
}

// A dialog that breaks goes at once or by its Exit, and holds nothing,
// however it broke.
func TestOnPanicDialog(t *testing.T) {
	for _, how := range []string{"making", "making later", "measure", "draw", "binding", "measure, and it stays"} {
		how, stays := strings.CutSuffix(how, ", and it stays")
		t.Run(how, func(t *testing.T) {
			heard := hearPanics(t)
			open, on, bad := NewSignal(false), NewSignal(true), NewSignal(false)
			broke := 0
			var retry func()
			tt := NewTester(func() {
				ButtonBase().Label("behind").OnClick(func() {}).Children(func() { Text("behind") })
				Errored(func(err error, again func()) {
					broke++
					if stays { // the content is hidden, its dialog open
						retry = again
						return
					}
					Post := Current().Post
					Post(func() { on.Set(false); again(); open.Set(false); on.Set(true) })
				}, func() {
					Show(on, func() {
						DialogBase(open, func(back, panel Element) {
							panel.Style(style.Exit(style.Opacity(0)), Animate(&Transition{Animation: Animation{Duration: 100 * time.Millisecond}, Opacity: true}))
							Text("dialog")
							if how == "making" {
								panic("made")
							}
							Show(bad, func() {
								if how == "making later" {
									panic("made")
								}
							})
							Text(func() string {
								if bad.Get() && how == "binding" {
									panic("bound")
								}
								return "text"
							})
							Row().Style(style.Dynamic(func() style.Attr {
								return style.PaddingLeft(map[bool]float32{true: 1}[bad.Get()])
							})).Measure(func(w, h float32) (float32, float32) {
								if how == "measure" && bad.Peek() {
									panic("measured")
								}
								return 10, 10
							})
							Row().Style(style.Size(10, 10), style.Dynamic(func() style.Attr {
								return style.PaddingLeft(map[bool]float32{true: 1}[bad.Get()])
							})).Draw(func(*Painter, Rect) {
								if how == "draw" && bad.Peek() {
									panic("drawn")
								}
							})
						})
					})
				})
			}, 300, 200)
			defer tt.Close()
			open.Set(true)
			tt.Frame()
			tt.Advance(time.Second)
			bad.Set(true)
			for range 5 {
				tt.Frame()
			}
			tt.Advance(time.Second)
			if showsText(tt, "dialog") {
				t.Error("it's still there")
			}
			if err := tt.Click("behind"); err != nil {
				t.Error(err)
			}
			if broke != 1 || len(*heard) > 2 {
				t.Errorf("the fallback was made %d times, %d panics heard of", broke, len(*heard))
			}
			if stays {
				if tt.e.dirty() {
					t.Error("it draws for ever")
				}
				bad.Set(false)
				retry()
				tt.Frame()
				if !showsText(tt, "dialog") {
					t.Error("it isn't back")
				}
			}
		})
	}
}

// A dialog that opens while the window hasn't the keyboard has it as the
// window does again, and what had it before the dialog has it after.
func TestFocusOfAWindowAway(t *testing.T) {
	open := NewSignal(false)
	tt := NewTester(func() {
		ButtonBase().Label("under").AutoFocus().Children(func() { Text("under") })
		DialogBase(open, func(back, panel Element) {
			ButtonBase().Label("over").AutoFocus().Children(func() { Text("over") })
		})
	}, 300, 300)
	has := func() string {
		boxes, _ := tt.Boxes()
		for _, b := range boxes {
			if b.Focused {
				return b.Name
			}
		}
		return ""
	}
	at := func(when, want string) {
		t.Helper()
		if got := has(); got != want {
			t.Errorf("%s: the keyboard is on %q, not %q", when, got, want)
		}
	}
	tt.Frame()
	at("at first", "under")
	tt.SetFocused(false)
	open.Set(true)
	tt.Frame()
	tt.SetFocused(true)
	at("in the dialog", "over")
	tt.SetFocused(false)
	tt.SetFocused(true)
	at("there and back", "over")
	open.Set(false)
	tt.Advance(time.Second)
	at("the dialog closed", "under")
}

// A view that takes the focus as it's made moves the tip that shows, which
// writes nothing the view would have to follow.
func TestTipOfAViewMade(t *testing.T) {
	on := NewSignal(false)
	tt := NewTester(func() {
		ButtonBase().Label("first").Tooltip("the first").AutoFocus(FocusOptions{FocusVisible: true}).Children(func() { Text("first") })
		Show(on, func() {
			ButtonBase().Label("second").Tooltip("the second").Children(func() { Text("second") }).Focus(FocusOptions{FocusVisible: true})
		})
	}, 300, 300)
	tt.Advance(time.Second)
	if !showsText(tt, "the first") {
		t.Fatalf("no tip: %q", tt.Texts())
	}
	on.Set(true)
	tt.Advance(time.Second)
	if !showsText(tt, "the second") {
		t.Errorf("no tip of what was made: %q", tt.Texts())
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Errorf("written as the view was made: %q", w)
	}
}

// A dialog that breaks with a tooltip up, of the button in it that has the
// focus: hiding the one closes the other.
func TestBreaksWithATooltipUp(t *testing.T) {
	bug := NewSignal(false)
	open := NewSignal(true)
	tt := NewTester(func() {
		Errored(func(err error, _ func()) { Text("it broke") }, func() {
			DialogBase(open, func(_, _ Element) {
				ButtonBase().Label("other").Children(func() { Text("other") })
				ButtonBase().Label("field").Tooltip("the tip").Children(func() { Text("field") })
			})
			Text(func() string {
				if bug.Get() {
					panic("planted")
				}
				return "fine"
			})
		})
	}, 300, 300)
	tt.Advance(time.Second)
	tt.Key(0, KeyTab)
	tt.Advance(time.Second)
	if !showsText(tt, "the tip") {
		t.Fatalf("no tip: %q", tt.Texts())
	}
	bug.Set(true)
	tt.Advance(time.Second)
	if !showsText(tt, "it broke") || showsText(tt, "the tip") {
		t.Errorf("%q", tt.Texts())
	}
	bug.Set(false)
	tt.Advance(time.Second)
	if !showsText(tt, "field") || showsText(tt, "it broke") {
		t.Errorf("mended: %q", tt.Texts())
	}
}

// A bar of unknown length shows for minutes: it paints 30 times a second,
// not at the display's rate, and never stops.
func TestUnknownProgressRate(t *testing.T) {
	for _, hz := range []float32{60, 120} {
		tt := NewTester(func() { ProgressBar(-1.0) }, 300, 100)
		tt.h.hz = hz
		tt.Advance(time.Second)
		start, n := tt.Now(), 0
		for tt.Now().Sub(start) < 10*time.Second {
			at, ok := tt.due()
			if !ok {
				t.Fatalf("%v Hz: the bar stopped after %d frames", hz, n)
			}
			tt.frameAt(at)
			n++
		}
		// (The tester draws as the timer fires, half a refresh early.)
		if n < 250 || n > 420 || tt.h.frameRate != 30 {
			t.Errorf("%v Hz: %d frames in 10 s, and the display told %v a second; want 30 a second", hz, n, tt.h.frameRate)
		}
	}
}

type hearsKeys struct {
	TextClient
	heard []string
}

func (h *hearsKeys) InsertText(s string, _ bool, _, _ int) { h.heard = append(h.heard, "text "+s) }
func (h *hearsKeys) EndComposition()                       {}
func (h *hearsKeys) TextInputState() TextInputState        { return TextInputState{} }
func (h *hearsKeys) KeyComes(ev KeyEvent, down bool) {
	h.heard = append(h.heard, fmt.Sprint(ev.Key == KeyA, ev.Code == CodeKeyA, ev.Repeat, down))
}

// A key is told of before the input method makes a text of it.
func TestKeyComes(t *testing.T) {
	h := &hearsKeys{}
	var el Element
	tt := NewTester(func() { el = Box().TextClient(h).Style(style.Size(100, 100)) }, 300, 300)
	tt.Advance(time.Second)
	key := platform.SurfaceEvent{Kind: platform.KeyComes, Key: platform.KeyA, Code: platform.CodeKeyA}
	tt.send(key) // it hasn't the focus
	el.Focus()
	tt.Advance(time.Second)
	tt.send(key)
	tt.send(platform.SurfaceEvent{Kind: platform.TextInput, Text: "a"})
	key.Kind = platform.KeyGoes
	tt.send(key)
	if want := []string{"true true false true", "text a", "true true false false"}; !slices.Equal(h.heard, want) {
		t.Errorf("%q, want %q", h.heard, want)
	}
}
