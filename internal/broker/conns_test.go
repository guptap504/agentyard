//go:build !windows

package broker

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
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

// What an agent leaves unfinished on all its connections is bounded too, and
// room comes back when they go.
func TestUnfinishedLines(t *testing.T) {
	h := newHarness(t)
	lines := wire.NewBudget(1 << 20)
	hello := `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"proto":` + strconv.Itoa(wire.Proto) + `}}` + "\n"
	open := func() net.Conn {
		c, srv := net.Pipe()
		go h.b.serveConn(t.Context(), "frontend", srv, lines)
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(c, hello); err != nil {
			t.Fatal(err)
		}
		if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		return c
	}
	var cs []net.Conn
	for range 8 {
		c := open()
		defer c.Close()
		if _, err := c.Write(bytes.Repeat([]byte("x"), 600<<10)); err != nil { // all of it is read
			t.Fatal(err)
		}
		cs = append(cs, c)
	}
	if lines.Take(600 << 10) {
		t.Error("the unfinished lines count for nothing")
	}
	// The ones that didn't fit still work once their line ends.
	if _, err := io.WriteString(cs[7], "\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if s, err := bufio.NewReader(cs[7]).ReadString('\n'); err != nil || !strings.Contains(s, "host_recv") {
		t.Errorf("a ping after it: %q, %v", s, err)
	}
	for _, c := range cs {
		c.Close()
	}
	for try := 0; !lines.Take(1 << 20); try++ {
		if try > 200 {
			t.Fatal("closed connections keep their share")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
