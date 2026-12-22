package rex

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
)

// While the server is down, the subscriptions that lost their streams
// wait on one probe: rex runs stay few however many sessions are watched
// and however long it's down, and a supervisor's restart wakes them at
// once.
func TestOutageSharedProbe(t *testing.T) {
	old := probeBackoff
	probeBackoff = []time.Duration{0, 5 * time.Millisecond, 20 * time.Millisecond, 100 * time.Millisecond, time.Hour}
	defer func() { probeBackoff = old }()

	s := newScript()
	var mu sync.Mutex
	up := true
	s.answer("session.list", `{"sessions":[]}`)
	s.answer("session.view", `{"windows":[]}`)
	s.answerFn("server.status", func([]byte) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if !up {
			return "", &Error{Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running"}
		}
		return `{"instance_id":"` + inst1 + `"}`, nil
	})
	s.down = func() bool { mu.Lock(); defer mu.Unlock(); return !up }
	const n = 5
	var first []*fakeStream
	for range n + 1 {
		st := newFakeStream()
		first = append(first, st)
		s.streams <- st
	}
	d := New(WithRunner(s))
	var evs events
	stop, err := d.WatchServer(context.Background(), evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for range n {
		stop, err := d.Watch(context.Background(), sid, func(driver.Event) {})
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}
	count := func() (streams, probes int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.calls {
			switch {
			case slices.Contains(c, "events"):
				streams++
			case slices.Contains(c, "server.status"):
				probes++
			}
		}
		return
	}
	streams0, probes0 := count()

	// The server dies: every stream ends.
	mu.Lock()
	up = false
	mu.Unlock()
	for _, st := range first {
		st.w.Close()
	}
	evs.wait(t, time.Second, "server_gone", func(ev driver.Event) bool { return ev.Kind == driver.EventServerGone })
	time.Sleep(400 * time.Millisecond) // the probe's schedule runs out: it waits an hour
	streams, probes := count()
	if got := streams - streams0; got > n+1 {
		t.Errorf("%d event streams while down, for %d subscriptions", got, n+1)
	}
	if got := probes - probes0; got < 1 || got > len(probeBackoff) {
		t.Errorf("%d probes while down; one shared schedule has %d", got, len(probeBackoff))
	}
	if d.Down().IsZero() {
		t.Error("Down is zero while the server is down")
	}

	// The supervisor starts it again and says so: everything reconnects now,
	// not in an hour.
	for range n + 1 {
		s.streams <- newFakeStream()
	}
	mu.Lock()
	up = true
	mu.Unlock()
	d.serverBack()
	deadline := time.Now().Add(time.Second)
	for {
		streams2, _ := count()
		if streams2-streams >= n+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d streams reopened after the wake", streams2-streams, n+1)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !d.Down().IsZero() {
		t.Error("still down after it answered")
	}
	if gone := len(slices.DeleteFunc(evs.all(), func(ev driver.Event) bool { return ev.Kind != driver.EventServerGone })); gone != 1 {
		t.Errorf("server_gone %d times, want once", gone)
	}
}
