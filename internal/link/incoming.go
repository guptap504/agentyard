package link

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/wire"
)

// begin is the start of something at Local, and says whether it may: not any
// more once the link stops, which waits for what has begun.
func (m *Manager) begin() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.over {
		m.busy.Add(1)
	}
	return !m.over
}

// kept does what a message that its sender keeps asks for, once: one that
// comes again gets the answer it got before. It has come from the host
// that's linked, by its name, which the server saw to.
func (m *Manager) kept(s *session, msg *nats.Msg) {
	select {
	case <-s.ready:
	case <-s.ctx.Done():
		return
	}
	if !m.begin() {
		return
	}
	defer m.busy.Done()
	// One at a time: an older session may still be at the one that comes
	// again now, and have the host by the name it had before.
	doing := m.doingFor(s.id)
	doing.Lock()
	defer doing.Unlock()
	if m.peer(s.peer) == nil {
		return // removed, or renamed: the session ends, and it's sent again on the next one
	}
	a, err := m.handle(s, what(msg), msg.Data)
	s.answer(msg, a, err)
}

func (m *Manager) noLonger(s *session) error {
	return &wire.Error{Code: CodeUnknownHost, Message: "this host no longer has " + s.peer + " under hosts:"}
}

// maxTries is how often a message is begun: one that the daemon dies of
// would keep it from all others.
const maxTries = 3

// handle answers a kept message. What it answers is remembered first; an
// error is that it isn't done, and to be sent again.
func (m *Manager) handle(s *session, method string, params json.RawMessage) (answer, error) {
	var k struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(params, &k); err != nil || k.Key == "" {
		return answer{Error: &wire.Error{Code: wire.CodeInvalidParams, Message: method + ": a key is required"}}, nil
	}
	was, err := m.o.Store.seen(s.id, k.Key)
	if err != nil {
		return answer{}, &wire.Error{Code: CodeBusy, Message: "journal: " + err.Error()}
	}
	if was != nil {
		var ack TaskAck
		if method == MethodTask && was.Error == nil && json.Unmarshal(was.Result, &ack) == nil {
			ack.Dup = true
			was.Result = asJSON(ack)
		}
		return *was, nil
	}
	n, err := m.o.Store.trying(s.id, k.Key)
	if err != nil {
		return answer{}, &wire.Error{Code: CodeBusy, Message: "journal: " + err.Error()}
	}
	var result any = struct{}{}
	if n > maxTries {
		err = Refused("the daemon here died %d times as it was at this %s: it isn't tried again", n-1, method)
		method = ""
	}
	switch method {
	case "": // refused
	case MethodTask:
		var p TaskParams
		if err = json.Unmarshal(params, &p); err == nil {
			p.Trace.Local = m.toLocal(s.peer, p.Trace)
			result, err = m.o.Local.Task(s.peer, p)
		}
	case MethodCancel:
		var p CancelParams
		if err = json.Unmarshal(params, &p); err == nil {
			err = m.o.Local.Cancel(s.peer, p)
		}
	case MethodReply:
		var p ReplyParams
		if err = json.Unmarshal(params, &p); err == nil {
			err = m.o.Local.Reply(s.peer, p)
		}
	case MethodKill:
		var p KillParams
		if err = json.Unmarshal(params, &p); err == nil {
			p.Trace.Local = m.toLocal(s.peer, p.Trace)
			err = m.o.Local.Kill(s.peer, p)
		}
	default:
		err = &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
	}
	a := answer{Result: asJSON(result)}
	if err != nil {
		we, ok := errors.AsType[*wire.Error](err)
		if !ok {
			we = &wire.Error{Code: CodeRefused, Message: err.Error()}
		}
		if Retryable(we) {
			m.o.Store.notNow(s.id, k.Key)
			return answer{}, we
		}
		a = answer{Error: we}
	}
	if err := m.o.Store.remember(s.id, k.Key, a); err != nil {
		return answer{}, &wire.Error{Code: CodeBusy, Message: "journal: " + err.Error()}
	}
	return a, nil
}

