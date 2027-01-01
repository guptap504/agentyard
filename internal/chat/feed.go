package chat

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

// feed makes a line's Next out of a service that sends by itself, over a
// connection, and keeps nothing for who isn't connected: what came meanwhile
// is read from the chat itself. So one message may come twice, which room
// sees to (kept.Seen).
type feed struct {
	// dial connects. What arrives goes to put, until the error that ends it
	// goes to end.
	dial func(ctx context.Context, put func(item), end func(error)) (stop func(), err error)
	// past is what was written after from, start is where that is at present.
	past  func(ctx context.Context, from string) ([]item, error)
	start func(ctx context.Context) (string, error)
	// often: what it sends may go to another connection of the same bot, such
	// as one that's dead, so the chat is read now and then too.
	often bool

	mu     sync.Mutex
	stop   func()
	n      int // of the connection
	queue  []item
	ended  error
	wake   chan struct{}
	at     string
	looked time.Time
	looks  int
	dialed []time.Time
	short  int // how many in a row didn't last
}

type item struct {
	said
	at string // "": it's no message, so it doesn't count for where one is
}

// mostDials in a day is below what services let a bot do before they take its
// key away: one allows 1000.
const mostDials = 400

func newFeed(l *line) *feed {
	return &feed{
		dial: func(ctx context.Context, put func(item), end func(error)) (func(), error) {
			stop, err := l.bot.Connect(ctx, func(v any) {
				var g given
				if l.read(v, &g, "receive") == nil && g.Who != "" {
					put(g.item())
				}
			}, func(err error) { end(why(err)) })
			if err != nil {
				return nil, why(err)
			}
			return stop, nil
		},
		past: func(ctx context.Context, from string) ([]item, error) {
			var raw json.RawMessage
			if err := l.call(ctx, &raw, "past", from); err != nil {
				return nil, err
			}
			var all []given
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &all); err != nil {
					return nil, errors.New("the plugin's past gives no list")
				}
			}
			out := make([]item, len(all))
			for i, g := range all {
				out[i] = g.item()
			}
			return byTime(out), nil
		},
		start: func(ctx context.Context) (string, error) {
			var at word
			err := l.call(ctx, &at, "start")
			if err == nil && at == "" {
				err = errors.New("the plugin's start says nothing")
			}
			return string(at), err
		},
	}
}

func (f *feed) looksToo(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.often = on
}

func (f *feed) rest() {
	f.mu.Lock()
	stop := f.stop
	f.stop, f.queue, f.ended, f.at = nil, nil, nil, ""
	f.n++
	f.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (f *feed) connect(ctx context.Context) error {
	f.mu.Lock()
	on := f.stop != nil && f.ended == nil
	f.mu.Unlock()
	if on {
		return nil
	}
	f.rest()
	f.mu.Lock()
	f.n++
	n := f.n
	f.dialed = slices.DeleteFunc(f.dialed, func(t time.Time) bool { return time.Since(t) > 24*time.Hour })
	if len(f.dialed) >= mostDials {
		f.mu.Unlock()
		return errors.New("the connection broke too often today: it goes on tomorrow")
	}
	if len(f.dialed) > 0 && time.Since(f.dialed[len(f.dialed)-1]) < time.Minute {
		f.short++
	} else {
		f.short = 0
	}
	f.dialed = append(f.dialed, time.Now())
	rest := time.Duration(0)
	if f.short > 2 {
		rest = min(time.Second<<min(f.short-2, 6), time.Minute)
	}
	if f.wake == nil {
		f.wake = make(chan struct{}, 1)
	}
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(rest):
	}
	nudge := func() {
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
	stop, err := f.dial(ctx, func(x item) {
		f.mu.Lock()
		if f.n == n {
			f.queue = append(f.queue, x)
		}
		f.mu.Unlock()
		nudge()
	}, func(err error) {
		f.mu.Lock()
		if f.n == n && f.ended == nil {
			f.ended = err
		}
		f.mu.Unlock()
		nudge()
	})
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.stop, f.looked, f.looks = stop, time.Now(), 0
	f.mu.Unlock()
	return nil
}

// next is a line's Next.
func (f *feed) next(ctx context.Context, from string, wait time.Duration) ([]said, string, error) {
	end := time.Now().Add(wait)
	for first := true; ; first = false {
		f.mu.Lock()
		fresh := f.stop == nil || f.ended != nil || f.at != from || from == ""
		why := f.ended
		f.mu.Unlock()
		if why != nil && !first { // it ended as we waited
			if r, ok := errors.AsType[*refused](why); ok && r.Kind != "" {
				return nil, from, why
			}
		}
		if fresh {
			if err := f.connect(ctx); err != nil {
				return nil, from, err
			}
		}
		if from == "" { // whatever was before isn't for us
			at, err := f.start(ctx)
			if err != nil {
				return nil, from, err
			}
			f.mu.Lock()
			f.at = at
			f.mu.Unlock()
			return nil, at, nil
		}
		f.mu.Lock()
		if !fresh && f.often && time.Since(f.looked) > []time.Duration{90 * time.Second, 10 * time.Minute}[min(f.looks, 1)] {
			fresh, f.looked = true, time.Now()
			f.looks++
		}
		if fresh { // until that's known
			f.at = ""
		}
		f.mu.Unlock()
		if fresh {
			all, err := f.past(ctx, from)
			if err != nil {
				return nil, from, err
			}
			f.mu.Lock()
			f.at = from
			f.mu.Unlock()
			if len(all) > 0 {
				s, at := f.give(all, from)
				if at != from { // else it's all known: a look with some overlap
					return s, at, nil
				}
			}
		}
		f.mu.Lock()
		got := f.queue
		f.queue = nil
		f.mu.Unlock()
		if len(got) > 0 {
			s, at := f.give(got, from)
			return s, at, nil
		}
		wait := time.Until(end)
		if wait <= 0 {
			return nil, from, nil
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, from, ctx.Err()
		case <-f.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

func (f *feed) give(all []item, from string) ([]said, string) {
	at := spot(from)
	out := make([]said, 0, len(all))
	for _, x := range all {
		at = further(at, spot(x.at))
		out = append(out, x.said)
	}
	f.mu.Lock()
	f.at = string(at)
	f.mu.Unlock()
	return out, string(at)
}

func byTime(all []item) []item {
	slices.SortStableFunc(all, func(a, b item) int {
		switch {
		case a.at == b.at:
			return 0
		case further(spot(a.at), spot(b.at)) == spot(a.at):
			return 1
		}
		return -1
	})
	return all
}
