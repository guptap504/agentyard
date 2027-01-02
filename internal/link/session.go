package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/wire"
)

// ErrClosed is a call on a session that has ended.
var ErrClosed = errors.New("link: session closed")

// session is one link that's up, or about to be. Both ends have the same:
// a connection to a message server, which is the other's for the one that
// dialled and its own for the other one.
type session struct {
	peer   string // the host's name in our mesh.yaml
	id     string // its host id
	build  Build
	dialed bool   // from here
	as     string // what it calls us (only if it dialled)

	me     string
	nc     *nats.Conn
	conn   net.Conn      // the message server's end for it (only if it dialled)
	inbox  string        // what the names of answers to kept messages begin with
	heard  *atomic.Int64 // bytes, all in all
	rtt    atomic.Int64  // ns
	opened time.Time
	cut    func() // ends the connection

	ready chan struct{} // closed once it's its host's current session
	ctx   context.Context
	done  context.CancelCauseFunc
	once  sync.Once

	mu   sync.Mutex
	subs []*nats.Subscription

	telling sync.Mutex // tellForwards
}

var sessions atomic.Int64

func (m *Manager) newSession(peer, id string, b Build, nc *nats.Conn, heard *atomic.Int64, cut func()) *session {
	s := &session{peer: peer, id: id, build: b, me: m.hostID, nc: nc, heard: heard, cut: cut, opened: time.Now(), ready: make(chan struct{})}
	s.inbox = bus.Inbox(s.me) + ".kept-" + strconv.FormatInt(sessions.Add(1), 10)
	s.ctx, s.done = context.WithCancelCause(context.Background())
	return s
}

// close ends the session. When it returns, nothing more comes in on it.
func (s *session) close(why error) {
	s.once.Do(func() {
		s.done(why)
		s.cut()
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, sub := range s.subs {
			_ = sub.Unsubscribe() // the connection may be closed: fine
		}
	})
}

func (s *session) why() error { return context.Cause(s.ctx) }

// listen takes what the other end sends from now on.
func (m *Manager) listen(s *session) error {
	if err := m.subscribe(s); err != nil {
		return err
	}
	return s.nc.FlushTimeout(m.o.HelloTimeout)
}

func (m *Manager) subscribe(s *session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return ErrClosed
	}
	for name, take := range map[string]nats.MsgHandler{
		bus.To(s.me, s.id, "*"):  func(msg *nats.Msg) { m.kept(s, msg) },
		bus.Now(s.me, s.id, "*"): func(msg *nats.Msg) { m.now(s, msg) },
		s.inbox + ".*":           func(msg *nats.Msg) { m.answered(s, msg) },
	} {
		sub, err := s.nc.Subscribe(name, take)
		if err != nil {
			return err
		}
		_ = sub.SetPendingLimits(-1, -1) // the sender sees to how much there is
		s.subs = append(s.subs, sub)
	}
	return nil
}

// what is a message's last name.
func what(msg *nats.Msg) string { return msg.Subject[strings.LastIndexByte(msg.Subject, '.')+1:] }

// tell sends a message for now, without waiting.
func (s *session) tell(what string, params any) bool {
	return s.ctx.Err() == nil && s.nc.Publish(bus.Now(s.id, s.me, what), asJSON(params)) == nil
}

// call sends a message for now and waits for its answer. An error is a
// *wire.Error if the other end gave it.
func (s *session) call(ctx context.Context, what string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	msg, err := s.nc.RequestWithContext(ctx, bus.Now(s.id, s.me, what), asJSON(params))
	if err != nil {
		if s.ctx.Err() != nil || !errors.Is(err, ctx.Err()) {
			return nil, ErrClosed
		}
		return nil, err
	}
	a := readAnswer(msg)
	if a.Error != nil {
		return nil, a.Error
	}
	return a.Result, nil
}

func readAnswer(msg *nats.Msg) (a answer) {
	if err := json.Unmarshal(msg.Data, &a); err != nil {
		a.Error = &wire.Error{Code: wire.CodeInternal, Message: "an answer that can't be read: " + err.Error()}
	}
	return a
}