// now does what a message for now says.
func (m *Manager) now(s *session, msg *nats.Msg) {
	if !m.begin() {
		return
	}
	defer m.busy.Done()
	p := m.peer(s.peer)
	if p == nil {
		s.answer(msg, nil, m.noLonger(s))
		return
	}
	if what(msg) == methodUp && !s.dialed {
		s.answer(msg, struct{}{}, m.register(p, s))
		return
	}
	select {
	case <-s.ready:
	case <-s.ctx.Done():
		return
	}
	switch what(msg) {
	case methodPing:
		s.tell(methodPong, json.RawMessage(msg.Data))
	case methodPong:
		var sent int64
		if json.Unmarshal(msg.Data, &sent) == nil {
			s.rtt.Store(time.Now().UnixNano() - sent)
		}
	case methodCards:
		var c cardSet
		if json.Unmarshal(msg.Data, &c) == nil {
			m.takeCards(p, s, c)
		}
	case methodCard:
		var c Card
		if json.Unmarshal(msg.Data, &c) == nil {
			m.takeCard(p, c)
		}
	case methodProgress:
		var pp ProgressParams
		if json.Unmarshal(msg.Data, &pp) == nil {
			m.o.Local.Progress(s.peer, pp)
		}
	case methodSteps:
		// Only from a host we dial: its agents are ours. A host that dials
		// us is someone whose agents we only peer with.
		var sp StepParams
		if m.weDial(p, s) && json.Unmarshal(msg.Data, &sp) == nil {
			m.o.Local.Step(s.peer, sp)
		}
	case methodForwards:
		var fp ForwardsParams
		if !m.theyDial(p, s) {
			s.answer(msg, nil, Refused("%s dials %s, not the other way round", m.o.Self(), s.peer))
		} else if err := json.Unmarshal(msg.Data, &fp); err != nil {
			s.answer(msg, nil, err)
		} else {
			m.o.Local.Forwarding(s.peer, fp.On)
			s.answer(msg, struct{}{}, nil)
		}
	case methodControl:
		if !m.theyDial(p, s) {
			s.answer(msg, nil, Refused("%s takes open and shell only from a host that dials in to it (it dialled %s)", m.o.Self(), s.peer))
			return
		}
		ask(m, s, msg, controlWait, m.o.Local.Control)
	case methodLogin:
		if !m.weDial(p, s) {
			s.answer(msg, nil, Refused("%s forwards a login only to a host it dials itself, and %s dialled in", m.o.Self(), s.peer))
			return
		}
		ask(m, s, msg, 30*time.Second, m.o.Local.Login)
	case methodBrowse:
		if !m.weDial(p, s) {
			s.answer(msg, nil, Refused("%s has a browser only for a host it dials itself, and %s dialled in", m.o.Self(), s.peer))
			return
		}
		ask(m, s, msg, browseWait, func(ctx context.Context, host string, c wire.BrowseCall) (wire.BrowseAnswer, error) {
			a, err := m.o.Local.Browse(ctx, host, c)
			if errors.Is(err, ErrNoApp) {
				err = &wire.Error{Code: CodeNoApp, Message: err.Error()}
			}
			return a, err
		})
	case methodAccount:
		owner := m.theyDial(p, s)
		ask(m, s, msg, accountWait, func(ctx context.Context, host string, c connectors.FarCall) (connectors.FarAnswer, error) {
			return m.o.Local.Account(ctx, host, owner, c)
		})
	default:
		s.answer(msg, nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + what(msg)})
	}
}

// ask answers msg with what f says, beside the other messages, until the
// link ends or within has passed.
func ask[P, R any](m *Manager, s *session, msg *nats.Msg, within time.Duration, f func(context.Context, string, P) (R, error)) {
	var p P
	if err := json.Unmarshal(msg.Data, &p); err != nil {
		s.answer(msg, nil, &wire.Error{Code: wire.CodeInvalidParams, Message: err.Error()})
		return
	}
	if !m.begin() {
		return
	}
	go func() {
		defer m.busy.Done()
		ctx, cancel := context.WithTimeout(s.ctx, within)
		defer cancel()
		res, err := f(ctx, s.peer, p)
		s.answer(msg, res, err)
	}()
}
