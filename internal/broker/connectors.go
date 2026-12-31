package broker

import (
	"bytes"
	"context"
	"encoding/json"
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
		if len(has) == 0 {
			return map[string]any{"connectors": has, "note": "The user gave you none. They can, in agentyard, Connectors: tell them if one would help."}, nil
		}
		return map[string]any{"connectors": has}, nil
	}
	var p wire.ConnectorUse
	d := json.NewDecoder(bytes.NewReader(params))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, toolErr("invalid arguments: %v", strings.TrimPrefix(err.Error(), "json: "))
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

// useConnector makes a call that may be made.
func (b *Broker) useConnector(ctx context.Context, caller string, call connectors.Call) (any, error) {
	out, err := b.connectors.Run(ctx, call)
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
	call, err := b.connectors.May(config.MainOf(caller), call)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	return b.useConnector(ctx, caller, call)
}
