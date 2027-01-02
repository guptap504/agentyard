package linktest

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
)

// A line that ends after each number of bytes in turn, from either side: no
// place to break is special, not in the middle of who's who nor in an answer.
func TestEveryPlaceToBreak(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b := pair(t)
		quickly(a, b)
		b.reply = true
		lines, step := pick(50, 120, 2000), pick(83, 37, 3)
		first := 1 + r.Int64N(int64(step))
		n.faults(func(_, _ string, nth int) (f fault) {
			at := first + int64(nth/2*step)
			switch {
			case nth >= lines:
			case nth%2 == 0:
				f.cutUp = at
			default:
				f.cutDown = at
			}
			return f
		})
		b.start()
		a.start()
		for i := 0; n.dialled("a", "b") < lines; i++ { // there's always something to say
			if a.waiting("b") < 10 {
				a.task("b", fmt.Sprintf("t-%d", i), "hello")
			}
			time.Sleep(5 * time.Millisecond)
		}
		n.settle(t)
	})
}

// A message that takes longer than a dead line is given still arrives on the
// one line, and what goes the other way meanwhile isn't held up.
func TestSlowLine(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	a.tune, b.tune = nil, nil // with the daemon's own times
	n.faults(func(string, string, int) fault { return fault{rate: 1_000_000} })
	b.start()
	a.start()
	linked(t, a, b)
	size := pick(4, 10, 15) << 20
	at := time.Now()
	a.task("b", "t-big", strings.Repeat("0123456789abcdef", size/16))
	for i := range 20 {
		b.task("a", fmt.Sprintf("t-%d", i), "small")
	}
	until(t, 30*time.Second, "what goes the other way", func() bool { a.book.mu.Lock(); defer a.book.mu.Unlock(); return len(a.got) == 20 })
	b.book.mu.Lock()
	if b.got["a task t-big"] != nil {
		t.Error("what goes the other way waited for the big one")
	}
	b.book.mu.Unlock()
	n.settle(t)
	if took := time.Since(at); took < time.Duration(size)*time.Second/1_100_000 {
		t.Errorf("%d bytes took only %s: the line isn't slow", size, took)
	}
	if k := n.dialled("a", "b"); k != 1 || a.downs("b", at)+b.downs("a", at) > 0 {
		t.Errorf("the link was made %d times, and went down %d and %d times", k, a.downs("b", at), b.downs("a", at))
	}
}

// Both ends give up a line that says nothing any more, soon, also one on which
// only one way is silent, and go on with another.
func TestSilentLine(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]bool{"quick": false, "with the daemon's times": true} {
		for which, ways := range map[string][2]bool{"both ways": {true, true}, "to the far end": {true, false}, "from the far end": {false, true}} {
			if own && which != "both ways" && testing.Short() {
				continue
			}
			t.Run(name+", "+which, func(t *testing.T) {
				t.Parallel()
				n, a, b := pair(t)
				quickly(a, b)
				limit := quickDead
				if own {
					a.tune, b.tune, limit = nil, nil, dead
				}
				b.start()
				a.start()
				linked(t, a, b)
				a.task("b", "t-1", "before")
				n.settle(t)
				at := time.Now()
				n.each("", "", func(l *line) {
					for i, w := range []*way{l.up, l.down} {
						if ways[i] {
							w.mu.Lock()
							w.mute = w.n // from the next byte on
							w.mu.Unlock()
						}
					}
				})
				a.task("b", "t-2", "into the void")
				b.task("a", "t-3", "and back")
				until(t, 3*limit, "both ends to notice", func() bool { return a.downs("b", at) > 0 || n.dialled("a", "b") > 1 })
				if d := time.Since(at); d > limit {
					t.Errorf("a silent line was noticed after %s, not within %s", d, limit)
				}
				n.settle(t)
			})
		}
	}
}

// Whatever the far end's shell prints first, the link comes up behind it.
func TestBanners(t *testing.T) {
	t.Parallel()
	all := append([]string{strings.Repeat("All rights reserved. ", 50_000), strings.Repeat("motd\n", 900)}, banners...)
	behind(t, all)
}

// Also when it reads like the link's own words.
func TestBannersLikeALink(t *testing.T) {
	t.Parallel()
	whole(t)
	behind(t, []string{
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n",
		"INFO {\"server_id\":\"x\",\"version\":\"9.9.9\",\"max_payload\":1}\r\n",
		"PING\r\nPONG\r\n-ERR 'Authorization Violation'\r\n",
	})
}

