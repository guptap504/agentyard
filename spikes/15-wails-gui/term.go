package main

import (
	"context"
	"encoding/base64"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// term is one Rex window shown in the GUI: a rexattach.Attach whose Out
// goes to the frontend (by events or by a stream) and whose In is what the
// frontend types.
type term struct {
	id, session, window string
	transport           string // "events" | "stream"
	app                 *application.App
	onOut               func() // activity: the agent's window printed

	cancel    context.CancelFunc
	inW       *io.PipeWriter
	inMu      sync.Mutex
	readyOnce sync.Once
	out       chan []byte
	conn      chan *application.StreamConn // the stream, once the frontend opens it
	ready     chan struct{}                // events: the frontend listens (Ready)
	resized   chan struct{}

	mu         sync.Mutex
	cols, rows int

	opened  time.Time
	painted atomic.Int64 // ns from Open to the first bytes delivered
	bytes   atomic.Int64
	done    chan struct{}
	reason  string
}

const maxFrame = 256 << 10 // coalesce output up to this many bytes per frame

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
	if t.onOut != nil {
		t.onOut()
	}
	return len(b), nil
}

func (t *term) size() (int, int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows, nil
}

func (t *term) resize(cols, rows int) {
	t.mu.Lock()
	changed := cols != t.cols || rows != t.rows
	t.cols, t.rows = cols, rows
	t.mu.Unlock()
	if changed {
		select {
		case t.resized <- struct{}{}:
		default:
		}
	}
}

// input types b into the window. Writes are serialised: one Attach
// inputLoop reads the pipe.
func (t *term) input(b []byte) {
	t.inMu.Lock()
	defer t.inMu.Unlock()
	t.inW.Write(b)
}

func (t *term) start(addr, sid, window string, clear bool) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	inR, inW := io.Pipe()
	t.inW = inW
	go t.pump()
	go func() {
		res, err := rexattach.Attach(ctx, rexattach.Options{
			Addr: addr, SessionID: sid, Window: window, NoDetach: true, Clear: clear,
			Version: "p15", In: inR, Out: t, Size: t.size, Resized: t.resized,
		})
		t.reason = res.Reason
		if err != nil && ctx.Err() == nil {
			t.reason = err.Error()
		}
		log.Printf("term %s (%s): ended after %v: %q err=%v first-out=%v", t.id, window, time.Since(t.opened).Round(time.Millisecond), res.Reason, err, time.Duration(t.painted.Load()).Round(time.Millisecond))
		inR.Close()
		close(t.done)
		t.app.Event.Emit("term-end", map[string]string{"id": t.id, "reason": t.reason})
	}()
}

func (t *term) stop() {
	if t.cancel != nil {
		t.cancel()
	}
	t.inW.Close()
}

// pump hands the window's output to the frontend, coalescing what piled up.
func (t *term) pump() {
	var conn *application.StreamConn
	// Wait for the frontend: an event emitted before it subscribed is lost
	// (events are fire-and-forget), and so would be the first screen.
	if t.transport == "stream" {
		select {
		case conn = <-t.conn:
		case <-t.done:
			return
		}
	} else {
		select {
		case <-t.ready:
		case <-t.done:
			return
		}
	}
	for {
		var b []byte
		select {
		case b = <-t.out:
		case <-t.done:
			if conn != nil {
				conn.Close()
			}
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
		if t.painted.Load() == 0 {
			t.painted.Store(int64(time.Since(t.opened)))
		}
		t.bytes.Add(int64(len(b)))
		if conn != nil {
			if err := conn.Send(b); err != nil {
				t.stop()
				return
			}
			continue
		}
		t.app.Event.Emit("term:"+t.id, base64.StdEncoding.EncodeToString(b))
	}
}
