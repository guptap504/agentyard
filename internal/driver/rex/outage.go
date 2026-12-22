package rex

import (
	"context"
	"log/slog"
	"time"
)

// While the server doesn't answer, every event subscription that lost its
// stream waits for it here, on one shared outage, instead of each running
// rex again on its own: one probe looks for the server, often at first (a
// restart takes well under a second), then every 30 s. A restart by the
// supervisor (Own) wakes it at once. Each rex run is a process (on
// Windows, a console one), so a dead server costs one every 30 s, not one
// per session every 2 s forever.

// outage is one stretch of the server not answering.
type outage struct {
	back    chan struct{} // closed once the server answers again
	down    chan struct{} // closed once a probe found it not answering
	since   time.Time
	waiters int
}

// probeBackoff is the probe's schedule: at once, quick for a restart,
// then 30 s.
var probeBackoff = []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond,
	time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}

// outageLogAfter is how long an outage lasts before it's logged (once): a
// restart is over sooner.
var outageLogAfter = time.Second

// awaitServer waits until the server answers, joining the outage under
// way or starting one. onDown, if set, is called once if a probe finds the
// server not answering. false if ctx ended first.
func (d *Driver) awaitServer(ctx context.Context, onDown func()) bool {
	d.mu.Lock()
	o := d.outage
	if o == nil {
		o = &outage{back: make(chan struct{}), down: make(chan struct{}), since: time.Now()}
		d.outage = o
		go d.probe(o)
	}
	o.waiters++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		o.waiters--
		d.mu.Unlock()
	}()
	down := o.down
	for {
		select {
		case <-ctx.Done():
			return false
		case <-o.back:
			return true
		case <-down:
			down = nil
			if onDown != nil {
				onDown()
			}
		}
	}
}

// Down says since when the server hasn't answered its subscriptions
// (zero if it does, or nothing waits for it).
func (d *Driver) Down() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.outage == nil {
		return time.Time{}
	}
	return d.outage.since
}

// serverBack wakes the probe: the server was just seen answering (or
// started again), so it looks now.
func (d *Driver) serverBack() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// probe looks for the server until it answers, or until nothing waits.
func (d *Driver) probe(o *outage) {
	logged := false
	for i := 0; ; i++ {
		t := time.NewTimer(probeBackoff[min(i, len(probeBackoff)-1)])
		select {
		case <-t.C:
		case <-d.wake:
			t.Stop()
		}
		d.mu.Lock()
		if o.waiters == 0 {
			d.outage = nil // every subscription stopped meanwhile
			d.mu.Unlock()
			return
		}
		d.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := d.call(ctx, "server.status", map[string]any{}, nil)
		cancel()
		if err == nil {
			d.mu.Lock()
			d.outage = nil
			d.mu.Unlock()
			if logged {
				d.logger().Info("the Rex server answers again", "rex", d.server, "after", time.Since(o.since).Round(time.Second).String())
			}
			close(o.back)
			return
		}
		if i == 0 {
			close(o.down)
		}
		if !logged && time.Since(o.since) >= outageLogAfter {
			logged = true
			d.logger().Warn("the Rex server isn't answering: its event streams wait for it, checked every 30 s at most", "rex", d.server, "error", err.Error())
		}
	}
}

func (d *Driver) logger() *slog.Logger {
	if sup := d.supervisor(); sup != nil && sup.Log != nil {
		return sup.Log
	}
	return slog.Default()
}
