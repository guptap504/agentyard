package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/chat"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

var (
	_ control.Prompter = (*Daemon)(nil)
	_ chat.Agents      = (*Daemon)(nil)
)

// startChats runs the chats the user writes to their agents in
// (internal/chat).
func (d *Daemon) startChats(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	name, _ := os.Hostname()
	s := chat.Start(ctx, chat.Config{Set: d.Broker.Connectors(), Agents: d, Computer: strings.TrimSuffix(name, ".local"), Log: d.log, Telegram: fakeTelegram(d.o.Getenv),
		Home: d.o.Dir, Hand: d.handChat, Gone: d.o.Link.ChatGone,
		Dials: func(host string) bool { return d.Broker.Mesh().Host(host) != nil },
	})
	d.chats.Store(s)
	return func() {
		cancel()
		s.Wait()
	}
}

// Prompt is an agent's screen, and the prompt it waits at (control.Prompter).
func (d *Daemon) Prompt(ctx context.Context, agent string) (wire.Prompt, error) {
	host, name, ok := d.remoteAgent(agent)
	if !ok {
		return d.Broker.Prompt(ctx, agent)
	}
	var p wire.Prompt
	err := d.controlAgent(ctx, host, name, control.MethodPrompt, control.AgentParams{Agent: name}, &p)
	return p, olderHost(err, host)
}

// AnswerPrompt types the user's answer to it.
func (d *Daemon) AnswerPrompt(ctx context.Context, p wire.PromptAnswer) error {
	host, name, ok := d.remoteAgent(p.Agent)
	if !ok {
		return d.Broker.AnswerPrompt(ctx, p)
	}
	p.Agent = name
	return olderHost(d.controlAgent(ctx, host, name, control.MethodAnswerPrompt, p, nil), host)
}

// handChat asks host to stand by for one of this computer's chats.
func (d *Daemon) handChat(ctx context.Context, host string, s chat.Stand) (chat.Stood, error) {
	var out chat.Stood
	h := d.Broker.Mesh().Host(host)
	if h == nil || h.URL == "" {
		return out, fmt.Errorf("%w: this computer doesn't connect to %s", chat.ErrNoHost, host)
	}
	return out, olderHost(d.control(ctx, host, control.MethodChatStand, s, &out), host)
}

// Held are the tasks that wait for the user on other machines.
func (d *Daemon) Held(ctx context.Context, hosts []string) map[string][]wire.Task {
	out := map[string][]wire.Task{}
	for _, l := range d.Links() {
		if !l.Up || !l.Dials || !slices.Contains(hosts, l.Host) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var all control.HeldTasks
		err := d.control(ctx, l.Host, control.MethodHeld, struct{}{}, &all)
		cancel()
		if err != nil {
			continue
		}
		out[l.Host] = []wire.Task{}
		for _, t := range all.Tasks {
			out[l.Host] = append(out[l.Host], chat.Afar(t, l.Host, all.You))
		}
	}
	return out
}

func heldOf(tasks []wire.Task) []wire.Task {
	return slices.DeleteFunc(tasks, func(t wire.Task) bool { return t.Held != "approval" && t.Held != "accept" })
}

// Decide is the user's word on a task that waits for it, here or, as
// t-4@devbox, on a machine this one dials.
func (d *Daemon) Decide(ctx context.Context, task, what string) error {
	if id, host, far := strings.Cut(task, "@"); far && d.Broker.Mesh().Host(host) != nil {
		return olderHost(d.control(ctx, host, control.MethodDecide, control.DecideParams{TaskID: id, What: what}, nil), host)
	}
	switch what {
	case "approve":
		return d.Broker.Approve(task)
	case "deny":
		return d.Broker.Deny(task)
	case "accept":
		return d.Broker.Accept(task)
	case "defer":
		return d.Broker.Defer(task)
	}
	return fmt.Errorf("unknown decision %q", what)
}

// Changes is what changed in an agent's folder.
func (d *Daemon) Changes(ctx context.Context, agent string) (vcs.Status, error) {
	st, err := d.GitStatus(ctx, control.GitParams{Agent: config.MainOf(agent)})
	return st.Status, err
}

// Steer has an agent stop, restart, or interrupt what it's doing.
func (d *Daemon) Steer(ctx context.Context, agent, what string) error {
	switch what {
	case "stop":
		return d.Stop(ctx, agent)
	case "restart":
		return d.Restart(ctx, agent)
	case "interrupt":
		if host, name, far := d.remoteAgent(agent); far {
			return olderHost(d.controlAgent(ctx, host, name, control.MethodInterrupt, control.AgentParams{Agent: name}, nil), host)
		}
		return d.Broker.Interrupt(ctx, agent)
	}
	return fmt.Errorf("an agent can't %s", what)
}

// chatFromLink is what the computer that dials this one asks for its chats.
func (d *Daemon) chatFromLink(ctx context.Context, host, method string, raw json.RawMessage) (any, error) {
	switch method {
	case control.MethodHeld:
		return control.HeldTasks{You: host, Tasks: heldOf(d.Broker.Tasks())}, nil
	case control.MethodDecide:
		var p control.DecideParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if strings.Contains(p.TaskID, "@") {
			return nil, errors.New("a decision from another host is on a task of this one")
		}
		d.log.Info("links: "+host+"'s user says "+p.What+" to "+p.TaskID, "host", host)
		return struct{}{}, d.Decide(ctx, p.TaskID, p.What)
	case control.MethodInterrupt:
		var p control.AgentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if strings.Contains(p.Agent, "@") {
			return nil, errors.New("interrupt from another host names an agent of this one")
		}
		d.log.Info("links: "+host+"'s user interrupts "+p.Agent, "host", host)
		return struct{}{}, d.Broker.Interrupt(ctx, p.Agent)
	}
	var p chat.Stand
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	c := d.chats.Load()
	if c == nil {
		return nil, errors.New("agentyard is starting there: try again in a moment")
	}
	return c.Stand(host, p)
}

func olderHost(err error, host string) error {
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return errors.New(host + "'s agentyard is older than this one: update it in Machines")
	}
	return err
}

func (d *Daemon) promptFromLink(ctx context.Context, host, method string, raw json.RawMessage) (any, error) {
	var p wire.PromptAnswer
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.Agent, "@") {
		return nil, errors.New("a prompt asked for from another host is an agent's of this one")
	}
	if method == control.MethodPrompt {
		return d.Broker.Prompt(ctx, p.Agent)
	}
	d.log.Info("links: "+host+"'s user answers the prompt of "+p.Agent, "host", host)
	return struct{}{}, d.Broker.AnswerPrompt(ctx, p)
}

// fakeTelegram is a stand-in on this computer, for trying it out ("": none).
func fakeTelegram(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	if at := getenv("AGENTYARD_TELEGRAM"); strings.HasPrefix(at, "http://127.0.0.1:") {
		return at
	}
	return ""
}
