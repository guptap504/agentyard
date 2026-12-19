package main

// Session: one link connection (one ssh process, one socket) carrying
// newline-delimited JSON-RPC 2.0 in both directions. Either side may send
// requests; a response is the ack.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"agentyard-spike/p7/wire"
)

var errClosed = errors.New("link closed")

type Handler func(s *Session, m *wire.Message)

// countReader marks the session alive on every byte read, not every message:
// a 15 MB line that takes 10 s to arrive must not look like a dead link.
type countReader struct {
	r    io.Reader
	last *atomic.Int64
	n    *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.last.Store(time.Now().UnixNano())
		c.n.Add(int64(n))
	}
	return n, err
}

type Session struct {
	Name string
	r    *wire.Reader
	w    *wire.Writer

	mu      sync.Mutex
	pending map[string]func(*wire.Message, error)
	nextID  int64

	done      chan struct{}
	closeOnce sync.Once
	cause     error
	closer    func()

	lastRecv  atomic.Int64
	bytesIn   atomic.Int64
	Opened    time.Time
	PeerHost  string
	PeerInc   string
	badLines  atomic.Int64
	logf      func(format string, a ...any)
	helloDone atomic.Bool

	lastMsg   int64
	MaxMsgGap atomic.Int64 // longest wait between whole messages (what message-level liveness would see)

	q chan *wire.Message
}

func NewSession(name string, r io.Reader, w io.Writer, closer func(), logf func(string, ...any)) *Session {
	s := &Session{Name: name, w: wire.NewWriter(w), pending: map[string]func(*wire.Message, error){},
		done: make(chan struct{}), closer: closer, Opened: time.Now(), logf: logf}
	s.lastRecv.Store(time.Now().UnixNano())
	s.r = wire.NewReader(countReader{r, &s.lastRecv, &s.bytesIn})
	s.q = make(chan *wire.Message, 8192)
	go s.writer()
	return s
}

func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Cause() error {
	<-s.done
	return s.cause
}

func (s *Session) Close(cause error) {
	s.closeOnce.Do(func() {
		s.cause = cause
		close(s.done)
		if s.closer != nil {
			s.closer()
		}
		s.mu.Lock()
		p := s.pending
		s.pending = map[string]func(*wire.Message, error){}
		s.mu.Unlock()
		for _, cb := range p {
			cb(nil, errClosed)
		}
	})
}

func (s *Session) IsClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Run reads until the connection fails. Requests and notifications are
// handled in arrival order on this goroutine, so handlers must not block.
func (s *Session) Run(h Handler) error {
	for {
		m, err := s.r.Next()
		if err != nil {
			var le *wire.LineError
			if errors.As(err, &le) {
				// Before hello this is usually shell rc noise on stdout
				// ("Welcome to…"); after it, a real protocol error.
				n := s.badLines.Add(1)
				s.logf("%s: skipped bad line %d (hello=%v): %v", s.Name, le.Line, s.helloDone.Load(), le.Err)
				if n > 1000 {
					s.Close(fmt.Errorf("too many bad lines"))
					return s.Cause()
				}
				if len(le.ID) > 0 && s.helloDone.Load() {
					var we *wire.Error
					if errors.As(le.Err, &we) {
						_ = s.send(&wire.Message{ID: le.ID, Error: we})
					} else {
						_ = s.send(&wire.Message{ID: le.ID, Error: &wire.Error{Code: wire.CodeInvalidRequest, Message: le.Err.Error()}})
					}
				}
				continue
			}
			s.Close(fmt.Errorf("read: %w", err))
			return s.Cause()
		}
		now := time.Now().UnixNano()
		if s.lastMsg != 0 && now-s.lastMsg > s.MaxMsgGap.Load() {
			s.MaxMsgGap.Store(now - s.lastMsg)
		}
		s.lastMsg = now
		if m.IsResponse() {
			key := string(m.ID)
			s.mu.Lock()
			cb := s.pending[key]
			delete(s.pending, key)
			s.mu.Unlock()
			if cb != nil {
				cb(m, nil)
			}
			continue
		}
		h(s, m)
	}
}

// CallAsync sends a request; cb runs once with the response or errClosed.
func (s *Session) CallAsync(method string, params any, cb func(*wire.Message, error)) error {
	s.mu.Lock()
	if s.IsClosed() {
		s.mu.Unlock()
		cb(nil, errClosed)
		return errClosed
	}
	s.nextID++
	id := s.nextID
	key := strconv.FormatInt(id, 10)
	s.pending[key] = cb
	s.mu.Unlock()
	m, err := wire.NewRequest(id, method, params)
	if err == nil {
		err = s.send(m)
	}
	if err != nil {
		s.mu.Lock()
		_, still := s.pending[key]
		delete(s.pending, key)
		s.mu.Unlock()
		if still {
			cb(nil, errClosed)
		}
		return err
	}
	return nil
}

func (s *Session) Call(ctx context.Context, method string, params any) (*wire.Message, error) {
	ch := make(chan struct {
		m   *wire.Message
		err error
	}, 1)
	_ = s.CallAsync(method, params, func(m *wire.Message, err error) {
		ch <- struct {
			m   *wire.Message
			err error
		}{m, err}
	})
	select {
	case r := <-ch:
		return r.m, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Session) Notify(method string, params any) error {
	m, err := wire.NewNotification(method, params)
	if err != nil {
		return err
	}
	return s.send(m)
}

func (s *Session) Respond(id json.RawMessage, result any) {
	m, err := wire.NewResult(id, result)
	if err == nil {
		err = s.send(m)
	}
	_ = err
}

func (s *Session) RespondErr(id json.RawMessage, code int, msg string) {
	_ = s.send(&wire.Message{ID: id, Error: &wire.Error{Code: code, Message: msg}})
}

// Keepalive sends an app-level ping every interval and closes the session if
// no byte has arrived for interval*misses. Pings are fire-and-forget: a
// blocked writer (full pipe on a black-holed TCP link) must not stop the
// check.
func (s *Session) Keepalive(interval time.Duration, misses int, onDead func(idle time.Duration)) {
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			idle := time.Since(time.Unix(0, s.lastRecv.Load()))
			if idle > interval*time.Duration(misses) {
				if onDead != nil {
					onDead(idle)
				}
				s.Close(fmt.Errorf("keepalive: nothing received for %s", idle.Round(time.Millisecond)))
				return
			}
			if len(s.q) < cap(s.q)/2 {
				s.CallAsync("ping", map[string]int64{"t": time.Now().UnixNano()}, func(*wire.Message, error) {})
			}
		}
	}
}

// All writes go through one writer goroutine, so the read loop (and its
// handlers) never blocks on a slow or black-holed link: bytes keep being
// read, which is what keeps the link alive in Keepalive.
func (s *Session) writer() {
	for {
		select {
		case <-s.done:
			return
		case m := <-s.q:
			if err := s.w.Send(m); err != nil {
				s.Close(fmt.Errorf("write: %w", err))
				return
			}
		}
	}
}

func (s *Session) send(m *wire.Message) error {
	select {
	case <-s.done:
		return errClosed
	case s.q <- m:
		return nil
	}
}

// NotifyQ queues a best-effort notification; when the queue is full it is
// dropped and false returned (progress, card deltas).
func (s *Session) NotifyQ(method string, params any) bool {
	m, err := wire.NewNotification(method, params)
	if err != nil {
		return false
	}
	if len(s.q) > cap(s.q)*3/4 {
		return false
	}
	select {
	case s.q <- m:
		return true
	default:
		return false
	}
}
