package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/guptap504/agentyard/internal/chat"
	"github.com/guptap504/agentyard/internal/control"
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
	s := chat.Start(ctx, chat.Config{Set: d.Broker.Connectors(), Agents: d, Computer: strings.TrimSuffix(name, ".local"), Log: d.log, Telegram: fakeTelegram(d.o.Getenv)})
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
