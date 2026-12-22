package progress

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a settable clock for a Reporter.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type events struct {
	mu sync.Mutex
	es []Event
}

func (s *events) Emit(e Event) { s.mu.Lock(); s.es = append(s.es, e); s.mu.Unlock() }
func (s *events) all() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.es...)
}

func TestCounterThrottles(t *testing.T) {
	clk := &clock{t: t0}
	var got events
	r := NewReporter(&got, "setup", OpSetup, clk.now)
	c := r.Bytes("smolvm", "downloading smolvm", 1000, map[string]any{"url": "u"})
	if es := got.all(); len(es) != 1 || es[0].Bytes == nil || es[0].Bytes.Done != 0 || es[0].Bytes.Total != 1000 || !es[0].Tick() || es[0].Str("url") != "u" {
		t.Fatalf("the first tick: %+v", es)
	}
	// 100 writes of 1 byte inside one tick period: nothing more.
	for range 100 {
		c.Write([]byte{0})
	}
	if n := len(got.all()); n != 1 {
		t.Fatalf("%d events within %v, want 1", n, TickEvery)
	}
	// After the period, a whole percent more: one.
	clk.add(TickEvery)
	c.Add(5)
	if es := got.all(); len(es) != 2 || es[1].Bytes.Done != 105 {
		t.Fatalf("after the period: %+v", es[len(es)-1].Bytes)
	}
	// Less than a whole percent more, quickly: none.
	clk.add(TickEvery)
	c.Add(5) // 110: 11% vs 10%: a whole percent, so it goes
	clk.add(TickEvery)
	c.Add(1) // 111: still 11%
	if es := got.all(); len(es) != 3 {
		t.Fatalf("%d events, want 3 (no tick for the same percent)", len(es))
	}
	// The same percent goes once TickQuiet passes, so a slow one moves.
	clk.add(TickQuiet)
	c.Add(1)
	if es := got.all(); len(es) != 4 || es[3].Bytes.Done != 112 {
		t.Fatalf("after %v: %d events", TickQuiet, len(es))
	}
	// Done emits at once, and nothing after it.
	c.Add(888)
	c.Done()
	c.Add(10)
	clk.add(time.Hour)
	c.Add(10)
	c.Done()
	es := got.all()
	if len(es) != 5 || es[4].Bytes.Done != 1000 || es[4].Bytes.Total != 1000 {
		t.Fatalf("done: %d events, last %+v", len(es), es[len(es)-1].Bytes)
	}
	for _, e := range es {
		if e.Agent != "setup" || e.Op != OpSetup || e.Step != "smolvm" || e.Status != Info || e.Msg != "downloading smolvm" {
			t.Fatalf("event %+v", e)
		}
	}
}

func TestCounterAtMostTenASecond(t *testing.T) {
	clk := &clock{t: t0}
	var got events
	r := NewReporter(&got, "a", OpUp, clk.now)
	c := r.Bytes("x", "x", 1<<30, nil)
	for range 1000 { // a second, in 1 ms steps, each a whole percent and more
		clk.add(time.Millisecond)
		c.Add(1 << 24)
	}
	if n := len(got.all()); n > 11 {
		t.Fatalf("%d events in a second", n)
	}
}

func TestCounterUnknownTotal(t *testing.T) {
	clk := &clock{t: t0}
	var got events
	r := NewReporter(&got, "a", OpUp, clk.now)
	c := r.Bytes("x", "x", 0, nil)
	clk.add(TickEvery)
	c.Add(10)
	if n := len(got.all()); n != 1 {
		t.Fatalf("an unknown total ticks at most every %v: %d events", TickUnknown, n)
	}
	clk.add(TickUnknown)
	c.Add(10)
	es := got.all()
	if len(es) != 2 || es[1].Bytes.Total != 0 || es[1].Bytes.Done != 20 {
		t.Fatalf("%+v", es)
	}
	if _, ok := es[1].Bytes.Percent(); ok {
		t.Fatal("a percentage with no total")
	}
	// No bytes since the last: nothing, however long.
	clk.add(time.Minute)
	c.Add(0)
	if len(got.all()) != 2 {
		t.Fatal("a tick with nothing new")
	}
	// A total learnt later (Content-Length) counts from then.
	c.SetTotal(40)
	clk.add(TickEvery)
	c.Add(10)
	if b := got.all()[len(got.all())-1].Bytes; b.Total != 40 || b.Done != 30 {
		t.Fatalf("%+v", b)
	}
	c.Done()
	if b := got.all()[len(got.all())-1].Bytes; b.Total != 40 || b.Done != 30 {
		t.Fatalf("done with a total: %+v", b)
	}
	// Done with no total: the total is what it came to.
	d := r.Bytes("y", "y", 0, nil)
	d.Add(7)
	d.Done()
	if b := got.all()[len(got.all())-1].Bytes; b.Total != 7 || b.Done != 7 {
		t.Fatalf("done, no total: %+v", b)
	}
}

