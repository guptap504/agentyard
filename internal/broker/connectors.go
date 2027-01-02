package broker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// Connectors are the services the user connected, for the daemon.
func (b *Broker) Connectors() *connectors.Set { return b.connectors }

// HasAgent says whether an agent of that name is this machine's own.
func (b *Broker) HasAgent(addr string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	return a != nil && a.worker == nil && !a.removed
}

// AnswerFar does a call of an agent on another machine with an account of this
// one, and logs it as agent's: web@laptop.
func (b *Broker) AnswerFar(ctx context.Context, agent string, c connectors.FarCall) (connectors.FarAnswer, error) {
	a, err := b.connectors.Answer(ctx, agent, c)
	if c.What == connectors.FarUse && a.Title != "" && !a.Asks {
		did := map[string]any{"connector": a.Title, "tool": a.Call.Tool, "write": a.Write}
		if a.Error != "" {
			did["error"] = a.Error
		}
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "connector_used", Agent: agent, Detail: did})
		b.mu.Unlock()
	}
	return a, err
}

// connectorWait is how long a call waits for the user's yes before it says
// that it waits. An answer after that is typed in.
const connectorWait = 2 * time.Minute

// connectorCall runs a connector tool for caller.
func (b *Broker) connectorCall(ctx context.Context, caller, method string, params json.RawMessage) (any, error) {
	who := config.MainOf(caller) // a subagent has what its main agent has
	if method == wire.MethodConnectorList {
		var p wire.ConnectorList
		if len(params) > 0 && json.Unmarshal(params, &p) != nil {
			return nil, toolErr("invalid arguments: connector and tool are texts")
		}
		if name, on, far := b.farAccount(who, p.Connector); far {
			what := connectors.FarList
			if p.Tool != "" {
				what = connectors.FarDetail
			}
			a, err := b.cfg.Far(ctx, connectors.FarCall{Agent: who, On: on, What: what, Call: connectors.Call{Connector: name, Tool: p.Tool}})
			if err != nil {
				return nil, toolErr("%v", err)
			}
			if p.Tool != "" {
				return a.Tool, nil
			}
			a.Has = slices.DeleteFunc(a.Has, func(u connectors.Usable) bool { return u.On != "" || !strings.EqualFold(u.Connector, name) })
			if len(a.Has) == 0 {
				return nil, toolErr("you have no connector %q", p.Connector)
			}
			return map[string]any{"connectors": farNamed(a.Has, on)}, nil
		}
		b.connectors.Freshen(ctx, who)
		if p.Tool != "" {
			t, err := b.connectors.Detail(who, p.Connector, p.Tool)
			if err != nil {
				return nil, toolErr("%v", err)
			}
			return t, nil
		}
		has, err := b.connectors.For(who)
		if err != nil {
			return nil, toolErr("%v", err)
		}
		if p.Connector != "" {
			one := slices.DeleteFunc(slices.Clone(has), func(u connectors.Usable) bool { return !strings.EqualFold(u.Connector, strings.TrimSpace(p.Connector)) })
			if len(one) == 0 && len(has) > 0 {
				return nil, toolErr("you have no connector %q", p.Connector)
			}
			has = one
		}
		out := map[string]any{}
		if b.cfg.Far != nil && p.Connector == "" {
			a, err := b.cfg.Far(ctx, connectors.FarCall{Agent: who, What: connectors.FarList})
			if err != nil {
				return nil, toolErr("%v", err)
			}
			has = append(has, farNamed(a.Has, "")...)
			if len(a.Away) > 0 {
				out["away"] = "These machines can't be asked now, so what you may have there is missing: " + strings.Join(a.Away, ", ")
			}
		}
		out["connectors"] = has
		if len(has) == 0 {
			out["note"] = "The user gave you none. They can, in agentyard, Connectors: tell them if one would help."
		}
		return out, nil
	}
	var p wire.ConnectorUse
	d := json.NewDecoder(bytes.NewReader(params))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, toolErr("invalid arguments: %v", strings.TrimPrefix(err.Error(), "json: "))
	}
	if name, on, far := b.farAccount(who, p.Connector); far {
		return b.useFar(ctx, caller, connectors.Call{Connector: name, Tool: p.Tool, Input: p.Input, On: on}, false)
	}
	call, err := b.connectors.May(who, connectors.Call{Connector: p.Connector, Tool: p.Tool, Input: p.Input})
	if err == nil && call.Asks {
		err = b.connectors.Signed(ctx, call)
	}
	if err != nil {
		return nil, toolErr("%v", err)
	}
	if call.Asks {
		return b.askConnector(ctx, caller, call)
	}
	return b.useConnector(ctx, caller, call)
}

// farAccount is an account of who's on another machine: work mail@devbox. One
// of this machine may have an @ in its name too, and comes first.
func (b *Broker) farAccount(who, name string) (connector, on string, far bool) {
	if b.cfg.Far == nil || b.connectors.Has(who, name) {
		return "", "", false
	}
	return connectors.SplitFar(strings.TrimSpace(name))
}