// answer answers a message with v, or err.
func (s *session) answer(msg *nats.Msg, v any, err error) {
	// The name to answer to is the sender's to choose: it's to be its own.
	if !strings.HasPrefix(msg.Reply, bus.Inbox(s.id)+".") {
		return
	}
	a, ok := v.(answer)
	if !ok {
		raw, jerr := json.Marshal(v)
		if a.Result = raw; err == nil && jerr != nil {
			err = &wire.Error{Code: wire.CodeInternal, Message: jerr.Error()}
		}
	}
	if err != nil {
		we, ok := errors.AsType[*wire.Error](err)
		if !ok {
			we = &wire.Error{Code: wire.CodeToolError, Message: err.Error()}
		}
		a = answer{Error: we}
	}
	raw := asJSON(a)
	if len(raw) > bus.MaxPayload {
		raw = asJSON(answer{Error: &wire.Error{Code: CodeTooLarge, Message: fmt.Sprintf("the answer is %.1f MiB, over the link's %d MiB cap", float64(len(raw))/(1<<20), bus.MaxPayload>>20)}})
	}
	_ = s.nc.Publish(msg.Reply, raw) // a link that's gone: it asks again, or no longer waits
}

// keepalive pings, and ends the session once misses intervals have passed
// without a byte. It counts them by its own clock's ticks: a computer that
// slept has missed none.
func (s *session) keepalive(every time.Duration, misses int) {
	t := time.NewTicker(every)
	defer t.Stop()
	last, missed := s.heard.Load(), 0
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if now := s.heard.Load(); now != last {
			last, missed = now, 0
		} else if missed++; missed >= misses {
			s.close(fmt.Errorf("nothing received for %s (keepalive)", every*time.Duration(misses)))
			return
		}
		s.tell(methodPing, time.Now().UnixNano())
	}
}

// counter counts the bytes read.
type counter struct {
	r io.Reader
	n atomic.Int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// wired is a dialled connection, for the message server's client. Writes
// don't wait for the line: the client can't be closed, nor told anything
// else, while one of its writes waits. What may be on its way is limited by
// those who send.
type wired struct {
	Conn
	r io.Reader

	mu     sync.Mutex
	cond   sync.Cond
	buf    []byte
	closed bool

	end   sync.Once
	gone  chan struct{} // closed when it has ended, for cause
	cause error
}

func newWired(c Conn, r io.Reader) *wired {
	w := &wired{Conn: c, r: r, gone: make(chan struct{})}
	w.cond.L = &w.mu
	go w.pump()
	return w
}

func (w *wired) over(why error) {
	w.end.Do(func() { w.cause = why; close(w.gone) })
}

func (w *wired) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if errors.Is(err, io.EOF) {
		w.over(errGone)
	} else if err != nil {
		w.over(err)
	}
	return n, err
}

func (w *wired) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, net.ErrClosed
	}
	w.buf = append(w.buf, p...)
	w.cond.Signal()
	return len(p), nil
}

// lastWords is how long an end that can't be written to any more may still
// be read: what it said before it went (a login shell's banner, a
// link_error) tells more than the write's error does.
const lastWords = 2 * time.Second

func (w *wired) pump() {
	for {
		w.mu.Lock()
		for len(w.buf) == 0 && !w.closed {
			w.cond.Wait()
		}
		buf, closed := w.buf, w.closed
		w.buf = nil
		w.mu.Unlock()
		if closed {
			return
		}
		if _, err := w.Conn.Write(buf); err != nil {
			time.AfterFunc(lastWords, func() {
				w.over(fmt.Errorf("write: %w", err))
				w.Close()
			})
			return
		}
	}
}

func (w *wired) Close() error {
	w.mu.Lock()
	w.closed = true
	w.cond.Signal()
	w.mu.Unlock()
	return w.Conn.Close()
}

func (w *wired) LocalAddr() net.Addr              { return nil }
func (w *wired) RemoteAddr() net.Addr             { return nil }
func (w *wired) SetDeadline(time.Time) error      { return nil } // the opening has one of its own
func (w *wired) SetReadDeadline(time.Time) error  { return nil }
func (w *wired) SetWriteDeadline(time.Time) error { return nil }
