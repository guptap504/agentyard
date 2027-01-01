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
