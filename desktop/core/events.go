package core

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// Event is one of the types below. Subscribe gets them all, On one type.
type Event interface{ event() }

type (
	// SnapshotChanged: the mesh, an agent, a task or the daemon changed.
	SnapshotChanged struct{ Snapshot Snapshot }
	// Progress is a step of the daemon's work (a start, a build, a
	// recovery), or of this machine's setup (Agent SetupAgent). An agent's
	// change to its canvas comes as one with op progress.OpCanvas.
	Progress struct{ progress.Event }
	// AgentFailed: an agent went into error; Why is "" if unknown.
	AgentFailed struct{ Agent, Why string }
	// AgentBlocked: an agent needs you.
	AgentBlocked struct{ Agent string }
	// TaskHeld: a task started waiting for your accept or approval.
	TaskHeld struct{ Task wire.Task }
	// ChecksFailed: what Agent asked others for still doesn't pass the
	// checks, and agentyard won't tell it again. Task is the last it was
	// told by, Why a line for each project.
	ChecksFailed struct{ Agent, Task, Why string }
	// WindowsChanged: an open agent's session gained or lost a window,
	// whoever opened or closed it: read Windows again.
	WindowsChanged struct{ Agent string }
	// TabStateChanged: an open agent's tabs' programs, progress, bells or
	// ports changed: read TabState again.
	TabStateChanged struct{ Agent string }
	// HostBack: another machine that wasn't connected is again, and the way
	// to its terminals was looked at.
	HostBack struct{ Host string }
	// HostProgress is a step of AddHost for the machine Host.
	HostProgress struct {
		Host string
		progress.Event
	}
	// Stopping is a line of what StopAgentyard stopped.
	Stopping struct{ Line string }
	// UpdateChanged: the self-updater went on (it's in the snapshot too).
	UpdateChanged struct{ Update UpdateInfo }
	// AwakeChanged: the computer is kept awake now for Reason ("" = it
	// isn't), or the user chose another Mode, or Closed: also with the lid
	// closed.
	AwakeChanged struct {
		Mode   KeepAwake
		Reason string
		Closed bool
	}
	// PrefsChanged: an import put other choices in place of the app's: read
	// each Pref again.
	PrefsChanged struct{}
)

func (SnapshotChanged) event() {}
func (Progress) event()        {}
func (AgentFailed) event()     {}
func (AgentBlocked) event()    {}
func (TaskHeld) event()        {}
func (ChecksFailed) event()    {}
func (WindowsChanged) event()  {}
func (TabStateChanged) event() {}
func (HostBack) event()        {}
func (HostProgress) event()    {}
func (Stopping) event()        {}
func (UpdateChanged) event()   {}
func (AwakeChanged) event()    {}
func (PrefsChanged) event()    {}

type subscribers struct {
	mu   sync.Mutex
	next int
	fns  map[int]func(Event)
}

// Subscribe has fn get every event until off is called. Any goroutine may
// call both. fn runs on the goroutine the event comes from: it must return
// soon, may not call Core's blocking methods, and hands its work to the UI
// goroutine (desktop/ui/app's On does all that). An event under way as off
// is called may still arrive.
func (c *Core) Subscribe(fn func(Event)) (off func()) {
	s := &c.subs
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fns == nil {
		s.fns = map[int]func(Event){}
	}
	id := s.next
	s.next++
	s.fns[id] = fn
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.fns, id)
	}
}

// On is Subscribe for one type of event:
//
//	off := core.On(c, func(e core.TaskHeld) { … })
func On[E Event](c *Core, fn func(E)) (off func()) {
	return c.Subscribe(func(e Event) {
		if e, ok := e.(E); ok {
			fn(e)
		}
	})
}

// emit gives e to the subscribers, in the order they came.
func (c *Core) emit(e Event) {
	s := &c.subs
	s.mu.Lock()
	fns := make([]func(Event), 0, len(s.fns))
	for _, id := range slices.Sorted(maps.Keys(s.fns)) {
		fns = append(fns, s.fns[id])
	}
	s.mu.Unlock()
	for _, fn := range fns {
		crash.Run(func() { fn(e) }) // one that panics keeps it from no other
	}
}

// followProgress pushes the daemon's progress events, subscribing again
// when the daemon restarts. The cue that an agent's tabs changed
// (progress.StepTabsChanged, from Rex's window events, or over the link
// for an agent on another machine) goes as WindowsChanged instead, for an
// agent open here; each subscription starts with one for every open agent,
// for what changed while there was none.
func (c *Core) followProgress() {
	for c.ctx.Err() == nil {
		ch, err := c.b.Events(c.ctx)
		if err == nil {
			for _, a := range c.OpenAgents() {
				c.emit(WindowsChanged{a})
			}
			for _, a := range c.OpenAgents() {
				c.emit(TabStateChanged{a})
			}
			for e := range ch {
				switch e.Step {
				case progress.StepTabsChanged:
					if c.isOpen(e.Agent) {
						c.emit(WindowsChanged{e.Agent})
					}
				case progress.StepPortsChanged:
					if c.isOpen(e.Agent) {
						c.emit(TabStateChanged{e.Agent})
					}
				case progress.StepTabState: // the daemon reads it and says ports.changed
				default:
					c.emit(Progress{e})
				}
			}
		}
		c.sleep(c.every.eventsRetry, c.retry)
	}
}

// sleep waits d, or until wake says or the app ends.
func (c *Core) sleep(d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-wake:
	case <-c.ctx.Done():
	}
}

// OpenAgents are the agents whose sessions are open here, from memory.
func (c *Core) OpenAgents() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Sorted(maps.Keys(c.targets))
}

func (c *Core) isOpen(agent string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.targets[agent]
	return ok
}

// call is a context that ends with the app, and after d.
func (c *Core) call(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.ctx, d)
}
