package clientapi

import (
	"context"
	"io"
	"sync"
)

// screen is an attached terminal.
type screen struct {
	s    *server
	id   string
	at   Terminal
	p    AttachParams
	ctx  context.Context
	stop context.CancelFunc

	in      *typed
	resized chan struct{}
	focus   chan bool

	mu         sync.Mutex
	cols, rows int
	unacked    int
	room       chan struct{}
}

func newScreen(s *server, id string, at Terminal, p AttachParams) *screen {
	t := &screen{s: s, id: id, at: at, p: p, cols: p.Cols, rows: p.Rows,
		resized: make(chan struct{}, 1), focus: make(chan bool, 1), room: make(chan struct{}, 1)}
	t.ctx, t.stop = context.WithCancel(s.ctx)
	t.in = &typed{more: make(chan struct{}, 1), done: t.ctx.Done()}
	return t
}

func (t *screen) run() (string, bool) {
	why, closed := t.at.Run(t.ctx, Screen{
		In: t.in, Out: t, Resized: t.resized, Focus: t.focus, ReadOnly: t.p.ReadOnly, History: t.p.History,
		Size: func() (int, int, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			return t.cols, t.rows, nil
		},
		Grid: func(cols, rows int) { _ = t.s.note(NoteResized, Resized{t.id, cols, rows}) },
	})
	if t.ctx.Err() != nil {
		return "detached", false
	}
	return why, closed
}

func (t *screen) resize(cols, rows int) {
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	t.mu.Unlock()
	latest(t.resized, struct{}{})
}

// latest puts v in ch, of one place, in the stead of one not taken yet.
func latest[T any](ch chan T, v T) {
	for {
		select {
		case ch <- v:
			return
		default:
		}
		select {
		case <-ch:
		default:
		}
	}
}

func (t *screen) acked(n int) {
	t.mu.Lock()
	t.unacked = max(0, t.unacked-max(0, n))
	t.mu.Unlock()
	latest(t.room, struct{}{})
}

const chunk = 32 << 10

// Write sends output, waiting while the app has a window's worth to show.
// Meanwhile the terminal's server drops what piles up, and then sends the
// screen anew.
func (t *screen) Write(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		c := b[:min(len(b), chunk)]
		for w := t.p.Window; w > 0; {
			t.mu.Lock()
			full := t.unacked >= w
			if !full {
				c = c[:min(len(c), w-t.unacked)]
				t.unacked += len(c)
			}
			t.mu.Unlock()
			if !full {
				break
			}
			select {
			case <-t.room:
			case <-t.ctx.Done():
				return n, t.ctx.Err()
			}
		}
		if t.ctx.Err() != nil { // nothing comes after a detach but its end
			return n, t.ctx.Err()
		}
		if err := t.s.note(NoteOutput, Output{t.id, c}); err != nil {
			return n, err
		}
		n += len(c)
		b = b[len(c):]
	}
	return n, nil
}

// typed is what the app typed and the terminal hasn't taken yet.
type typed struct {
	mu   sync.Mutex
	b    []byte
	more chan struct{}
	done <-chan struct{}
}

func (t *typed) add(b []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.b)+len(b) > maxInput {
		return &Failure{KindBusy, "the terminal takes no more input for now"}
	}
	t.b = append(t.b, b...)
	latest(t.more, struct{}{})
	return nil
}

func (t *typed) Read(p []byte) (int, error) {
	for {
		t.mu.Lock()
		n := copy(p, t.b)
		t.b = t.b[n:]
		t.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		select {
		case <-t.more:
		case <-t.done:
			return 0, io.EOF
		}
	}
}
