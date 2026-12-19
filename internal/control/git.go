package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/wire"
)

// The .git watch (agentyard git review|accept, status's git_guard).
const (
	MethodGitReview = "git_review" // AgentParams → gitguard.Review (a GitGuard daemon only)
	MethodGitAccept = "git_accept" // AgentParams → gitguard.Review
)

// GitGuard is a daemon that watches its projects' .git (broker/gitguard.go).
type GitGuard interface {
	GitWarnings() []gitguard.Warning
	GitReview(agent string) (gitguard.Review, error)
	GitAccept(agent string) (gitguard.Review, error)
}

// handleGit answers MethodGitReview and MethodGitAccept.
func handleGit(d Daemon, m *wire.Message) (any, error) {
	g, ok := d.(GitGuard)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", m.Method)
	}
	var p AgentParams
	if err := m.DecodeParams(&p); err != nil {
		return nil, err
	}
	if m.Method == MethodGitReview {
		return g.GitReview(p.Agent)
	}
	return g.GitAccept(p.Agent)
}

// GitReview shows a project's .git changes since the accepted snapshot.
func (c *Client) GitReview(ctx context.Context, agent string) (gitguard.Review, error) {
	var r gitguard.Review
	err := c.call(ctx, MethodGitReview, AgentParams{Agent: agent}, &r)
	return r, err
}

// GitAccept takes the project's .git, as review last showed it, as the
// accepted snapshot.
func (c *Client) GitAccept(ctx context.Context, agent string) (gitguard.Review, error) {
	var r gitguard.Review
	err := c.call(ctx, MethodGitAccept, AgentParams{Agent: agent}, &r)
	return r, err
}
