package listen

import (
	"net"
	"syscall"
	"testing"
)

type full struct {
	net.Listener
	n int
}

func (f *full) Accept() (net.Conn, error) {
	if f.n++; f.n < 4 {
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return f.Listener.Accept()
}

func TestNext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
			defer c.Close()
		}
	}()
	c, err := Next(&full{Listener: ln})
	if err != nil {
		t.Fatalf("ended with no file descriptor left for a while: %v", err)
	}
	c.Close()
	ln.Close()
	if _, err := Next(ln); err == nil {
		t.Error("goes on after it's closed")
	}
}

func TestLimit(t *testing.T) {
	l := &Limit{Max: 2}
	take := func() (net.Conn, bool) { a, _ := net.Pipe(); return l.Take(a) }
	a, _ := take()
	if _, ok := take(); !ok {
		t.Fatal("no second")
	}
	if _, ok := take(); ok {
		t.Error("a third")
	}
	a.Close()
	a.Close()
	if _, ok := take(); !ok {
		t.Error("none after one closed")
	}
	if _, ok := take(); ok {
		t.Error("closing twice made room for two")
	}
}
