package core

import (
	"fmt"
	"sync"
	"time"

	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/state"
)

// KeepAwake is when the app keeps this computer from going to sleep by
// itself. The display may still turn off, and closing the lid puts it to
// sleep unless the user chose otherwise (SetKeepAwakeClosed).
type KeepAwake string

const (
	AwakeOff     KeepAwake = "off"     // the default
	AwakeWorking KeepAwake = "working" // until every agent is idle, on any machine
	AwakeAlways  KeepAwake = "always"  // while the app is open
)

// awakeLinger is how long the computer is kept awake after the last agent
// went idle, so that the gap between two turns doesn't let it go.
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

// awake is whether the system has to "stay awake", and why.
type awake struct {
	mu     sync.Mutex
	mode   KeepAwake
	busy   string // the agents that aren't idle, in words; "": none
	reason string // why it's kept awake, "" = it isn't
	stop   func() // the linger's end, nil while none runs
	linger int    // which linger: an ended one's timer may still come
	lid    bool   // the user's choice: also with the lid closed
	closed bool

	// What the system was asked for. It's asked without mu: it answers on
	// the main thread, which may be waiting for mu. Whoever set asking does
	// so, also for the changes that others make meanwhile.
	asking  bool
	told    AwakeChanged // what's held, and was emitted
	again   bool         // hold it anew
	release func()       // nil: not held
	lidFree func()       // nil: a closed lid isn't held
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
			a.mode, a.reason = m, "" // no linger from the last choice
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

// agentsAt takes the agents' states. Only an idle agent lets the computer
// sleep, and one that does nothing until asked, as an idle one: stopped, or in
// error, its last turn failed. One that waits is kept up, for its background
// work or for the user's answer, which may come from a phone. An unknown state
// (the daemon or a machine is away) counts as idle, or a machine that's gone
// would hold for good: awakeLinger covers a restart and a link that drops.
func (c *Core) agentsAt(states []state.State) {
	n := map[state.State]int{}
	for _, s := range states {
		n[s]++
	}
	busy := ""
	for _, k := range []struct {
		n   int
		how string
	}{
		{n[state.Working], "working"},
		{n[state.Waiting], "waiting for background work"},
		{n[state.Blocked], "waiting for you"},
		{n[state.Starting] + n[state.Building], "starting"},
	} {
		switch {
		case k.n == 0:
		case busy != "":
			busy += fmt.Sprintf(", %d %s", k.n, k.how)
		case k.n == 1:
			busy = "agentyard: 1 agent " + k.how
		default:
			busy = fmt.Sprintf("agentyard: %d agents %s", k.n, k.how)
		}
	}
	c.changeAwake(func(a *awake) { a.busy = busy })
}

func (c *Core) closeAwake() {
	c.changeAwake(func(a *awake) { a.closed = true })
}

// awakeAgain holds what's held anew: as the user puts it to sleep, Windows
// ends what kept the computer awake (PowerSetRequest).
func (c *Core) awakeAgain() {
	c.changeAwake(func(a *awake) { a.again = a.reason != "" })
}

// changeAwake makes a change, and what's held follow it.
func (c *Core) changeAwake(change func(*awake)) {
	a := &c.awake
	a.mu.Lock()
	defer a.mu.Unlock()
	change(a)
	c.whyAwake()
	if a.asking {
		return
	}
	a.asking = true
	for a.again || a.told != a.now() {
		now, anew := a.now(), a.again || a.told.Reason != a.reason
		a.again = false
		a.mu.Unlock()
		crash.Run(func() { a.hold(c.sys, now, anew) })
		c.emit(now)
		a.mu.Lock()
		a.told = now
	}
	a.asking = false
}

func (a *awake) now() AwakeChanged {
	return AwakeChanged{Mode: a.mode, Reason: a.reason, Closed: a.lid}
}

// whyAwake sets the reason. Callers hold mu.
func (c *Core) whyAwake() {
	a := &c.awake
	lingers := false
	switch {
	case a.closed || a.mode == AwakeOff:
		a.reason = ""
	case a.mode == AwakeAlways:
		a.reason = "agentyard is open"
	case a.busy != "":
		a.reason = a.busy
	case a.reason != "": // the last one just stopped, or a linger runs
		lingers = true
		a.reason = "agentyard: an agent was at work less than 2 minutes ago" // awakeLinger
	}
	if !lingers && a.stop != nil {
		a.stop()
		a.stop = nil
	} else if lingers && a.stop == nil {
		a.linger++
		id := a.linger
		a.stop = c.clock.AfterFunc(awakeLinger, func() {
			c.changeAwake(func(a *awake) {
				if a.linger == id && a.stop != nil {
					a.stop, a.reason = nil, ""
				}
			})
		})
	}
}

// hold asks the system for now. The new hold is there before the last goes: a
// computer nobody has touched for long may sleep the moment nothing holds it.
func (a *awake) hold(sys native.System, now AwakeChanged, anew bool) {
	if anew {
		last := a.release
		if a.release = nil; now.Reason != "" {
			a.release = sys.KeepAwake(now.Reason)
		}
		if last != nil {
			last()
		}
	}
	switch lid := now.Closed && now.Reason != "" && sys.HasLid(); {
	case lid && a.lidFree == nil:
		a.lidFree = sys.KeepAwakeClosed()
	case !lid && a.lidFree != nil:
		a.lidFree()
		a.lidFree = nil
	}
}