func TestCounterNilReporter(t *testing.T) {
	var r *Reporter
	c := r.Bytes("x", "x", 10, nil)
	if n, err := io.Copy(c, strings.NewReader("hello")); n != 5 || err != nil {
		t.Fatal(n, err)
	}
	c.Done()
	if p := c.Progress(); p.Done != 5 {
		t.Fatal(p)
	}
}

func TestCounterWatch(t *testing.T) {
	var got events
	r := NewReporter(&got, "a", OpUp, nil)
	c := r.Bytes("x", "x", 100, nil)
	var mu sync.Mutex
	size := int64(0)
	stop := c.Watch(func() int64 { mu.Lock(); defer mu.Unlock(); return size }, time.Millisecond)
	mu.Lock()
	size = 60
	mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for c.Progress().Done != 60 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	size = 100
	mu.Unlock()
	stop()
	stop()
	if p := c.Progress(); p.Done != 100 {
		t.Fatalf("after stop: %+v", p)
	}
}

// An event with bytes is a JSON line with "bytes"; without, the line is
// what it always was. Older readers (no Bytes field) read either.
func TestBytesWire(t *testing.T) {
	e := Event{Time: t0, Agent: "setup", Op: OpSetup, Step: "rex", Status: Info, Msg: "downloading Rex", Bytes: &Bytes{Done: 5, Total: 10}}
	b, _ := json.Marshal(e)
	if !strings.Contains(string(b), `"bytes":{"done":5,"total":10}`) {
		t.Fatalf("%s", b)
	}
	var back Event
	if err := json.Unmarshal(b, &back); err != nil || back.Bytes == nil || *back.Bytes != (Bytes{5, 10}) || !back.Tick() {
		t.Fatalf("%v %+v", err, back)
	}
	var old struct {
		Step   string         `json:"step"`
		Status string         `json:"status"`
		Detail map[string]any `json:"detail"`
	}
	if err := json.Unmarshal(b, &old); err != nil || old.Step != "rex" {
		t.Fatalf("an older reader: %v %+v", err, old)
	}
	e.Bytes = nil
	b, _ = json.Marshal(e)
	if strings.Contains(string(b), "bytes") {
		t.Fatalf("no bytes, yet: %s", b)
	}
	if err := json.Unmarshal([]byte(`{"time":"2026-12-17T18:35:00Z","agent":"a","op":"up","step":"vm","status":"ok","msg":"m","detail":null,"elapsed_ms":null}`), &back); err != nil || back.Bytes != nil {
		t.Fatalf("an older writer: %v %+v", err, back)
	}
}

func TestRelayKeepsBytes(t *testing.T) {
	var got events
	r := NewReporter(&got, "box", OpSetup, nil)
	r.Relay(Event{Step: "smolvm", Status: Info, Msg: "m", Bytes: &Bytes{1, 2}})
	if es := got.all(); len(es) != 1 || es[0].Bytes == nil || es[0].Bytes.Done != 1 || es[0].Agent != "box" {
		t.Fatalf("%+v", es)
	}
}

func TestHubKeepsNoTicks(t *testing.T) {
	var h Hub
	h.Emit(Event{Time: t0, Agent: "a", Step: "x", Status: Start, Msg: "start"})
	h.Emit(Event{Time: t0, Agent: "a", Step: "x", Status: Info, Msg: "tick", Bytes: &Bytes{1, 2}})
	h.Emit(Event{Time: t0, Agent: "a", Step: "x", Status: OK, Msg: "ok", Bytes: &Bytes{2, 2}})
	c, cancel := h.SubscribeReplay(nil, Replay{Last: 10})
	defer cancel()
	var msgs []string
	for range 2 {
		msgs = append(msgs, (<-c).Msg)
	}
	select {
	case e := <-c:
		t.Fatalf("replayed a tick: %+v", e)
	default:
	}
	if strings.Join(msgs, ",") != "start,ok" {
		t.Fatal(msgs)
	}
}

