package progress

import (
	"fmt"
	"maps"
	"sync"
	"time"
)

// How often a Counter emits: at most every TickEvery, and with a known
// total only when a whole percent more is done or TickQuiet has passed (a
// slow download still shows its bytes moving); with none, at most every
// TickUnknown.
const (
	TickEvery   = 100 * time.Millisecond
	TickQuiet   = time.Second
	TickUnknown = 250 * time.Millisecond
)

// Counter counts one download's bytes for a step and emits them as Info
// events (Event.Bytes), throttled. It is an io.Writer: what's written to
// it is counted, so io.Copy(io.MultiWriter(f, counter), body) reports a
// download. A nil *Reporter's Counter counts and emits nothing. It is
// safe for concurrent use.
type Counter struct {
	r      *Reporter
	step   string
	msg    string
	detail map[string]any

	mu       sync.Mutex
	done     int64
	total    int64
	last     time.Time // the last emit
	lastPct  int
	lastDone int64
	finished bool
}

// Bytes starts counting a download within step: msg names it for people
// ("downloading smolvm 1.42.0"), total is its size in bytes (0: not
// known), detail is copied onto each event. It emits the first event (0
// bytes) at once.
func (r *Reporter) Bytes(step, msg string, total int64, detail map[string]any) *Counter {
	c := &Counter{r: r, step: step, msg: msg, detail: detail, total: max(total, 0), lastPct: -1}
	c.mu.Lock()
	c.emitLocked()
	c.mu.Unlock()
	return c
}

// Write counts len(p) bytes. It never fails.
func (c *Counter) Write(p []byte) (int, error) {
	c.Add(int64(len(p)))
	return len(p), nil
}

// Add counts n more bytes.
func (c *Counter) Add(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done += n
	c.maybeLocked()
}

// Set says how many bytes are done in all (a file another program
// writes, measured).
func (c *Counter) Set(done int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = done
	c.maybeLocked()
}

// SetTotal says the download's size, once known (a Content-Length).
func (c *Counter) SetTotal(total int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total = max(total, 0)
	c.maybeLocked()
}

// Done is the download's end: it emits the last count at once, with the
// total it came to when none was known. Later counts aren't emitted.
func (c *Counter) Done() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return
	}
	if c.total == 0 {
		c.total = c.done
	}
	c.emitLocked()
	c.finished = true
}

// Progress is the count so far.
func (c *Counter) Progress() Bytes {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Bytes{Done: c.done, Total: c.total}
}

func (c *Counter) maybeLocked() {
	if c.finished || c.r == nil {
		return
	}
	now := c.r.now()
	since := now.Sub(c.last)
	if since < TickEvery || c.done == c.lastDone {
		return
	}
	b := Bytes{Done: c.done, Total: c.total}
	if pct, ok := b.Percent(); ok {
		if pct == c.lastPct && since < TickQuiet {
			return
		}
	} else if since < TickUnknown {
		return
	}
	c.emitLocked()
}

func (c *Counter) emitLocked() {
	if c.r == nil || c.finished {
		return
	}
	b := &Bytes{Done: c.done, Total: c.total}
	c.last, c.lastDone = c.r.now(), c.done
	pct, ok := b.Percent()
	if !ok {
		pct = -1
	}
	c.lastPct = pct
	var d map[string]any
	if c.detail != nil {
		d = maps.Clone(c.detail)
	}
	c.r.emitBytes(c.step, Info, c.msg, d, 0, b)
}

// Watch sets the count from size every interval until stop is called:
// for a download another program writes (an installer, curl), measured
// as it lands. stop sets it once more and returns; it doesn't call Done.
func (c *Counter) Watch(size func() int64, every time.Duration) (stop func()) {
	quit := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				c.Set(size())
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(quit)
			<-ended
			c.Set(size())
		})
	}
}

// Rate estimates a download's speed from its ticks: the bytes over the
// last RateWindow of them. The zero Rate is ready to use.
type Rate struct {
	samples []rateSample
}

type rateSample struct {
	t    time.Time
	done int64
}

// RateWindow is how far back Rate looks.
const RateWindow = 5 * time.Second

// Add takes a tick's count and time, and returns the bytes a second over
// the window (0 until there's a second of them).
func (r *Rate) Add(t time.Time, done int64) float64 {
	if n := len(r.samples); n > 0 && done < r.samples[n-1].done {
		r.samples = nil // it started again
	}
	r.samples = append(r.samples, rateSample{t, done})
	for len(r.samples) > 2 && t.Sub(r.samples[1].t) >= RateWindow {
		r.samples = r.samples[1:]
	}
	first := r.samples[0]
	dt := t.Sub(first.t).Seconds()
	if dt < 1 {
		return 0
	}
	return float64(done-first.done) / dt
}

// Size is a byte count for people: 512 B, 34.2 MB, 1.20 GB (decimal
// units, as downloads are sized).
func Size(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1_000_000:
		return fmt.Sprintf("%.0f kB", float64(n)/1e3)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.2f GB", float64(n)/1e9)
}

// BytesLine says a download's progress: "34.2 MB of 61.0 MB · 4.1 MB/s ·
// 7s left", or with no total "34.2 MB · 4.1 MB/s". rate is bytes a second
// (0: not known yet).
func BytesLine(b Bytes, rate float64) string {
	s := Size(b.Done)
	if b.Total > 0 {
		s += " of " + Size(b.Total)
	}
	if rate > 0 {
		s += " · " + Size(int64(rate)) + "/s"
		if b.Total > b.Done {
			s += " · " + Short(time.Duration(float64(b.Total-b.Done)/rate*float64(time.Second))) + " left"
		}
	}
	return s
}
