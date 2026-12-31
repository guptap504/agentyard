package broker

// What an agent's Rex session holds besides the agent itself, for its
// removal: a stop leaves the shells people opened there open, but a removed
// agent has no place to show them any more, so they go with it.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/wire"
)

// terminal is one block of an agent's session that's its own and isn't
// where its harness runs.
type terminal struct {
	block   string
	byAgent bool   // agentyard_open_tab opened it
	program string // in front of its shell, or what it was opened to run ("": a shell, or not known)
}

// Terminals says which terminals are open in addr's Rex session besides its
// harness's: only its own, never another agent's in the same session (a
// worker's, another orchestrator's).
func (b *Broker) Terminals(ctx context.Context, addr string) (wire.Terminals, error) {
	b.mu.Lock()
	a := b.agents[addr]
	b.mu.Unlock()
	if a == nil {
		return wire.Terminals{}, nil // nothing runs it: it has none
	}
	_, _, ts, err := b.terminals(ctx, a, true)
	return terminalsOf(ts), err
}

func terminalsOf(ts []terminal) wire.Terminals {
	out := wire.Terminals{Open: len(ts)}
	for _, t := range ts {
		if t.byAgent {
			out.ByAgents++
		}
		if t.program != "" && !slices.Contains(out.Programs, t.program) {
			out.Programs = append(out.Programs, t.program)
		}
	}
	slices.Sort(out.Programs)
	return out
}

func openTerminals(n int) string {
	if n == 1 {
		return "open terminal"
	}
	return fmt.Sprintf("%d open terminals", n)
}

// StopAndClose stops an agent that's being removed (Stop), closes the
// terminals left in its Rex session with what runs in them, and says which
// those were. One that's starting is stopped, and its terminals closed,
// once its start has ended.
func (b *Broker) StopAndClose(ctx context.Context, addr string) (wire.Terminals, error) {
	was, _ := b.Terminals(ctx, addr) // the stop looks again, and says why it couldn't
	b.mu.Lock()
	if a := b.agents[addr]; a != nil {
		a.closeAll = true // dropEmptySession, at the end of the stop, closes them
	}
	b.mu.Unlock()
	return was, b.Stop(addr)
}

// terminals finds them, and the session and server they're in; programs
// also asks what runs in each. Called without the lock.
func (b *Broker) terminals(ctx context.Context, a *agent, programs bool) (driver.Rex, string, []terminal, error) {
	b.mu.Lock()
	rex, label, window, inVM := b.rexOf(a), a.spec.RexSession(), a.spec.RexWindow(), a.vmRex != nil
	session := a.block.SessionID
	if session == "" {
		session = a.watching
	}
	own, opened, cmds := clonedMap(a.tabs), clonedMap(a.opened), clonedMap(a.tabCmd)
	for blk := range opened {
		own[blk] += "" // opened by an agent for this one
	}
	skip := map[string]bool{a.block.ID: true, a.deadLaunch.ID: true}
	// The session may be others' too, as the orchestrators' is, or anybody's
	// by that name on a server somebody named: only what's known as the
	// agent's is.
	shared := b.cfg.Servers != nil && b.cfg.Servers.Named || config.SubOf(a.addr) != ""
	for _, o := range b.agents {
		if o == a || o.spec == nil {
			continue
		}
		skip[o.block.ID], skip[o.deadLaunch.ID] = true, true
		for blk := range o.tabs {
			skip[blk] = true
		}
		if a.worker == nil && o.worker == nil && config.MainOf(o.addr) == config.MainOf(a.addr) {
			continue // the session's other tabs are its main agent's
		}
		shared = shared || o.worker == nil && o.spec.RexSession() == label
	}
	b.mu.Unlock()
	if session == "" {
		if !inVM {
			session, _, _ = rex.FindSession(ctx, label)
		}
		if session == "" {
			return rex, "", nil, nil
		}
	}
	wins, err := rex.Layout(ctx, session)
	if errors.Is(err, driver.ErrNoBlock) {
		return rex, "", nil, nil
	} else if err != nil {
		return rex, session, nil, err
	}
	var out []terminal
	for _, w := range wins {
		for _, blk := range w.Blocks {
			_, mine := own[blk]
			if skip[blk] || shared && !mine {
				continue
			}
			t := terminal{block: blk, byAgent: opened[blk] != ""}
			if programs || !mine {
				p, err := rex.Process(ctx, session, blk)
				switch {
				case errors.Is(err, driver.ErrNoBlock):
					continue // closed meanwhile
				case err != nil: // it's open, whatever runs in it
				case p.Exited && !mine && w.Label == window && len(w.Blocks) == 1:
					continue // what a start that failed left (closeDead)
				case p.Exited:
				case p.Foreground != "" && !p.ForegroundSelf:
					t.program = p.Foreground
				case cmds[blk] != "":
					t.program = filepath.Base(strings.Fields(cmds[blk] + " ?")[0])
				case own[blk] == tabOwn && !p.Shell:
					t.program = p.Program
				}
			}
			out = append(out, t)
		}
	}
	return rex, session, out, nil
}

// closeTerminals closes them for good, and says how many it closed. Called
// without the lock.
func (b *Broker) closeTerminals(a *agent, errs *[]error, parts *[]string) {
	rex, session, ts, err := b.terminals(b.ctx, a, false)
	if err != nil {
		*errs = append(*errs, err)
		*parts = append(*parts, "couldn't look at its terminals: "+err.Error())
		return
	}
	closed := 0
	for _, t := range ts {
		if err := rex.CloseBlock(b.ctx, session, t.block); err != nil {
			*errs = append(*errs, err)
			*parts = append(*parts, "couldn't close one of its terminals: "+err.Error())
			continue
		}
		closed++
	}
	if closed > 0 {
		*parts = append(*parts, fmt.Sprintf("closed its %d other terminal(s)", closed))
	}
}