func TestRenderTicks(t *testing.T) {
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	evs := []Event{
		{Time: at(0), Agent: "setup", Op: OpSetup, Step: "smolvm", Status: Start, Msg: "downloading smolvm 1.42.0 (48 MB)"},
		{Time: at(0), Agent: "setup", Op: OpSetup, Step: "smolvm", Status: Info, Msg: "downloading smolvm 1.42.0", Bytes: &Bytes{0, 48_000_000}},
		{Time: at(1), Agent: "setup", Op: OpSetup, Step: "smolvm", Status: Info, Msg: "downloading smolvm 1.42.0", Bytes: &Bytes{4_000_000, 48_000_000}},
		{Time: at(2), Agent: "setup", Op: OpSetup, Step: "smolvm", Status: Info, Msg: "downloading smolvm 1.42.0", Bytes: &Bytes{8_000_000, 48_000_000}},
		{Time: at(12), Agent: "setup", Op: OpSetup, Step: "smolvm", Status: OK, Msg: "smolvm 1.42.0 installed", Elapsed: 12 * time.Second},
	}
	render := func(o RenderOptions) string {
		var b bytes.Buffer
		r := NewRenderer(&b, o)
		for _, e := range evs {
			r.Event(e)
		}
		return b.String()
	}
	// A pipe: the lines it always had, no ticks.
	plain := render(RenderOptions{})
	if strings.Contains(plain, "MB of") || strings.Count(plain, "\n") != 2 || strings.Contains(plain, "\r") {
		t.Fatalf("plain:\n%q", plain)
	}
	// A terminal: one line, redrawn, that gives way to the next event.
	live := render(RenderOptions{Live: true, Width: 120})
	if !strings.Contains(live, "16% downloading smolvm 1.42.0 — 8.0 MB of 48.0 MB · 4.0 MB/s · 10s left") {
		t.Fatalf("live:\n%q", live)
	}
	if strings.Count(live, "\r\x1b[K") != 3 || strings.Count(live, "\n") != 2 {
		t.Fatalf("live: each tick redraws the line:\n%q", live)
	}
	narrow := render(RenderOptions{Live: true, Width: 40})
	for l := range strings.SplitSeq(strings.ReplaceAll(narrow, "\r\x1b[K", "\n"), "\n") {
		if n := len([]rune(l)); strings.Contains(l, "%") && n > 39 {
			t.Fatalf("a tick wider than the terminal (%d): %q", n, l)
		}
	}
	// JSON Lines: every tick, with its bytes.
	js := render(RenderOptions{JSON: true, Live: true})
	if strings.Count(js, `"bytes":{`) != 3 || strings.Count(js, "\n") != 5 {
		t.Fatalf("json:\n%s", js)
	}
	// Quiet: none.
	if q := render(RenderOptions{Quiet: true, Live: true}); strings.Contains(q, "MB") {
		t.Fatalf("quiet:\n%q", q)
	}
}

func TestBytesLine(t *testing.T) {
	for _, c := range []struct {
		b    Bytes
		rate float64
		want string
	}{
		{Bytes{34_200_000, 61_000_000}, 4_100_000, "34.2 MB of 61.0 MB · 4.1 MB/s · 6.5s left"},
		{Bytes{34_200_000, 0}, 4_100_000, "34.2 MB · 4.1 MB/s"},
		{Bytes{512, 2_000}, 0, "512 B of 2 kB"},
		{Bytes{1_200_000_000, 0}, 0, "1.20 GB"},
	} {
		if got := BytesLine(c.b, c.rate); got != c.want {
			t.Errorf("BytesLine(%+v, %v) = %q, want %q", c.b, c.rate, got, c.want)
		}
	}
	var r Rate
	if r.Add(t0, 0) != 0 || r.Add(t0.Add(500*time.Millisecond), 10) != 0 {
		t.Fatal("a rate within the first second")
	}
	if got := r.Add(t0.Add(2*time.Second), 2000); got != 1000 {
		t.Fatalf("rate %v", got)
	}
	if got := r.Add(t0.Add(3*time.Second), 0); got != 0 {
		t.Fatalf("a restart's rate %v", got)
	}
}
