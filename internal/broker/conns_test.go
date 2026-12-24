//go:build !windows

package broker

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An agent that opens connections and says nothing holds only so many of the
// daemon's file descriptors, and not for long.
func TestIdleConnections(t *testing.T) {
	defer func(d time.Duration) { helloWait = d }(helloWait)
	helloWait = 300 * time.Millisecond
	dir, err := os.MkdirTemp("/tmp", "ay") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := newHarness(t)
	go h.b.serveAgent(t.Context(), "frontend", ln)
	var cs []net.Conn
	for i := 0; i < maxConns+20; i++ {
		c, err := net.Dial("unix", path)
		for try := 0; err != nil && try < 100; try++ { // its queue is full
			time.Sleep(5 * time.Millisecond)
			c, err = net.Dial("unix", path)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		cs = append(cs, c)
	}
	for i, c := range cs {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("connection %d is still open: %v", i, err)
		}
	}
}
