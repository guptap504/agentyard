package broker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// Subagents (config.Subagent): each is an agent here, with its own window,
// conversation, queue and state, in the sandbox and Rex session of its main
// agent. That sandbox runs while any of them does; the session's other tabs
// are the main agent's; and its repo spec is what they all run on.

// mainOf is a subagent's main agent (nil if it isn't there), or a. Callers
// hold mu.
func (b *Broker) mainOf(a *agent) *agent {
	if a == nil || a.worker != nil || config.SubOf(a.addr) == "" {
		return a
	}
	return b.agents[config.MainOf(a.addr)]
}

// crew is the others in a's sandbox: its main agent and that one's
// subagents, the main agent first. Callers hold mu.
func (b *Broker) crew(a *agent) []*agent {
	if a == nil || a.worker != nil {
		return nil
	}
	main := config.MainOf(a.addr)
	var out []*agent
	for _, o := range b.agentList() {
		if o != a && o.worker == nil && config.MainOf(o.addr) == main {
			out = append(out, o)
		}
	}
	return out
}

// crewUp is those of crew that run, or are starting. Callers hold mu.
func (b *Broker) crewUp(a *agent) []*agent {
	var out []*agent
	for _, o := range b.crew(a) {
		if o.block.ID != "" || o.spawning {
			out = append(out, o)
		}
	}
	return out
}

// blockIn is a window of an agent that runs in a's sandbox: a's own, or one
// of its crew's (none: nothing runs there). Callers hold mu.
func (b *Broker) blockIn(a *agent) driver.Block {
	if a.block.ID != "" {
		return a.block
	}
	for _, o := range b.crew(a) {
		if o.block.ID != "" {
			return o.block
		}
	}
	return driver.Block{}
}

func addrs(as []*agent) string {
	var out []string
	for _, a := range as {
		out = append(out, a.addr)
	}
	return strings.Join(out, ", ")
}

// lockBox takes a's sandbox for a start, or for putting it down: one at a
// time of those that share it.
func (b *Broker) lockBox(ctx context.Context, a *agent, wait func(others string)) (release func(), err error) {
	key := a.addr
	b.mu.Lock()
	if a.worker == nil {
		key = config.MainOf(a.addr)
	}
	if b.boxes == nil {
		b.boxes = map[string]chan struct{}{}
	}
	box := b.boxes[key]
	if box == nil {
		box = make(chan struct{}, 1)
		b.boxes[key] = box
	}
	others := addrs(b.crewUp(a))
	b.mu.Unlock()
	select {
	case box <- struct{}{}:
	default:
		if wait != nil {
			wait(others)
		}
		select {
		case box <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return func() { <-box }, nil
}

// lockBoxToStop is lockBox for putting the sandbox down.
func (b *Broker) lockBoxToStop(a *agent) (release func(), err error) {
	return b.lockBox(b.ctx, a, nil)
}

// errSharedBox: a start needs the sandbox made anew while others run in it.
var errSharedBox = errors.New("its sandbox has to be made anew")

// sharedBox is why a's sandbox can't be made anew, which it would be for why:
// somebody else runs in it. nil: nobody does.
func (b *Broker) sharedBox(a *agent, why string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	up := b.crewUp(a)
	if len(up) == 0 {
		return nil
	}
	is := "is"
	if len(up) > 1 {
		is = "are"
	}
	return fmt.Errorf("%w (%s), and %s %s running in it: restart %s, which restarts what runs with it", errSharedBox, why, addrs(up), is, config.MainOf(a.addr))
}

// endCrew ends the harnesses that run in a's sandbox beside a's, which is
// about to go, and says how to start them again once it's gone. The turn each
// was in is re-delivered, as in a restart. Called without the lock.
func (b *Broker) endCrew(a *agent) (again func()) {
	type window struct {
		rex driver.Rex
		blk driver.Block
	}
	var ended []*agent
	var wins []window
	b.mu.Lock()
	up := b.crewUp(a)
	b.mu.Unlock()
	for _, o := range up {
		b.mu.Lock()
		if b.cancelStart(o, cancelRestart) {
			continue // its start ends, then it's restarted; that released mu
		}
		if o.block.ID == "" || o.spawning {
			b.mu.Unlock()
			continue
		}
		wins = append(wins, window{b.rexOf(o), o.block})
		o.relaunch, o.op, o.waiting = true, progress.OpRestart, false
		b.exited(o)
		o.spawning = true // no pump starts it until the sandbox is down
		ended = append(ended, o)
		b.note(o.addr, progress.OpRestart, progress.StepStop, "stopping its harness: "+a.addr+" restarts, and the sandbox they share is made anew; it's started again then, continuing its conversation", nil)
		b.mu.Unlock()
	}
	for _, w := range wins {
		_ = w.rex.CloseBlock(b.ctx, w.blk.SessionID, w.blk.ID)
	}
	return func() {
		for _, o := range ended {
			b.mu.Lock()
			o.spawning = false
			o.m.Apply(state.ChildExited{At: b.clk.Now()})
			if o.stoppedByUser || o.removed {
				o.relaunch, o.op = false, ""
			}
			b.persistLocked()
			b.mu.Unlock()
			b.kick(o)
		}
	}
}

// retryCrew has the subagents whose start waits for a new sandbox tried
// again. Callers hold mu.
func (b *Broker) retryCrew(a *agent) (kick []*agent) {
	for _, o := range b.crew(a) {
		if o.startFail != nil && o.startFail.shared {
			o.startFail, o.failure = nil, ""
			kick = append(kick, o)
		}
	}
	return kick
}

// sayer is who says hello on addr's socket: addr, or the subagent of its that
// hint names. They're in one sandbox, which is what the socket tells apart.
func (b *Broker) sayer(addr, hint string) string {
	if hint == "" || hint == addr || config.MainOf(hint) != addr {
		return addr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.agents[hint]; a == nil || a.worker != nil {
		return addr
	}
	return hint
}
