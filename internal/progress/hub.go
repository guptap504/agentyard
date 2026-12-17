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

// Hub fans events out to subscribers and writes each one to a log. It is a
// Sink; Emit never blocks.
type Hub struct {
	// Log, if set, gets every event (template.output at debug level).
	Log *slog.Logger

	mu   sync.Mutex
	subs map[int]*subscriber
	n    int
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
	for _, s := range h.subs {
		if s.agents != nil && !slices.Contains(s.agents, e.Agent) {
			continue
		}
		select {
		case s.c <- e:
		default:
			s.dropped++
		}
	}
}

// Subscribe returns a channel of the events for agents (none: every
// agent), until cancel is called, which closes the channel.
func (h *Hub) Subscribe(agents []string) (<-chan Event, func()) {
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
	case e.Verbose():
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
