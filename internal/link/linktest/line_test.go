package linktest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
)

// fault is what's wrong with one line. The zero fault is a good line.
type fault struct {
	refuse error // the dial fails
	banner string
	// The line ends, or goes silent without ending, once this many bytes have
	// come through: from the dialer (up), or to it (down). 0: it doesn't.
	cutUp, cutDown, muteUp, muteDown int64
	rate                             int           // bytes a second, each way
	chunk                            int           // no read gets more at once
	noise                            time.Duration // something prints a line into it after this long
}

// way is one direction of a line. It holds as much as a pipe does, and then
// its writer waits.
type way struct {
	mu        sync.Mutex
	more      *sync.Cond
	buf       []byte
	n         int64 // bytes that came through
	cut, mute int64
	rate      int
	chunk     int
	next      time.Time // when the next byte may come, with a rate
	ended     bool      // nothing more is written
	gone      bool      // nothing more is read
	void      bool      // nor does who writes notice
	held      bool      // nothing comes through for now
	onCut     func()
	through   *atomic.Int64 // the network's
}

const pipeSize = 64 << 10

func newWay(cut, mute int64, rate, chunk int) *way {
	w := &way{cut: cut, mute: mute, rate: rate, chunk: chunk}
	w.more = sync.NewCond(&w.mu)
	w.next = time.Now()
	return w
}

func (w *way) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	done := 0
	for len(p) > 0 {
		if w.void {
			return done + len(p), nil
		}
		for len(w.buf) >= pipeSize && !w.ended && !w.gone && !w.void {
			w.more.Wait()
		}
		if w.void {
			continue
		}
		if w.ended || w.gone {
			return done, io.ErrClosedPipe
		}
		k := min(len(p), pipeSize-len(w.buf))
		w.buf = append(w.buf, p[:k]...)
		p, done = p[k:], done+k
		w.more.Broadcast()
	}
	return done, nil
}

func (w *way) Read(p []byte) (int, error) {
	w.mu.Lock()
	for !w.gone && !w.void && (w.held && !w.ended || len(w.buf) == 0 && !w.ended || w.mute > 0 && w.n >= w.mute) {
		w.more.Wait()
	}
	if w.gone || w.void || len(w.buf) == 0 {
		w.mu.Unlock()
		return 0, io.EOF
	}
	k := min(len(p), len(w.buf))
	if w.chunk > 0 {
		k = min(k, w.chunk)
	}
	if w.rate > 0 {
		k = min(k, max(1, w.rate/100))
	}
	for _, at := range []int64{w.cut, w.mute} {
		if at > 0 {
			k = min(k, int(at-w.n))
		}
	}
	copy(p, w.buf[:k])
	w.buf = w.buf[k:]
	w.n += int64(k)
	if w.through != nil {
		w.through.Add(int64(k))
	}
	cut := w.cut > 0 && w.n == w.cut
	var wait time.Duration
	if w.rate > 0 {
		if late := time.Now().Add(-time.Second); w.next.Before(late) { // a late read is made up for
			w.next = late
		}
		w.next = w.next.Add(time.Duration(k) * time.Second / time.Duration(w.rate))
		wait = time.Until(w.next)
	}
	w.more.Broadcast()
	w.mu.Unlock()
	time.Sleep(wait)
	if cut {
		w.onCut()
	}
	return k, nil
}

// end says that no more is written (drop: nor is what's in it read).
func (w *way) end(drop bool) {
	w.mu.Lock()
	w.ended, w.gone = true, w.gone || drop
	w.more.Broadcast()
	w.mu.Unlock()
}

// line is what ssh is between two daemons: `agentyard link --stdio` runs at
// the far end of it.
type line struct {
	from, to string
	up, down *way
	over     chan struct{} // the far end's program has ended
	lost     atomic.Bool
}

func (l *line) cut()                        { l.up.end(true); l.down.end(true) }
func (l *line) Read(p []byte) (int, error)  { return l.down.Read(p) }
func (l *line) Write(p []byte) (int, error) { return l.up.Write(p) }
func (l *line) Close() error {
	if !l.lost.Load() {
		l.cut()
	}
	return nil
}
func (l *line) Why() string { return "" }

// mute makes the line silent, now, without an end.
func (l *line) mute() {
	for _, w := range []*way{l.up, l.down} {
		w.mu.Lock()
		w.mute = max(w.n, 1)
		w.mu.Unlock()
	}
}

// hold keeps what's in the line from coming through, until it's let go.
func (l *line) hold(on bool) {
	for _, w := range []*way{l.up, l.down} {
		w.mu.Lock()
		w.held = on
		w.more.Broadcast()
		w.mu.Unlock()
	}
}

// lose has the line end for who dialled it, and the far end not know: it hears
// nothing, and what it says goes nowhere.
func (l *line) lose() {
	l.lost.Store(true)
	l.up.mu.Lock()
	l.up.mute = max(l.up.n, 1)
	l.up.mu.Unlock()
	l.down.mu.Lock()
	l.down.void, l.down.buf = true, nil
	l.down.more.Broadcast()
	l.down.mu.Unlock()
}

