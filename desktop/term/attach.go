package term

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/rexattach"
)

var (
	// The wait before an attach is tried again doubles from retryMin to
	// retryMax; an attach that lasted retryMax starts it over.
	retryMin = 250 * time.Millisecond
	retryMax = 10 * time.Second
	// goneWait is how long a session or window Rex doesn't have is waited
	// for: a Rex that starts again gets its sessions back a moment later.
	goneWait = 10 * time.Second
	// settleWait is how long the view must keep a size before the window
	// takes it: each resize has the program draw its whole screen again,
	// and a sidebar sliding away passes a dozen sizes.
	settleWait = 90 * time.Millisecond
	// After a resize the view waits for the program's redraw, at most
	// redrawWait, and until its output has paused for redrawQuiet: a
	// shell's prompt, which the resize clears, would flicker.
	redrawWait  = 200 * time.Millisecond
	redrawQuiet = 16 * time.Millisecond
)

// conn is the terminal plugin's connection. What the terminal shows
// doesn't come through Read but by Feed, from the attach's goroutine, in
// order with the snapshot and the grid's sizes.
type conn struct {
	t      *Terminal
	closed chan struct{}
}

func newConn(t *Terminal) *conn { return &conn{t: t, closed: make(chan struct{})} }

func (c *conn) Read([]byte) (int, error) {
	<-c.closed
	return 0, os.ErrClosed
}

// Write types p into the window. While it has gone off, keys go nowhere: typed
// blind, they would come later, into who knows what. The user is told once it's
// back (OnUnsent). Those from before it first shows are kept for it (early).
func (c *conn) Write(p []byte) (int, error) {
	t := c.t
	t.mu.Lock()
	in, is, tell := t.in, Unsent{}, false
	switch {
	case t.early.take(p, in != nil):
		in = nil
	case in != nil && (t.goesOn() || t.unseen()) && !report(p):
		if !t.goesOn() {
			crash.AfterFunc(burstGap, t.tellUnsent)
		}
		t.lose(p)
		in = nil
	case in != nil:
		is, tell = t.typedOn(p)
	case !report(p):
		for _, k := range append(t.early.drop(), p) {
			t.lose(k)
		}
	}
	t.mu.Unlock()
	if tell && t.o.OnUnsent != nil {
		t.o.OnUnsent(is)
	}
	if in != nil {
		in(p)
	}
	return len(p), nil
}

func (c *conn) Close() error { close(c.closed); return nil }

// ResizePixels takes the size the view fits.
func (c *conn) ResizePixels(cols, rows, cellW, cellH int) error {
	t := c.t
	t.mu.Lock()
	defer t.mu.Unlock()
	first := t.size == gridSize{}
	t.size = gridSize{cols, rows, cellW, cellH}
	switch {
	case t.closed:
	case first:
		close(t.sized)
	case t.settle == nil:
		t.settle = time.AfterFunc(settleWait, func() { latest(t.resized, struct{}{}) })
	default:
		t.settle.Reset(settleWait)
	}
	return nil
}

// run attaches, again and again, until the terminal closes.
func (t *Terminal) run(ctx context.Context) {
	defer close(t.done)
	select {
	case <-t.sized:
	case <-ctx.Done():
		return
	}
	wait := retryMin
	var gone time.Time // since when Rex hasn't had the window
	for ctx.Err() == nil {
		start := time.Now()
		var res rexattach.Result
		err := crash.Do(func() (err error) { res, err = t.attach(ctx); return err })
		if ctx.Err() != nil {
			return
		}
		t.mu.Lock()
		ok := t.attachedOK
		t.mu.Unlock()
		if ok {
			gone = time.Time{}
			if time.Since(start) > retryMax {
				wait = retryMin
			}
		}
		over, reason := res.Closed, res.Reason
		if err != nil {
			reason = err.Error()
			if _, is := errors.AsType[rexattach.GoneError](err); !is {
				gone = time.Time{}
			} else if gone.IsZero() {
				gone = time.Now()
			} else {
				over = time.Since(gone) > goneWait
			}
		}
		if over {
			t.over(err)
			t.setState(Ended, reason)
			select {
			case <-t.retry:
			case <-ctx.Done():
				return
			}
			wait, gone = retryMin, time.Time{}
			t.setState(Connecting, "")
			continue
		}
		t.setState(Retrying, reason)
		select {
		case <-time.After(wait):
			wait = min(wait*2, retryMax)
		case <-t.retry:
			wait = retryMin
		case <-ctx.Done():
		}
	}
}

// over leaves the ended window on screen with nothing of its program's
// left on, and says why under it when that was an error.
func (t *Terminal) over(err error) {
	end := rexattach.ResetModes
	if t.term.Viewport().Alt {
		end += "\x1b[?1049l"
	}
	if err != nil {
		msg := strings.Map(func(r rune) rune {
			if r < 0x20 || r >= 0x7f && r < 0xa0 {
				return ' '
			}
			return r
		}, err.Error())
		end += "\r\n\x1b[31m" + msg + "\x1b[0m\r\n"
	}
	t.term.Feed([]byte(end))
}

