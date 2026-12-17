package broker

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/smolmesh/smolmesh/internal/audit"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// Hook applies one hook from an agent's socket, received at at (the host
// timestamps every hook; guest clocks drift). Replayed hooks from the
// guest spool arrive in order and are applied the same way. The result is
// the ack; for SessionStart it carries the brief.
func (b *Broker) Hook(addr string, p wire.HookParams, at time.Time) (wire.HookResult, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return wire.HookResult{}, fmt.Errorf("no local agent %s", addr)
	}
	if b.stoppedNow(a, b.clk.Now()) {
		// Stopped, and no start under way: the hook is the old session's
		// (spooled before the stop, or raced it), or from a harness
		// smolmesh didn't start. It must not bring the agent back to
		// life (PLAN "Stops and restarts"). A SessionStart still gets its
		// brief: whoever started it should know the mesh.
		b.audit(audit.Entry{At: at, Kind: "hook_ignored", Agent: addr, Detail: map[string]any{"event": p.Event, "replayed": p.Replayed, "why": "stopped"}})
		var res wire.HookResult
		if p.Event == "SessionStart" {
			res.Stdout = b.brief(a)
		}
		b.mu.Unlock()
		return res, nil
	}
	a.m.Apply(state.Hook{Event: p.Event, Input: p.Input, At: at})
	var in struct {
		AgentID string `json:"agent_id"`
		Prompt  string `json:"prompt"`
		Source  string `json:"source"`
		Reason  string `json:"reason"` // SessionEnd: prompt_input_exit is /exit
	}
	_ = json.Unmarshal(p.Input, &in) // a non-object input has no fields
	var res wire.HookResult
	if in.AgentID == "" { // subagent hooks never change the main session
		switch p.Event {
		case "UserPromptSubmit":
			b.confirmed(a, in.Prompt)
		case "Stop", "Interrupt", "StopFailure":
			a.turn = nil // the turn ended: nothing to re-deliver if it dies now
		case "SessionEnd":
			a.turn = nil
			// /exit: a child_exited 0 follows, and it's a stop, not a crash.
			a.exiting = in.Reason == "prompt_input_exit"
		case "SessionStart":
			if p.TTY != "" {
				a.tty = p.TTY
			}
			a.exiting = false
			if a.ready != nil {
				if a.launched {
					detail := map[string]any{"source": in.Source}
					if p.TTY != "" {
						detail["tty"] = p.TTY
					}
					a.ready.OK(progress.StepHarness, "SessionStart: the harness is up; checking its input box", detail)
				} else if a.sessionAt.IsZero() {
					a.sessionAt = at
				}
			}
			res.Stdout = b.brief(a)
			if p.Replayed && !a.briefQueued() {
				// Spooled while the broker was down: Claude never got this
				// brief into context, so type it at the next stable idle.
				b.enqueue(a, b.briefDelivery(a), false)
			}
		}
	}
	if p.Replayed || p.Event == "SessionStart" || p.Event == "SessionEnd" || p.Event == "StopFailure" {
		b.audit(audit.Entry{At: at, Kind: "hook", Agent: addr, Detail: map[string]any{"event": p.Event, "replayed": p.Replayed, "source": in.Source, "reason": in.Reason, "tty": p.TTY}})
	}
	b.mu.Unlock()
	b.kick(a)
	return res, nil
}

// brief is the SessionStart context (§4.1): who the agent is, its peers,
// and the a2a tools by their exact names (Claude defers MCP tools behind
// ToolSearch, so the names must be in context). It replaces any earlier
// brief and holds no volatile state such as peer status. Callers hold mu.
func (b *Broker) brief(a *agent) string {
	s := a.spec
	var peers []string
	for _, p := range b.mesh().PeersOf(s.Address()) {
		d := "`" + p + "`"
		if ps := b.specOf(p); ps != nil && strings.TrimSpace(ps.Description) != "" {
			d += ": " + oneLine(ps.Description, 200)
		}
		for _, r := range s.Reads {
			if r == p {
				d += fmt.Sprintf(" (its repo is mounted read-only at /peers/%s: read, build and run it there)", p)
			}
		}
		peers = append(peers, d)
	}
	var w strings.Builder
	fmt.Fprintf(&w, "smolmesh brief (replaces any earlier smolmesh brief): you are `%s`", s.Name)
	if s.Kind == "orchestrator" {
		w.WriteString(", an orchestrator in a smolmesh mesh of project agents. The projects you coordinate are mounted read-only under /projects; their agents make the changes.")
	} else {
		w.WriteString(", the agent for the project in /workspace, in a smolmesh mesh of project agents.")
	}
	if len(peers) == 0 {
		w.WriteString(" You have no peers, so there's no one to delegate to.")
		return w.String()
	}
	fmt.Fprintf(&w, " Peers: %s.", strings.Join(peers, "; "))
	w.WriteString(" When your work needs a change in a peer's project, don't make it or work around it yourself: delegate it with the a2a_send_task tool (peer, message), saying exactly what you need. It waits for the reply by default; the reply carries a summary, a commit, and any deviations or breaking changes: read those first." +
		" Messages that start with `[a2a · from <agent> · task <id>]` are tasks for you: do the work, then call a2a_reply(task_id, summary, artifacts) once. `[a2a reply · …]` messages are replies to tasks you sent, and `[a2a cancel · …]` cancels a task you have." +
		" smolmesh task ids look like t-N. a2a_get_task with no id lists your open tasks, a2a_check_inbox shows full message bodies, a2a_list_peers shows peers' live state, and a2a_cancel_task stops a task you sent.")
	return w.String()
}
