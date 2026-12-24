package main

import (
	"context"
	"io"
	"sync"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// term is one Rex window shown in the app: a rexattach.Attach whose output
// goes to the frontend over a Wails stream, and whose input is what the
// frontend types. It takes every key (no detach key): leaving a window is
// closing the terminal.
type term struct {
	id, agent, window string
	emit              func(string, any)
	theme             *rexattach.Theme      // the colors the frontend draws it in (termtheme.go)
	retheme           chan *rexattach.Theme // new ones, when the app's theme changes
	// typing reports your keys to the daemon, for the agent's own window
	// only (nil for a shell's): how it knows you're at the pane.
	typing *rexattach.Typing

	cancel  context.CancelFunc
	inW     *io.PipeWriter
	inMu    sync.Mutex
	out     chan []byte
	conn    chan *application.StreamConn // the stream, once the frontend opens it
	resized chan struct{}
	own     chan bool // whether the window is on screen (rexattach Options.Own)
	done    chan struct{}

	mu         sync.Mutex
	cols, rows int
	cw, ch     int // a cell's size in pixels, 0 if unknown
}

const maxFrame = 256 << 10 // coalesce output up to this many bytes per frame

func newTerm(id, agent, window string, cols, rows int, theme *rexattach.Theme, emit func(string, any)) *term {
	return &term{
		id: id, agent: agent, window: window, emit: emit, theme: theme, retheme: make(chan *rexattach.Theme, 1),
		out: make(chan []byte, 4096), conn: make(chan *application.StreamConn, 1),
		resized: make(chan struct{}, 1), own: make(chan bool, 1), done: make(chan struct{}), cols: cols, rows: rows,
	}
}

func (t *term) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c := make([]byte, len(b))
	copy(c, b)
	select {
	case t.out <- c:
	case <-t.done:
		return 0, io.ErrClosedPipe
	}
	return len(b), nil
}

func (t *term) size() (int, int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows, nil
}

func (t *term) cellSize() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cw, t.ch
}

func (t *term) resize(cols, rows, cw, ch int) {
	t.mu.Lock()
	changed := cols != t.cols || rows != t.rows || cw != t.cw || ch != t.ch
	t.cols, t.rows, t.cw, t.ch = cols, rows, cw, ch
	t.mu.Unlock()
	if changed {
		select {
		case t.resized <- struct{}{}:
		default:
		}
	}
}

// shown says whether the window is on screen: only then does the app hold
// it, which is what tells the daemon you're at that pane. The latest value
// wins.
func (t *term) shown(on bool) {
	select {
	case <-t.own:
	default:
	}
	select {
	case t.own <- on:
	default:
	}
}

// setTheme gives Rex the colors the terminal is drawn in now: the latest
// replaces one not yet taken.
func (t *term) setTheme(th *rexattach.Theme) {
	for {
		select {
		case t.retheme <- th:
			return
		default:
		}
		select {
		case <-t.retheme:
		default:
		}
	}
}

// input types b into the window, in order (one Attach reads the pipe).
func (t *term) input(b []byte) {
	t.inMu.Lock()
	defer t.inMu.Unlock()
	t.inW.Write(b)
}

func (t *term) start(tg cli.Target) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	inR, inW := io.Pipe()
	t.inW = inW
	go t.pump()
	var typed func([]byte)
	if t.typing != nil {
		typed = t.typing.Keys
	}
	go func() {
		res, err := rexattach.Attach(ctx, rexattach.Options{
			Addr: tg.Addr, SessionID: tg.SessionID, Session: tg.Session, Window: t.window, NoDetach: true, Typed: typed,
			// A pane attached again shows the history Rex paints, not that
			// and the copy it had; as many lines as the widget keeps.
			Replace: true, History: rexattach.History,
			Version: cli.Version, In: inR, Out: t, Size: t.size, CellSize: t.cellSize, Resized: t.resized, Own: t.own,
			Theme: t.theme, Retheme: t.retheme, // Rex answers color queries from it (termtheme.go)
		})
		reason := res.Reason
		if err != nil && ctx.Err() == nil {
			reason = err.Error()
		}
		inR.Close()
		close(t.done)
		if ctx.Err() == nil { // not closed by the app
			t.emit("term-end", map[string]string{"id": t.id, "agent": t.agent, "window": t.window, "reason": reason})
		}
	}()
}

func (t *term) stop() {
	if t.cancel != nil {
		t.cancel()
	}
	if t.typing != nil {
		t.typing.Close()
	}
	if t.inW != nil {
		t.inW.Close()
	}
}

// pump hands the window's output to the frontend, coalescing what piled
// up. It waits for the frontend's stream first, so the first screen isn't
// lost.
func (t *term) pump() {
	var conn *application.StreamConn
	select {
	case conn = <-t.conn:
	case <-t.done:
		return
	}
	defer conn.Close()
	for {
		var b []byte
		select {
		case b = <-t.out:
		case <-t.done:
			return
		}
	more:
		for len(b) < maxFrame {
			select {
			case c := <-t.out:
				b = append(b, c...)
			default:
				break more
			}
		}
		if err := conn.Send(b); err != nil {
			t.stop()
			return
		}
	}
}