// attach attaches once, until that attach ends.
func (t *Terminal) attach(ctx context.Context) (rexattach.Result, error) {
	tg, err := t.o.Target(ctx)
	if err != nil {
		return rexattach.Result{}, err
	}
	inR, inW := io.Pipe()
	defer inR.Close()
	t.mu.Lock()
	t.attachedOK = false
	for _, k := range t.early.goesTo(tg) {
		t.lose(k)
	}
	shown, theme := t.shown, t.theme
	select { // what the attach starts with
	case <-t.own:
	default:
	}
	select {
	case <-t.retheme:
	default:
	}
	t.mu.Unlock()
	live := func() {
		t.mu.Lock()
		first := !t.attachedOK
		t.attachedOK = true
		if first {
			t.typist, t.liveAt = inW, time.Now()
			t.in = func(b []byte) {
				if _, err := inW.Write(b); err != nil {
					t.mu.Lock()
					t.lose(b)
					t.mu.Unlock()
				}
			}
			typing, old := t.early.ready()
			for _, k := range old {
				t.lose(k)
			}
			if typing {
				crash.Go(func() { t.typeEarly(inW) })
			}
		}
		t.mu.Unlock()
		if first {
			t.setState(Live, "")
			t.tellUnsent()
		}
	}
	defer func() {
		t.mu.Lock()
		t.in = nil
		t.mu.Unlock()
	}()
	// What the plugin does with the output runs here, on the attach's
	// goroutines. If it panics the attach ends, for run to try again: Rex
	// sends the whole screen anew then.
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	guard := func(fn func()) {
		if p := ui.Catch(fn); p != nil {
			fail(&crash.Error{Value: p.Value, Stack: p.Stack})
		}
	}
	res, err := t.o.Attach(ctx, rexattach.Options{
		Addr: tg.Addr, SessionID: tg.SessionID, Session: tg.Session, Window: tg.Window,
		NoDetach: true, Version: t.o.Version, Typed: t.o.Typed,
		Unsent: func(b []byte) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.lose(b)
		},
		// What it showed stays until the next first screen, which replaces it.
		Replace: true, Keep: true, History: rexattach.History,
		Own: t.own, Unheld: !shown, Theme: theme, Retheme: t.retheme,
		In: inR, Resized: t.resized,
		Size: func() (int, int, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			return t.size.cols, t.size.rows, nil
		},
		CellSize: func() (int, int) {
			t.mu.Lock()
			defer t.mu.Unlock()
			return t.size.cellW, t.size.cellH
		},
		Out: writer(func(b []byte) {
			if len(b) == 0 {
				return
			}
			guard(func() {
				t.term.Feed(b)
				t.drawn(b)
			})
			if ctx.Err() == nil {
				live()
			}
		}),
		Snapshot: func(b []byte) (alt bool, err error) {
			guard(func() { alt, err = t.restore(b) })
			if err == nil {
				err = context.Cause(ctx)
			}
			if err == nil {
				live()
			}
			return alt, err
		},
		Resize: func(cols, rows int) {
			guard(func() {
				if c, r := t.term.Size(); c != cols || r != rows {
					t.hold()
					t.term.Resize(cols, rows)
				}
			})
		},
	})
	if broke, ok := errors.AsType[*crash.Error](context.Cause(ctx)); ok {
		return rexattach.Result{}, broke
	}
	return res, err
}

// restore takes a snapshot of the window, and says whether it shows the
// alternate screen.
func (t *Terminal) restore(b []byte) (bool, error) {
	was := t.term.Viewport()
	if err := t.term.Restore(b); err != nil {
		return false, err
	}
	t.letGo()
	now := t.term.Viewport()
	if !was.AtBottom && !was.Alt && !now.Alt { // still at what was being read
		t.term.ScrollToRow(now.Total - (was.Total - was.Top))
	}
	return now.Alt, nil
}

type writer func([]byte)

func (w writer) Write(b []byte) (int, error) { w(b); return len(b), nil }

// hold keeps the view as it is until the program has drawn its screen at
// the size the window is about to take.
func (t *Terminal) hold() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || !t.attachedOK {
		return
	}
	t.holding = true
	t.term.Hold(true)
	if t.holdCap == nil {
		t.holdCap = crash.AfterFunc(redrawWait, t.letGo)
	} else {
		t.holdCap.Reset(redrawWait)
	}
}

// drawn sees the program's output: text in it is the redraw.
func (t *Terminal) drawn(b []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.holding || t.closed || !printable(b) {
		return
	}
	if t.holdQuiet == nil {
		t.holdQuiet = crash.AfterFunc(redrawQuiet, t.letGo)
	} else {
		t.holdQuiet.Reset(redrawQuiet)
	}
}

func (t *Terminal) letGo() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.holding {
		t.holding = false
		t.term.Hold(false)
	}
}

// controls are escape sequences, whole or cut off at the end.
var controls = regexp.MustCompile(`\x1b(?:\][^\x07\x1b]*(?:\x07|\x1b\\)?|[P^_](?s:.*?)(?:\x1b\\|$)|\[[0-?]*[ -/]*[@-~]?|.?)`)

// printable says whether b holds text, not only control sequences. A
// sequence split across writes may count as text: that ends a hold early,
// never late.
func printable(b []byte) bool {
	return bytes.ContainsFunc(controls.ReplaceAll(b, nil), func(r rune) bool { return r >= 0x20 && r != 0x7f })
}
