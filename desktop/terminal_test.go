package main

import (
	"cmp"
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/rexattach"
)

// fakeWindow is a Rex window whose program reads what's typed.
type fakeWindow struct {
	attaches atomic.Int32
	drop     chan error
	text     string // what the program prints, "$ " by default
}

func (f *fakeWindow) attach(ctx context.Context, o rexattach.Options) (rexattach.Result, error) {
	o.Resize(80, 24)
	o.Out.Write([]byte(cmp.Or(f.text, "$ ")))
	f.attaches.Add(1)
	go func() {
		b := make([]byte, 256)
		for {
			n, err := o.In.Read(b)
			if n > 0 && o.Typed != nil {
				o.Typed(b[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case err := <-f.drop:
		return rexattach.Result{}, err
	case <-ctx.Done():
		return rexattach.Result{Reason: "interrupted"}, ctx.Err()
	}
}

func wait(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for range 3000 {
		tt.Frame()
		if ok() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("waited for %s", what)
}

// The daemon hears of the keys typed in the agent's own window, across a
// lost connection, and of none in a shell's or after the terminal closes.
func TestTyping(t *testing.T) {
	for _, own := range []bool{true, false} {
		var said atomic.Int32
		var made []*rexattach.Typing
		f := &fakeWindow{drop: make(chan error)}
		o := app.TerminalOptions{Dark: true, Size: 13, Key: func(ui.Modifiers, ui.Key) bool { return false },
			Attach: func() (core.Attach, error) {
				a := core.Attach{Agent: "web", Window: "w", Own: own}
				if own {
					a.Typing = rexattach.NewTyping(func(bool) { said.Add(1) }, time.Millisecond)
					made = append(made, a.Typing)
				}
				return a, nil
			}}
		x := attachTerminal(o, f.attach)
		if n, bad := x.(*noTerminal); bad {
			t.Skip("no terminal library here (go run ./term/natives): ", n.err)
		}
		tt := ui.NewTester(func() { x.View() }, 600, 300)
		x.SetShown(true)
		wait(t, tt, "the attach", func() bool { return f.attaches.Load() == 1 })
		x.Focus()
		tt.Frame()
		key := func() { tt.Key(0, ui.KeyUp) }
		if own {
			wait(t, tt, "the report", func() bool { key(); return said.Load() > 0 })
		} else {
			key()
		}
		f.drop <- errors.New("lost the connection")
		wait(t, tt, "another attach", func() bool { return f.attaches.Load() == 2 })
		if own {
			was := said.Load()
			wait(t, tt, "the report after it", func() bool { key(); return said.Load() > was })
			made[0].Keys([]byte("a")) // the first is closed: nothing
		}
		x.Close()
		time.Sleep(20 * time.Millisecond)
		was := said.Load()
		for _, m := range made {
			m.Keys([]byte("a"))
		}
		time.Sleep(20 * time.Millisecond)
		if said.Load() != was || !own && was != 0 {
			t.Errorf("own %v: %d reports, then %d", own, was, said.Load())
		}
		tt.Close()
	}
}

func TestNoLibrary(t *testing.T) {
	x := &noTerminal{err: errors.New("libghostty isn't there")}
	tt := ui.NewTester(func() { x.View() }, 600, 300)
	defer tt.Close()
	x.Focus()
	tt.Frame()
	if all := strings.Join(tt.Texts(), " "); !strings.Contains(all, "The terminal can't start") || !strings.Contains(all, "agentyard open") {
		t.Error(all)
	}
}

// A path a program printed, clicked in a real terminal, opens in the agent's
// editor at its line.
func TestClickedPathOpens(t *testing.T) {
	f := &fakeWindow{drop: make(chan error), text: "\x1b[H\x1b[2Jin src/long.md:300:2 x"}
	r := uitest.New(t, uitest.Options{
		Terminal: func(o app.TerminalOptions) app.Terminal { return attachTerminal(o, f.attach) },
		Before: func(r *uitest.Rig) {
			r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["src/long.md"] = strings.Repeat("a line\n", 500) })
		},
	})
	r.Go("web")
	if n, bad := r.Shell.Term().Terminal.(*noTerminal); bad {
		t.Skip("no terminal library here (go run ./term/natives): ", n.err)
	}
	mod := ui.Ctrl
	if runtime.GOOS == "darwin" {
		mod = ui.Cmd
	}
	at, ok := r.AccessNamed("Terminal")
	if !ok {
		t.Fatal("no terminal on screen")
	}
	p := ui.Point{X: at.Bounds.X + 80, Y: at.Bounds.Y + 16}
	r.Until("the file at its line", func() bool {
		if r.HasText("Open files") { // the editor is there, and a click would be one on it
			r.Frame()
			return r.HasText("Ln 300, Col 1")
		}
		r.HoldModifiers(mod)
		r.MoveTo(p)
		r.Frame()
		r.Tester.Press(p, mod)
		r.Release(p)
		r.HoldModifiers(0)
		r.Frame()
		return r.HasText("Ln 300, Col 1")
	})
}

// A right click on a terminal the app adds nothing to, as a sign-in's.
func TestMenuOfASignIn(t *testing.T) {
	f := &fakeWindow{drop: make(chan error)}
	x := attachTerminal(app.TerminalOptions{Dark: true, Size: 13, Key: func(ui.Modifiers, ui.Key) bool { return false },
		Attach: func() (core.Attach, error) { return core.Attach{Window: "w"}, nil }}, f.attach)
	defer x.Close()
	tt := ui.NewTester(x.View, 600, 400)
	defer tt.Close()
	x.SetShown(true)
	wait(t, tt, "the attach", func() bool { return f.attaches.Load() == 1 })
	tt.RightClickAt(ui.Point{X: 300, Y: 200})
	if n := len(tt.MenuPaths()); n < 3 {
		t.Errorf("%d items: %q", n, tt.MenuPaths())
	}
}
