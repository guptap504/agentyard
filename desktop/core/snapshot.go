package core

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// Snapshot is the mesh and the daemon's live view of it.
type Snapshot struct {
	At          time.Time
	MeshFile    string
	Home        string
	Error       string // why the mesh or the daemon couldn't be read
	Warnings    []string
	Daemon      *control.DaemonInfo // nil: no daemon runs
	DaemonOlder bool                // the daemon is another build than this app's: offer RestartDaemon
	// Relaunch: an update replaced the agentyard command, and the daemon is
	// the next version's already: offer to restart the app (System().Relaunch).
	Relaunch bool
	// DaemonStarting: the app is starting the daemon (it does when it opens
	// and none runs); DaemonStartError: why that failed.
	DaemonStarting   bool
	DaemonStartError string
	// DaemonSetup: what setting up this machine is doing now, before the
	// daemon's first start (downloading smolvm or Rex).
	DaemonSetup string
	Agents      []Agent
	Peers       map[string][]string // who each agent may message
	Tasks       []wire.Task
	Paused      *control.PauseInfo
	Links       []control.LinkInfo
	Git         []gitguard.Warning
	Versions    []versions.Status // of the harnesses that this machine's agents have
	Update      UpdateInfo        // the app's self-updater
}

// Agent is one agent: its card, plus what the app adds.
type Agent struct {
	registry.Card
	Running bool // has a session to show
	Away    bool // on another machine, whose link is down: it may run or not
	// Unseen: it finished (working → idle) while you weren't looking at it.
	Unseen bool
	// Attention says why it needs you ("" = it doesn't): blocked, or
	// tasks waiting for your accept or approval.
	Attention string
}

// Agent is the agent at an address, or nil.
func (s *Snapshot) Agent(address string) *Agent {
	for i := range s.Agents {
		if s.Agents[i].Address == address {
			return &s.Agents[i]
		}
	}
	return nil
}

// Snapshot reads the mesh now (SnapshotChanged brings it whenever it
// changes).
func (c *Core) Snapshot() Snapshot { return c.refresh(false) }

// Now is the last snapshot read, from memory.
func (c *Core) Now() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}

func (c *Core) pollSnapshots() {
	for c.ctx.Err() == nil {
		c.refresh(false)
		every := c.every.pollBehind
		if c.front.Load() {
			every = c.every.pollFront
		}
		c.sleep(every, c.wake)
	}
}

func (c *Core) forceRefresh() { c.refresh(true) }

// refresh reads the mesh, works out what changed since the last read (for
// unseen markers and notifications) and pushes it if anything did, or if
// force is set.
func (c *Core) refresh(force bool) Snapshot {
	c.refreshing.Lock()
	defer c.refreshing.Unlock()
	ctx, cancel := c.call(10 * time.Second)
	defer cancel()
	raw := c.b.Snapshot(ctx)
	if c.ctx.Err() != nil {
		return c.Now() // closing: what it read is of a cancelled call
	}
	snap := Snapshot{
		At: raw.At, MeshFile: raw.MeshFile, Home: raw.Home, Warnings: raw.Warnings, Daemon: raw.Daemon,
		DaemonOlder: raw.DaemonOlder, Peers: raw.Peers, Tasks: raw.Tasks, Paused: raw.Paused, Links: raw.Links, Git: raw.Git, Versions: raw.Versions,
		Update: c.Update(),
	}
	if raw.Err != nil {
		var states []state.State // the daemon may still say, though mesh.yaml can't be read
		for _, l := range raw.Live {
			states = append(states, l.State)
		}
		c.agentsAt(states)
		if c.keepLast(force, func(s *Snapshot) { s.Error = raw.Err.Error() }) {
			return c.Now()
		}
		snap.Error = raw.Err.Error()
	} else if raw.Daemon == nil && c.revive() {
		if c.keepLast(force, func(s *Snapshot) { s.Error, s.Daemon, s.DaemonStarting = "", nil, true }) {
			return c.Now()
		}
	}
	if b := c.replacedBy(); b != "" && raw.Daemon != nil && raw.Daemon.Build == b {
		snap.DaemonOlder, snap.Relaunch = false, true
	}
	snap, events, changed := c.took(snap, raw, force)
	if raw.Err == nil {
		var states []state.State
		for _, a := range snap.Agents {
			states = append(states, a.State)
		}
		c.agentsAt(states)
	}
	c.lookAtWays(raw.Links)
	if changed {
		c.emit(SnapshotChanged{snap})
	}
	for _, e := range events {
		c.emit(e)
	}
	return snap
}

