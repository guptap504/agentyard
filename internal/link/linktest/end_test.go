package linktest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
)

// Not parallel: these count what the whole program has.

func stacks() string {
	var b bytes.Buffer
	pprof.Lookup("goroutine").WriteTo(&b, 1)
	return b.String()
}

// openFiles are how many this program has (-1: it can't be told).
func openFiles() int {
	e, err := os.ReadDir("/dev/fd")
	if err != nil {
		return -1
	}
	return len(e)
}

// nothingLeft runs f and waits for the goroutines and open files to be as many
// as before it.
func nothingLeft(t *testing.T, limit time.Duration, f func()) {
	t.Helper()
	runtime.GC()
	routines, open := runtime.NumGoroutine(), openFiles()
	f()
	for end := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
		r, o := runtime.NumGoroutine(), openFiles()
		if r <= routines && o <= open {
			return
		}
		if time.Now().After(end) {
			t.Errorf("%d goroutines more, and %d files:\n%s", r-routines, o-open, stacks())
			return
		}
	}
}

// Nothing is left of links that ended, whatever they were at: no goroutine, no
// file, no socket.
func TestNothingIsLeft(t *testing.T) {
	warm(t)
	nothingLeft(t, 5*time.Second, func() {
		for range pick(2, 4, 100) {
			n, a, b := pair(t)
			quickly(a, b)
			b.reply = true
			b.ask = func(ctx context.Context, _ string) (any, error) { <-ctx.Done(); return nil, ctx.Err() }
			b.start()
			a.start()
			linked(t, a, b)
			for i := range 30 {
				a.task("b", fmt.Sprint("t-", i), "hello")
			}
			over := make(chan struct{})
			go func() { defer close(over); control(context.Background(), a, "b", "x") }()
			time.Sleep(10 * time.Millisecond)
			n.each("", "", (*line).mute) // and one line that hangs
			a.task("b", "t-mute", "hello")
			time.Sleep(quickDead)
			a.close()
			b.close()
			within(t, 5*time.Second, "who asked to be told", func() { <-over })
			n.cut()
			for _, d := range []*daemon{a, b} {
				if _, err := net.Dial("unix", link.SocketPath(d.dir)); err == nil {
					t.Errorf("%s's socket still answers", d.name)
				}
			}
		}
	})
}

// A connection that never said who it is ends with the link too, not when its
// time to say so is up.
func TestNothingIsLeftOfAStranger(t *testing.T) {
	whole(t)
	warm(t)
	nothingLeft(t, 3*time.Second, func() {
		_, _, b := pair(t)
		b.tune = nil // with the daemon's own times
		b.start()
		c, err := net.Dial("unix", link.SocketPath(b.dir))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		time.Sleep(50 * time.Millisecond)
		b.close()
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.Copy(io.Discard, c); err != nil {
			t.Errorf("the connection is still there: %v", err)
		}
	})
}

// A link that was never run, or whose host was never there, ends too.
func TestNothingIsLeftOfNoLink(t *testing.T) {
	warm(t)
	nothingLeft(t, 5*time.Second, func() {
		for _, banner := range []string{"", "Welcome\n"} {
			n, a, _ := pair(t)
			n.faults(func(string, string, int) fault { return fault{banner: strings.Repeat(banner, 10), muteUp: 1} })
			a.start()
			a.task("b", "t-1", "hello")
			time.Sleep(200 * time.Millisecond)
			a.close()
			n.cut()
		}
	})
}

// warm has what a program makes once be there before it's counted.
func warm(t *testing.T) {
	n, a, b := pair(t)
	b.start()
	a.start()
	a.task("b", "t-1", "hello")
	n.settle(t)
	a.close()
	b.close()
	n.cut()
	time.Sleep(50 * time.Millisecond)
}