func behind(t *testing.T, banners []string) {
	for i, banner := range banners {
		t.Run(fmt.Sprintf("%d %.12q", i, banner), func(t *testing.T) {
			t.Parallel()
			n, a, b := pair(t)
			n.faults(func(string, string, int) fault { return fault{banner: banner} })
			b.start()
			a.start()
			linked(t, a, b)
			a.task("b", "t-1", "hello")
			b.task("a", "t-1", "hello")
			n.settle(t)
			if k := n.dialled("a", "b"); k != 1 {
				t.Errorf("it took %d lines", k)
			}
		})
	}
}

// Something a shell's startup left running prints into the line later on: all
// arrives nevertheless.
func TestNoiseInTheMiddle(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b := pair(t)
		quickly(a, b)
		b.reply = true
		seed := r.Uint64()
		n.faults(func(_, _ string, nth int) fault {
			if nth > 20 {
				return fault{}
			}
			return fault{noise: time.Duration(1+rand.New(rand.NewPCG(seed, uint64(nth))).IntN(150)) * time.Millisecond}
		})
		b.start()
		a.start()
		talk(a, "b", 60, r, 10*time.Millisecond)
		n.settle(t)
	})
}

// A machine that answers with something else for ever is told of in words, the
// daemon doesn't keep what it says, and its other links don't suffer.
func TestNoLinkButNoise(t *testing.T) {
	t.Parallel()
	for name, said := range map[string]string{"lines": "Welcome\n", "no lines": "yyyyyyyyyyyyyyyy", "nothing": "", "zeros": "\x00\x00\x00\x00"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := newNetwork()
			a, c := n.add(t, "a", ">b", ">c"), n.add(t, "c", "a")
			a.tune = append(a.tune, func(o *link.Options) { o.HelloTimeout = time.Second })
			n.add(t, "b", "a") // never started: what answers is the banner
			n.faults(func(_, to string, _ int) fault {
				if to == "b" {
					return fault{banner: strings.Repeat(said, 4<<20/max(len(said), 1))}
				}
				return fault{}
			})
			c.start()
			a.start()
			until(t, 10*time.Second, "a reason", func() bool { return a.lastError("b") != "" })
			if e := a.lastError("b"); len(e) > 1000 || strings.ContainsAny(e, "\x00\x1b\x07") {
				t.Errorf("the reason is %d bytes: %.200q", len(e), e)
			}
			at := time.Now()
			linked(t, a, c)
			a.task("c", "t-1", "hello")
			n.settle(t)
			if a.up("b") || a.downs("c", at) > 0 {
				t.Errorf("b is up: %t; c went down %d times", a.up("b"), a.downs("c", at))
			}
		})
	}
}

// What gets to a daemon's socket and isn't a link is let go, and disturbs no
// other.
func TestStrangersAtTheSocket(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	b.tune = append(b.tune, func(o *link.Options) { o.HelloTimeout = time.Second })
	b.start()
	a.start()
	linked(t, a, b)
	at := time.Now()
	var wg sync.WaitGroup
	for _, says := range []string{
		"", "\n", "GET / HTTP/1.1\r\nHost: x\r\n\r\n", "\x16\x03\x01\x02\x00\x01", `{"jsonrpc":"2.0","id":1,"method":"hel`,
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"hello\"}\n", "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"task\",\"params\":{\"key\":\"task:t-1\",\"task_id\":\"t-1\",\"from\":\"x\",\"to\":\"y\"}}\n",
		"CONNECT {}\r\nPING\r\nSUB > 1\r\n", "CONNECT {\"user\":\"a\",\"verbose\":true}\r\nPUB to.x.task 2\r\nhi\r\n", "PUB x 99999999999\r\n",
		strings.Repeat("x", 20<<20), strings.Repeat("{}\n", 5000), strings.Repeat("[", 1<<20) + "\n",
	} {
		wg.Go(func() {
			c, err := net.Dial("unix", link.SocketPath(b.dir))
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(8 * time.Second))
			wg.Go(func() { io.Copy(c, strings.NewReader(says)) })
			if _, err := io.Copy(io.Discard, c); errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("one that said %.40q is still there", says)
			}
		})
	}
	wg.Wait()
	a.task("b", "t-1", "hello")
	b.task("a", "t-1", "hello")
	n.settle(t)
	if d := a.downs("b", at) + b.downs("a", at); d > 0 {
		t.Errorf("the link that was there went down %d times", d)
	}
}
