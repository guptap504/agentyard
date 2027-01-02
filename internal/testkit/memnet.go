package testkit

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"
)

// Net is a network within a test, for one that runs on a clock of its own
// (testing/synctest): time there goes on only while nobody waits for the
// real network.
type Net struct {
	mu sync.Mutex
	at map[string]chan net.Conn
	to *http.Transport
}

// NewNet is an empty one; it ends with the test.
func NewNet(t testing.TB) *Net {
	n := &Net{at: map[string]chan net.Conn{}}
	n.to = &http.Transport{DialContext: n.dial}
	t.Cleanup(n.to.CloseIdleConnections)
	return n
}

// Transport reaches what's served there, and nothing else.
func (n *Net) Transport() *http.Transport { return n.to }

// Serve has h answer, till the test ends, at the URL returned.
func (n *Net) Serve(t testing.TB, h http.Handler) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := &memListener{addr: fmt.Sprintf("127.0.0.1:%d", 40001+len(n.at)), in: make(chan net.Conn), over: make(chan struct{})}
	n.at[l.addr] = l.in
	s := &http.Server{Handler: h}
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Serve(l) }()
	t.Cleanup(func() { n.to.CloseIdleConnections(); _ = s.Close(); <-done })
	return "http://" + l.addr
}

func (n *Net) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	n.mu.Lock()
	in := n.at[addr]
	n.mu.Unlock()
	if in == nil {
		return nil, fmt.Errorf("dial %s: connection refused", addr)
	}
	here, there := pipe(memAddr(addr))
	select {
	case in <- there:
		return here, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type memListener struct {
	addr string
	in   chan net.Conn
	once sync.Once
	over chan struct{}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.in:
		return c, nil
	case <-l.over:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error   { l.once.Do(func() { close(l.over) }); return nil }
func (l *memListener) Addr() net.Addr { return memAddr(l.addr) }

type memAddr string

func (memAddr) Network() string  { return "mem" }
func (a memAddr) String() string { return string(a) }

// stream is one way of a connection. It keeps what's written till it's read, as
// a real one does and net.Pipe doesn't.
type stream struct {
	mu   sync.Mutex
	more *sync.Cond
	buf  []byte
	end  error // for who reads, once buf is empty
	gone bool  // nobody reads it any more
	till time.Time
}

func newStream() *stream {
	s := &stream{}
	s.more = sync.NewCond(&s.mu)
	return s
}

func (s *stream) read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		switch {
		case s.gone:
			return 0, net.ErrClosed
		case !s.till.IsZero() && !time.Now().Before(s.till):
			return 0, os.ErrDeadlineExceeded
		case len(s.buf) > 0:
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			return n, nil
		case s.end != nil:
			return 0, s.end
		case len(p) == 0:
			return 0, nil
		}
		s.more.Wait()
	}
}

func (s *stream) write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone || s.end != nil {
		return 0, io.ErrClosedPipe
	}
	s.buf = append(s.buf, p...)
	s.more.Broadcast()
	return len(p), nil
}

func (s *stream) set(do func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	do()
	s.more.Broadcast()
}

type memConn struct {
	in, out *stream
	addr    net.Addr
}

func pipe(addr net.Addr) (a, b net.Conn) {
	x, y := newStream(), newStream()
	return &memConn{x, y, addr}, &memConn{y, x, addr}
}

func (c *memConn) Read(p []byte) (int, error)  { return c.in.read(p) }
func (c *memConn) Write(p []byte) (int, error) { return c.out.write(p) }
func (c *memConn) LocalAddr() net.Addr         { return c.addr }
func (c *memConn) RemoteAddr() net.Addr        { return c.addr }

func (c *memConn) Close() error {
	c.in.set(func() { c.in.gone = true })
	c.out.set(func() {
		if c.out.end == nil {
			c.out.end = io.EOF
		}
	})
	return nil
}

func (c *memConn) SetReadDeadline(t time.Time) error {
	c.in.set(func() { c.in.till = t })
	if d := time.Until(t); !t.IsZero() && d > 0 {
		time.AfterFunc(d, func() { c.in.set(func() {}) })
	}
	return nil
}

func (c *memConn) SetWriteDeadline(time.Time) error { return nil } // a write doesn't wait
func (c *memConn) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }
