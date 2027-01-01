package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's screen and the prompt on it, for the user who answers it from
// elsewhere than its window (a Prompter daemon only). They're the user's, and
// the link's from the host that dials in: no agent has a call for them.
const (
	MethodPrompt       = "prompt"        // AgentParams → wire.Prompt
	MethodAnswerPrompt = "answer_prompt" // wire.PromptAnswer → {}
)

// What a machine is asked for the chats of the computer that dials it
// (internal/chat). They go over the link alone.
const (
	MethodHeld      = "held"       // {} → HeldTasks
	MethodDecide    = "decide"     // DecideParams → {}
	MethodInterrupt = "interrupt"  // AgentParams → {}
	MethodChatStand = "chat_stand" // chat.Stand → chat.Stood
)

// HeldTasks are those that wait for the user on a machine. You is what it
// calls the computer that asks, as in web@You.
type HeldTasks struct {
	You   string      `json:"you"`
	Tasks []wire.Task `json:"tasks"`
}

// DecideParams is the user's word on a task that waits: approve, deny, accept
// or defer.
type DecideParams struct {
	TaskID string `json:"task_id"`
	What   string `json:"what"`
}

// Prompter is a daemon that has them.
type Prompter interface {
	Prompt(ctx context.Context, agent string) (wire.Prompt, error)
	AnswerPrompt(ctx context.Context, p wire.PromptAnswer) error
}

func handlePrompt(ctx context.Context, d Daemon, method string, decode func(any) error) (any, error) {
	r, ok := d.(Prompter)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", method)
	}
	if method == MethodPrompt {
		var p AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return r.Prompt(ctx, p.Agent)
	}
	var p wire.PromptAnswer
	if err := decode(&p); err != nil {
		return nil, err
	}
	return struct{}{}, r.AnswerPrompt(ctx, p)
}