// network has the daemons of a test, by name, and the lines between them.
type network struct {
	mu    sync.Mutex
	at    map[string]*daemon
	lines []*line
	dials map[string]int
	bytes atomic.Int64 // that came through all lines
	// What check lets pass: a sender hears the same again, a message is
	// taken again.
	toldTwice, takenTwice bool
	// fault is what's wrong with the nth line from one to another (from 0);
	// nil: nothing.
	fault func(from, to string, n int) fault
}

func newNetwork() *network { return &network{at: map[string]*daemon{}, dials: map[string]int{}} }

// faults sets what's wrong with the lines from now on.
func (n *network) faults(f func(from, to string, n int) fault) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.fault = f
}

func (n *network) dialer(from string) link.DialFunc {
	return func(_ context.Context, h config.Host) (link.Conn, error) {
		to := h.URL[len("ssh://"):]
		n.mu.Lock()
		d, f := n.at[to], fault{}
		if n.fault != nil {
			f = n.fault(from, to, n.dials[from+">"+to])
		}
		n.dials[from+">"+to]++
		n.mu.Unlock()
		if f.refuse != nil {
			return nil, f.refuse
		}
		if d == nil {
			return nil, errors.New("no such machine")
		}
		l := &line{from: from, to: to, up: newWay(f.cutUp, f.muteUp, f.rate, f.chunk), down: newWay(f.cutDown, f.muteDown, f.rate, f.chunk), over: make(chan struct{})}
		l.up.onCut, l.down.onCut = l.cut, l.cut
		l.up.through, l.down.through = &n.bytes, &n.bytes
		n.mu.Lock()
		n.lines = append(n.lines, l)
		n.mu.Unlock()
		go func() {
			defer close(l.over)
			if f.noise > 0 {
				t := time.AfterFunc(f.noise, func() { l.down.Write([]byte("\nstartup: done\n")) })
				defer t.Stop()
			}
			io.WriteString(l.down, f.banner)
			link.Stdio(context.Background(), d.dir, l.up, l.down, nil)
			l.down.end(false)
			l.up.end(true)
		}()
		return l, nil
	}
}

// each does f to every line that's open between two daemons (or from any,
// with "").
func (n *network) each(from, to string, f func(*line)) (did int) {
	n.mu.Lock()
	var open []*line
	for _, l := range n.lines {
		select {
		case <-l.over:
			continue
		default:
		}
		if (from == "" || l.from == from) && (to == "" || l.to == to) {
			open = append(open, l)
		}
	}
	n.lines = append(n.lines[:0:0], open...)
	n.mu.Unlock()
	for _, l := range open {
		f(l)
	}
	return len(open)
}

func (n *network) cut() int { return n.each("", "", (*line).cut) }

func (n *network) dialled(from, to string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials[from+">"+to]
}

// bad is a line that breaks somewhere, by r: mostly early, where a link is
// being made, and now and then after a lot has come through.
func bad(r *rand.Rand) (f fault) {
	at := func() int64 { return 1 + int64(r.ExpFloat64()*float64([]int{60, 900, 9000, 90000}[r.IntN(4)])) }
	switch r.IntN(10) {
	case 0:
		f.refuse = errors.New("connection refused")
	case 1:
		f.muteUp = at()
	case 2:
		f.muteDown = at()
	case 3:
		f.muteUp, f.muteDown = at(), at()
	case 4, 5, 6:
		f.cutUp = at()
	default:
		f.cutDown = at()
	}
	if r.IntN(3) == 0 {
		f.chunk = 1 + r.IntN(100)
	}
	if r.IntN(4) == 0 {
		f.banner = banners[r.IntN(len(banners))]
	}
	return f
}

// banners are what a login shell may print before the link's first byte.
var banners = []string{
	"Welcome to devbox\n",
	"Last login: Sat Jan  2 09:00:00 2027 from 10.0.0.7", // and no newline
	"\x1b]0;devbox\x07\x1b[1;32mhello\x1b[0m\r\n\r\n",
	"{}\n[]\nnull\n{\"motd\":\"hi\"}\n",
	"INFO: 3 updates can be applied\r\nERROR: no space\r\n",
	"\x00\x01\xfe\xff\n\n\n",
}

func TestTheLine(t *testing.T) { // the tests' own line does what they think
	w := newWay(5, 0, 0, 0)
	cut := false
	w.onCut = func() { cut = true; w.end(true) }
	fmt.Fprint(w, "hello world")
	if b, _ := io.ReadAll(w); string(b) != "hello" || !cut {
		t.Errorf("a line cut at 5 gave %q", b)
	}
	w = newWay(0, 0, 100_000, 0)
	at := time.Now()
	go func() { w.Write(make([]byte, 20_000)); w.end(false) }()
	if b, _ := io.ReadAll(w); len(b) != 20_000 || time.Since(at) < 190*time.Millisecond {
		t.Errorf("a slow line gave %d bytes in %s", len(b), time.Since(at))
	}
}
