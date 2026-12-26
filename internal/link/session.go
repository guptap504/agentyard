package link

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

	"github.com/guptap504/agentyard/internal/wire"
)

// ErrClosed is a call on a session that has ended.
var ErrClosed = errors.New("link: session closed")

func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

// countReader stamps every byte read: liveness is judged on bytes, so a
// big line still arriving keeps the session alive (P7).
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

// session is one link connection: request/response matching both ways,
// one writer goroutine (the read loop never blocks on a write, so bytes
// keep being read on a stalled link), and byte-level keepalive.
type session struct {
	id     int64
	dialed bool // this side dialled
	r      *wire.Reader
	w      *wire.Writer
	closer func()

	mu      sync.Mutex
	pending map[string]func(*wire.Message, error)
	nextID  int64

	telling sync.Mutex // tellForwards

	q         chan *wire.Message
	work      chan *wire.Message // requests and notifications for the worker, in order
	done      chan struct{}
	closeOnce sync.Once
	cause     error
	// replaced, once set, is why the session is ending: a newer one from
	// the same host has said hello. It's set before that hello is
	// answered, so however this one ends from then on (the other end may
	// close it first, once it has the answer), it ends for that reason.
	replaced atomic.Pointer[error]

	lastRecv atomic.Int64
	bytesIn  atomic.Int64
	rtt      atomic.Int64 // the last ping round trip, ns
	opened   time.Time

	// Set once hello is done (in the read loop, before the next message
	// is read: the peer's first requests arrive right behind its hello).
	hello  atomic.Bool
	peer   atomic.Pointer[string] // the host's name in our mesh.yaml
	peerID atomic.Pointer[string] // its host_id
	badLn  atomic.Int64
}

var sessionIDs atomic.Int64

func newSession(rd io.Reader, wr io.Writer, closer func(), dialed bool) *session {
	s := &session{
		id: sessionIDs.Add(1), dialed: dialed, w: wire.NewWriter(wr), closer: closer,
		pending: map[string]func(*wire.Message, error){}, q: make(chan *wire.Message, 4096), work: make(chan *wire.Message, 4096),
		done: make(chan struct{}), opened: time.Now(),
	}
	s.lastRecv.Store(time.Now().UnixNano())
	s.r = wire.NewReader(countReader{rd, &s.lastRecv, &s.bytesIn})
	go s.writer()
	return s
}

func (s *session) peerName() string {
	if p := s.peer.Load(); p != nil {
		return *p
	}
	return ""
}

func (s *session) hostID() string {
	if p := s.peerID.Load(); p != nil {
		return *p
	}
	return ""
}

func (s *session) setPeer(name, hostID string) {
	s.peer.Store(&name)
	s.peerID.Store(&hostID)
}

func (s *session) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// close ends the session; every pending call gets ErrClosed.
func (s *session) close(cause error) {
	s.closeOnce.Do(func() {
		if r := s.replaced.Load(); r != nil {
			cause = *r
		}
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
			cb(nil, ErrClosed)
		}
	})
}

// err is why the session ended (after done).
func (s *session) err() error {
	<-s.done
	return s.cause
}

// run reads until the connection fails. Responses complete their calls;
// requests and notifications go to h in arrival order, on this goroutine,
// so h must not block (hand slow work to a worker).
func (s *session) run(h func(*session, *wire.Message)) error {
	for {
		m, err := s.r.Next()
		if err != nil {
			if le, ok := errors.AsType[*wire.LineError](err); ok {
				// Before hello this is usually login-shell noise on stdout
				// ("Welcome to…"); `link --stdio`'s leading newline ends a
				// banner's partial line, so the hello survives it.
				if s.badLn.Add(1) > 1000 {
					s.close(fmt.Errorf("%w after too many bad lines", ErrClosed))
					return s.err()
				}
				if len(le.ID) > 0 && s.hello.Load() {
					var we *wire.Error
					if !errors.As(le.Err, &we) {
						we = &wire.Error{Code: CodeTooLarge, Message: le.Err.Error()}
					}
					_ = s.send(wire.NewError(le.ID, we))
				}
				continue
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("the other end closed the link")
			}
			s.close(err)
			return s.err()
		}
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

// callAsync sends a request; cb runs once, with the response or ErrClosed.
// cb may run on the read loop: it must not block.
func (s *session) callAsync(method string, params any, cb func(*wire.Message, error)) {
	s.mu.Lock()
	if s.closed() {
		s.mu.Unlock()
		cb(nil, ErrClosed)
		return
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
			cb(nil, err)
		}
	}
}

// call waits for the response.
func (s *session) call(ctx context.Context, method string, params any) (*wire.Message, error) {
	type res struct {
		m   *wire.Message
		err error
	}
	ch := make(chan res, 1)
	s.callAsync(method, params, func(m *wire.Message, err error) { ch <- res{m, err} })
	select {
	case r := <-ch:
		return r.m, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		select {
		case r := <-ch:
			return r.m, r.err
		default:
			return nil, ErrClosed
		}
	}
}

// notify queues a best-effort notification; it is dropped (false) when the
// write queue is backed up.
func (s *session) notify(method string, params any) bool {
	m, err := wire.NewNotification(method, params)
	if err != nil || len(s.q) > cap(s.q)*3/4 {
		return false
	}
	select {
	case s.q <- m:
		return true
	default:
		return false
	}
}

func (s *session) respond(id json.RawMessage, result any) {
	m, err := wire.NewResult(id, result)
	if err != nil {
		m = wire.NewError(id, &wire.Error{Code: wire.CodeInternal, Message: err.Error()})
	}
	_ = s.send(m)
}

func (s *session) respondErr(id json.RawMessage, e *wire.Error) { _ = s.send(wire.NewError(id, e)) }

// keepalive pings every interval and ends the session when no byte has
// arrived for interval × misses. A ping isn't queued behind a backed-up
// writer: the check must keep running on a black-holed link.
func (s *session) keepalive(interval time.Duration, misses int) {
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
				s.close(fmt.Errorf("nothing received for %s (keepalive)", idle.Round(time.Millisecond)))
				return
			}
			if len(s.q) < cap(s.q)/2 {
				sent := time.Now()
				s.callAsync(MethodPing, struct{}{}, func(m *wire.Message, err error) {
					if err == nil {
						s.rtt.Store(int64(time.Since(sent)))
					}
				})
			}
		}
	}
}

// lastWords is how long a session whose write failed leaves the read loop
// to end it.
const lastWords = 2 * time.Second

func (s *session) writer() {
	for {
		select {
		case <-s.done:
			return
		case m := <-s.q:
			if err := s.w.Send(m); err != nil {
				// The other end is gone. What it said before it went tells
				// more than this error does (a login shell's banner, a
				// link_error), and closing now would throw away what of it
				// isn't read yet: the read loop ends the session when it
				// has read it.
				select {
				case <-s.done:
				case <-time.After(lastWords):
					s.close(fmt.Errorf("write: %w", err))
				}
				return
			}
		}
	}
}

func (s *session) send(m *wire.Message) error {
	select {
	case <-s.done:
		return ErrClosed
	case s.q <- m:
		return nil
	}
}