// took notes what a snapshot just read says of each agent and task since the
// last, and keeps it as the latest.
func (c *Core) took(snap Snapshot, raw ui.Snapshot, force bool) (_ Snapshot, events []Event, changed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw.Daemon == nil {
		snap.DaemonStarting, snap.DaemonStartError = c.daemonStarting, c.daemonStartErr
		if snap.DaemonStarting {
			snap.DaemonSetup = c.daemonSetup
		}
	}
	for _, card := range raw.Cards {
		prev, seen := c.states[card.Address]
		c.states[card.Address] = card.State
		if seen && (prev == state.Working || prev == state.Waiting) && card.State == state.Idle && card.Address != c.viewing {
			c.unseen[card.Address] = true // marked in the sidebar; not a notification
		}
		if seen && prev != state.Error && card.State == state.Error {
			why := card.StartError
			if why == "" && card.StateReason != nil {
				why = strings.ReplaceAll(*card.StateReason, "_", " ")
			}
			events = append(events, AgentFailed{card.Address, why})
		}
		if seen && prev != state.Blocked && card.State == state.Blocked {
			events = append(events, AgentBlocked{card.Address})
		}
		if card.State == state.Working {
			delete(c.unseen, card.Address)
		}
		snap.Agents = append(snap.Agents, Agent{Card: card, Running: ui.Running(card), Away: ui.Away(card), Unseen: c.unseen[card.Address], Attention: attention(card)})
	}
	for _, t := range raw.Tasks {
		if t.Held != "" && !c.held[t.TaskID] {
			c.held[t.TaskID] = true
			events = append(events, TaskHeld{t})
		}
	}
	fixing, failed := map[string]bool{}, map[string]wire.Task{}
	for _, t := range raw.Tasks {
		if t.From != wire.CheckSender {
			continue
		}
		if t.Check == wire.CheckFixing {
			fixing[t.TaskID] = true
		} else if t.Check == wire.CheckFailed && c.fixing[t.TaskID] && t.Created >= failed[t.To].Created {
			failed[t.To] = t // by the last of what it was told
		}
	}
	if raw.Daemon != nil {
		c.fixing = fixing
	}
	for _, to := range slices.Sorted(maps.Keys(failed)) {
		events = append(events, ChecksFailed{to, failed[to].TaskID, failed[to].CheckNote})
	}
	key := keyOf(snap)
	changed = force || key != c.snapKey
	c.snap, c.snapKey = snap, key
	c.hadDaemon = c.hadDaemon || raw.Daemon != nil
	return snap, events, changed
}

// revive starts the daemon again after it died (a crash, a kill), and reports
// whether that's under way. One that keeps dying isn't started for ever.
func (c *Core) revive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reviving {
		return true
	}
	// One that's ending isn't dead yet, and is at the next look.
	if !c.hadDaemon || c.daemonStarting || c.stopping.Load() || !c.gui.DaemonDied() {
		return false
	}
	now := time.Now()
	c.revived = slices.DeleteFunc(c.revived, func(t time.Time) bool { return now.Sub(t) > 10*time.Minute })
	if len(c.revived) >= 3 {
		c.daemonStartErr, c.hadDaemon = "it stopped by itself three times in ten minutes", false
		return false
	}
	c.revived = append(c.revived, now)
	c.reviving = true
	go func() {
		ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
		defer cancel()
		_, err := c.gui.EnsureDaemon(ctx)
		c.mu.Lock()
		c.reviving, c.daemonStartErr = false, ""
		if err != nil && c.ctx.Err() == nil {
			c.daemonStartErr = err.Error()
		}
		c.mu.Unlock()
		c.forceRefresh()
	}()
	return true
}

// keepLast has the last snapshot that said what agents there are stand, with
// a change that says why there's no newer one: a mesh.yaml with a typo, or a
// daemon that doesn't answer, says nothing of them, and their terminals and
// editors aren't closed over it. false: there's none yet.
func (c *Core) keepLast(force bool, change func(*Snapshot)) bool {
	c.mu.Lock()
	if len(c.snap.Agents) == 0 {
		c.mu.Unlock()
		return false
	}
	snap := c.snap
	change(&snap)
	snap.Update = c.Update()
	key := keyOf(snap)
	changed := force || key != c.snapKey
	c.snap, c.snapKey = snap, key
	c.mu.Unlock()
	if changed {
		c.emit(SnapshotChanged{snap})
	}
	return true
}

// keyOf is all of a snapshot but the time it was read.
func keyOf(s Snapshot) string {
	s.At = time.Time{}
	b, _ := json.Marshal(s)
	return string(b)
}

// attention is why an agent needs you, or "".
func attention(c registry.Card) string {
	n := 0
	if c.Inbox != nil {
		n = c.Inbox.AwaitingAccept + c.Inbox.AwaitingApproval
	}
	switch {
	case c.State == state.Blocked:
		r := "blocked"
		if c.StateReason != nil {
			switch state.Reason(*c.StateReason) {
			case state.ReasonAsks:
				return "asks something in its window before it starts"
			case state.ReasonSignIn:
				return "waits for you to sign in"
			case state.ReasonLoginRefused:
				return "its login was refused: sign in again"
			}
			r += ": " + *c.StateReason
		}
		return r
	case n == 1:
		return "a task waits for you"
	case n > 1:
		return strconv.Itoa(n) + " tasks wait for you"
	}
	return ""
}

// Viewing says which agent is on screen ("" = none): its unseen marker
// clears, and it doesn't get one while you watch it.
func (c *Core) Viewing(agent string) {
	c.mu.Lock()
	c.viewing = agent
	changed := c.unseen[agent]
	delete(c.unseen, agent)
	c.mu.Unlock()
	if changed {
		c.forceRefresh()
	}
}
