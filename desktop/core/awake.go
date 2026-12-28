package core

import (
	"fmt"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/state"
)

// KeepAwake is when the app keeps this computer from going to sleep by
// itself. The display may still turn off, and closing the lid puts it to
// sleep unless the user chose otherwise (SetKeepAwakeClosed).
type KeepAwake string

const (
	AwakeOff     KeepAwake = "off"     // the default
	AwakeWorking KeepAwake = "working" // while an agent works, on any machine
	AwakeAlways  KeepAwake = "always"  // while the app is open
)

// awakeLinger is how long the computer is kept awake after the last agent
// stopped working, so that the gap between two turns doesn't let it go.
const awakeLinger = 2 * time.Minute

// Clock runs fn after d, unless stopped before.
type Clock interface {
	AfterFunc(d time.Duration, fn func()) (stop func())
}

type realClock struct{}

func (realClock) AfterFunc(d time.Duration, fn func()) func() {
	t := crash.AfterFunc(d, fn)
	return func() { t.Stop() }
}

// awake holds the system's "stay awake" at most once.
type awake struct {
	mu      sync.Mutex
	mode    KeepAwake
	working int
	release func() // nil: not held
	reason  string
	stop    func() // the linger's end, nil while none runs
	linger  int    // which linger: an ended one's timer may still come
	lid     bool   // the user's choice: also with the lid closed
	lidFree func() // nil: a closed lid isn't held
	closed  bool
}

// KeepAwakeMode is the user's choice, and Awake why the computer is being
// kept awake now ("" = it isn't), both from memory. AwakeChanged says when
// either changes.
func (c *Core) KeepAwakeMode() KeepAwake {
	c.awake.mu.Lock()
	defer c.awake.mu.Unlock()
	return c.awake.mode
}

func (c *Core) Awake() string {
	c.awake.mu.Lock()
	defer c.awake.mu.Unlock()
	return c.awake.reason
}

// SetKeepAwake keeps the user's choice. Off lets go at once.
func (c *Core) SetKeepAwake(m KeepAwake) {
	if m != AwakeWorking && m != AwakeAlways {
		m = AwakeOff
	}
	SetPref(c, "keep-awake", m)
	c.changeAwake(func(a *awake) {
		if a.mode != m {
			a.mode = m
			a.endLinger()
			if m != AwakeAlways && a.working == 0 {
				a.letGo()
			}
		}
	})
}

// KeepAwakeClosed is the user's choice whether the computer, while it's kept
// awake, is so with its lid closed too; HasLid is whether it can be.
func (c *Core) KeepAwakeClosed() bool {
	c.awake.mu.Lock()
	defer c.awake.mu.Unlock()
	return c.awake.lid
}

func (c *Core) HasLid() bool { return c.sys.HasLid() }

func (c *Core) SetKeepAwakeClosed(on bool) {
	SetPref(c, "keep-awake-lid", on)
	c.changeAwake(func(a *awake) { a.lid = on })
}

// agentsWorking takes the agents' states from a snapshot. An agent whose
// state is unknown (the daemon is away) doesn't count as working; nor does
// one that waits, whose background work may go on for days.
func (c *Core) agentsWorking(s Snapshot) {
	n := 0
	for _, a := range s.Agents {
		if a.State == state.Working {
			n++
		}
	}
	c.changeAwake(func(a *awake) { a.working = n })
}

func (c *Core) closeAwake() {
	c.changeAwake(func(a *awake) { a.closed = true })
}

// changeAwake makes a change, and what's held follow it.
func (c *Core) changeAwake(change func(*awake)) {
	if e, changed := c.awakeNow(change); changed {
		c.emit(e)
	}
}

func (c *Core) awakeNow(change func(*awake)) (e AwakeChanged, changed bool) {
	a := &c.awake
	a.mu.Lock()
	defer a.mu.Unlock()
	reason, mode, lid := a.reason, a.mode, a.lid
	change(a)
	want := ""
	switch {
	case a.closed || a.mode == AwakeOff:
	case a.mode == AwakeAlways:
		want = "agentyard is open"
	case a.working == 1:
		want = "agentyard: 1 agent working"
	case a.working > 1:
		want = fmt.Sprintf("agentyard: %d agents working", a.working)
	case a.release != nil: // the last one just stopped, or a linger runs
		if a.stop == nil {
			a.linger++
			id := a.linger
			a.stop = c.clock.AfterFunc(awakeLinger, func() {
				c.changeAwake(func(a *awake) {
					if a.linger == id && a.stop != nil {
						a.stop = nil
						a.letGo()
					}
				})
			})
		}
		want = a.reason
	}
	if want == "" || a.working > 0 || a.mode == AwakeAlways {
		a.endLinger()
	}
	if want != a.reason || (want == "") != (a.release == nil) {
		a.letGo()
		if want != "" {
			a.release, a.reason = c.sys.KeepAwake(want), want
		}
	}
	switch hold := a.lid && a.release != nil && c.sys.HasLid(); {
	case hold && a.lidFree == nil:
		a.lidFree = c.sys.KeepAwakeClosed()
	case !hold && a.lidFree != nil:
		a.lidFree()
		a.lidFree = nil
	}
	return AwakeChanged{Mode: a.mode, Reason: a.reason, Closed: a.lid}, a.reason != reason || a.mode != mode || a.lid != lid
}

func (a *awake) endLinger() {
	if a.stop != nil {
		a.stop()
		a.stop = nil
	}
}

func (a *awake) letGo() {
	if a.release != nil {
		a.release()
	}
	a.release, a.reason = nil, ""
}
