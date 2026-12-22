package progress

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// SubscriberBuffer is how many events a slow subscriber may fall behind
// before the hub drops its events (it never blocks the emitter).
const SubscriberBuffer = 1024

// HistorySize is how many recent events the hub keeps for replay
// (`agentyard events --since`), across all agents.
const HistorySize = 1000

// Hub fans events out to subscribers and writes each one to a log. It is a
// Sink; Emit never blocks.
type Hub struct {
	// Log, if set, gets every event (template.output at debug level).
	Log *slog.Logger

	mu   sync.Mutex
	subs map[int]*subscriber
	n    int
	// hist is a ring of the last HistorySize events: next is where the
	// next one goes, full says it has wrapped.
	hist []Event
	next int
	full bool
}

type subscriber struct {
	agents  []string // nil: every agent
	c       chan Event
	dropped int
}

// Emit logs e and hands it to every subscriber that wants its agent.
func (h *Hub) Emit(e Event) {
	if h.Log != nil {
		LogEvent(h.Log, e)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remember(e)
	for _, s := range h.subs {
		if !s.wants(e) {
			continue
		}
		select {
		case s.c <- e:
		default:
			s.dropped++
		}
	}
}

func (s *subscriber) wants(e Event) bool {
	if s.agents == nil {
		return true
	}
	return slices.ContainsFunc(s.agents, e.Involves)
}

// remember adds e to the history ring. Callers hold mu.
func (h *Hub) remember(e Event) {
	if e.Verbose() || e.Tick() {
		return // build output, a download's ticks: too much to keep
	}
	if h.hist == nil {
		h.hist = make([]Event, HistorySize)
	}
	h.hist[h.next] = e
	h.next = (h.next + 1) % len(h.hist)
	if h.next == 0 {
		h.full = true
	}
}

// history is the remembered events, oldest first. Callers hold mu.
func (h *Hub) history() []Event {
	if h.hist == nil {
		return nil
	}
	if !h.full {
		return slices.Clone(h.hist[:h.next])
	}
	return append(slices.Clone(h.hist[h.next:]), h.hist[:h.next]...)
}

// Replay says which remembered events a subscription starts with: those
// at or after Since (zero: no limit), at most the Last of them (0: no
// limit). The zero Replay replays nothing.
type Replay struct {
	Since time.Time
	Last  int
}

func (r Replay) none() bool { return r.Since.IsZero() && r.Last <= 0 }

// Subscribe returns a channel of the events for agents (none: every
// agent), until cancel is called, which closes the channel. A task event
// is for both its sender and its target.
func (h *Hub) Subscribe(agents []string) (<-chan Event, func()) {
	return h.SubscribeReplay(agents, Replay{})
}

// SubscribeReplay is Subscribe, starting with the remembered events that
// r selects, in order, then the live ones (none lost or repeated between
// the two).
func (h *Hub) SubscribeReplay(agents []string, r Replay) (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[int]*subscriber{}
	}
	h.n++
	k := h.n
	s := &subscriber{c: make(chan Event, SubscriberBuffer)}
	if len(agents) > 0 {
		s.agents = slices.Clone(agents)
	}
	if !r.none() {
		var past []Event
		for _, e := range h.history() {
			if s.wants(e) && (r.Since.IsZero() || !e.Time.Before(r.Since)) {
				past = append(past, e)
			}
		}
		if r.Last > 0 && len(past) > r.Last {
			past = past[len(past)-r.Last:]
		}
		if len(past) > SubscriberBuffer/2 {
			past = past[len(past)-SubscriberBuffer/2:] // leave room for live events
		}
		for _, e := range past {
			s.c <- e
		}
	}
	h.subs[k] = s
	var once sync.Once
	return s.c, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, k)
			h.mu.Unlock()
			close(s.c)
		})
	}
}

// Subscribers is how many subscriptions are open.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// LogEvent writes e as one structured record: msg is e.Msg, with agent,
// op, step, status, elapsed_ms and detail as attributes. Fails log at warn
// level, build output at debug.
func LogEvent(l *slog.Logger, e Event) {
	level := slog.LevelInfo
	switch {
	case e.Status == Fail:
		level = slog.LevelWarn
	case e.Verbose(), e.Tick():
		level = slog.LevelDebug
	}
	ctx := context.Background()
	if !l.Enabled(ctx, level) {
		return
	}
	attrs := []slog.Attr{
		slog.String("agent", e.Agent), slog.String("op", string(e.Op)),
		slog.String("step", e.Step), slog.String("status", string(e.Status)),
	}
	if e.Elapsed > 0 {
		attrs = append(attrs, slog.Int64("elapsed_ms", e.Elapsed.Milliseconds()))
	}
	if len(e.Detail) > 0 {
		attrs = append(attrs, slog.Any("detail", e.Detail))
	}
	if e.Bytes != nil {
		attrs = append(attrs, slog.Int64("bytes_done", e.Bytes.Done), slog.Int64("bytes_total", e.Bytes.Total))
	}
	r := slog.NewRecord(timeOr(e.Time), level, e.Msg, 0)
	r.AddAttrs(attrs...)
	_ = l.Handler().Handle(ctx, r)
}

func timeOr(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}