// farNamed gives accounts the names an agent uses them by, which say where
// they are: on, if they don't say so themselves.
func farNamed(has []connectors.Usable, on string) []connectors.Usable {
	out := slices.Clone(has)
	for i := range out {
		out[i].On = cmp.Or(out[i].On, on)
		out[i].Connector += "@" + out[i].On
	}
	return out
}

// useFar has the machine an account lives on do a call, or asks the user if
// that says they're to be asked.
func (b *Broker) useFar(ctx context.Context, caller string, call connectors.Call, approved bool) (any, error) {
	on := call.On
	a, err := b.cfg.Far(ctx, connectors.FarCall{Agent: config.MainOf(caller), On: on, What: connectors.FarUse, Call: call, Approved: approved})
	if err != nil {
		return nil, toolErr("%v", err)
	}
	call = a.Call
	call.On, call.Title, call.About, call.Shown, call.Write = on, a.Title+" on "+on, a.About, a.Shown, a.Write
	if a.Asks {
		if approved {
			return nil, toolErr("%s didn't take the user's yes, so nothing was done: ask again", on)
		}
		return b.askConnector(ctx, caller, call)
	}
	if a.Error != "" {
		err = errors.New(a.Error)
	}
	return b.usedConnector(caller, call, a.Text, err)
}

// useConnector makes a call that may be made.
func (b *Broker) useConnector(ctx context.Context, caller string, call connectors.Call) (any, error) {
	out, err := b.connectors.Run(ctx, call)
	return b.usedConnector(caller, call, out, err)
}

// usedConnector logs a call that was made, and gives what came of it.
func (b *Broker) usedConnector(caller string, call connectors.Call, out string, err error) (any, error) {
	did := map[string]any{"connector": call.Title, "tool": call.Tool, "write": call.Write}
	if err != nil {
		did["error"] = err.Error()
	}
	b.mu.Lock()
	b.audit(audit.Entry{Kind: "connector_used", Agent: caller, Detail: did})
	b.mu.Unlock()
	switch {
	case err != nil:
		return nil, toolErr("%s: %v", call.Title, err)
	case call.Write:
		b.note(caller, progress.OpConnector, progress.StepConnector, fmt.Sprintf("used %s: %s", call.Title, call.About), did)
	}
	return wire.ConnectorAnswer{Text: out}, nil
}

// askConnector asks the user about a call, with all of what it would send,
// and waits a while for the answer.
func (b *Broker) askConnector(ctx context.Context, caller string, call connectors.Call) (any, error) {
	raw, err := json.Marshal(call)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	b.mu.Lock()
	a := b.agents[caller]
	if a == nil {
		b.mu.Unlock()
		return nil, toolErr("no local agent %s", caller)
	}
	for _, t := range b.sortedTasks() { // asked again, the user still has one question
		if t.From == caller && t.Status == wire.TaskAwaitingApproval && t.Admin != nil && t.Admin.Method == wire.MethodConnectorUse && bytes.Equal(t.Admin.Params, raw) {
			b.mu.Unlock()
			return waitsForUser(t.ID), nil
		}
	}
	what := call.Title + ": " + call.About
	msg := what
	if call.Shown != "" {
		msg += "\n\n" + call.Shown
	}
	t := b.newHeldLocked(caller, wire.MethodConnectorUse, raw, nil, msg, what)
	t.waiters++
	b.persistLocked()
	limit := connectorWait
	if c := contextOf(a.spec).WaitCap; c > 0 {
		limit = min(limit, c)
	}
	b.mu.Unlock()
	b.publish()

	capped := make(chan struct{})
	timer := b.clk.AfterFunc(limit, func() { close(capped) })
	defer timer.Stop()
	select {
	case <-t.done:
	case <-capped:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t.waiters--
	if t.open() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return waitsForUser(t.ID), nil
	}
	if err := ctx.Err(); err != nil { // it left as the answer came
		if t.waiters == 0 {
			b.queueReply(t)
		}
		return nil, err
	}
	t.seen, t.ReplyVia = true, "tool_result"
	b.persistLocked()
	if t.Status == wire.TaskCompleted {
		return wire.ConnectorAnswer{Text: t.Summary}, nil
	}
	return nil, toolErr("%s", t.Error)
}

func waitsForUser(id string) wire.ConnectorAnswer {
	return wire.ConnectorAnswer{TaskID: id, Status: wire.TaskAwaitingApproval,
		Note: fmt.Sprintf("Not done yet: it waits for the user's yes, as task %s. What came of it is typed into your pane as [a2a reply · from %s · task %s]. Go on with what doesn't need it, or end your turn. Don't poll, and don't ask again.", id, UserSender, id)}
}

// useApproved makes a call the user said yes to, if it may still be made and
// is still the one they were shown.
func (b *Broker) useApproved(ctx context.Context, caller string, raw json.RawMessage) (any, error) {
	var call connectors.Call
	if err := json.Unmarshal(raw, &call); err != nil || call.Script == "" {
		return nil, toolErr("what was approved can't be read, so nothing was done")
	}
	if call.On != "" {
		return b.useFar(ctx, caller, call, true)
	}
	call, err := b.connectors.May(config.MainOf(caller), call)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	return b.useConnector(ctx, caller, call)
}
