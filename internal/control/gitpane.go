package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/vcs"
)

// The app's git pane: a project folder's repo, read and written with the
// git on the machine the folder is on (internal/vcs), by its daemon here
// or, for a project on a linked host, there over the link. Reads are
// always answered; a write only while the project's agent is idle (or
// not running), with git's own lock against anything else using the repo.
// These are the user's calls on the control socket only: no agent's MCP
// tools or guest API reach them.
const (
	MethodGitStatus = "git_status" // GitStatusParams → GitStatus (a Gitter daemon only)
	MethodGitDiff   = "git_diff"   // GitDiffParams → GitDiff
	MethodGitDo     = "git_do"     // GitDoParams → GitStatus, after the change
)

// GitParams names a project, as FileParams does.
type GitParams struct {
	Host  string `json:"host,omitempty"`
	Agent string `json:"agent"`
	Look  string `json:"look,omitempty"` // as FileParams has it: to read only
}

// GitStatusParams asks for the repo, or with Places for what there is to look
// at alone (GitStatus.Places).
type GitStatusParams struct {
	GitParams
	Places bool `json:"places,omitempty"`
}

// GitDiffParams asks for one file's change: staged (HEAD to the index)
// or not (the index to the file). Orig is a staged rename's old path.
type GitDiffParams struct {
	GitParams
	Path   string `json:"path"`
	Orig   string `json:"orig,omitempty"`
	Staged bool   `json:"staged,omitempty"`
	Since  bool   `json:"since,omitempty"` // what the commits since vcs.Status.Base changed (with Look)
}

// The pane's writes (GitDoParams.Op).
const (
	GitStage   = "stage"   // Paths
	GitUnstage = "unstage" // Paths
	GitDiscard = "discard" // Paths: unstaged changes go; untracked files are deleted
	GitCommit  = "commit"  // Message, Amend
	GitSwitch  = "switch"  // Branch, Create
	GitFetch   = "fetch"
	GitPull    = "pull"
	GitPush    = "push"
	GitUnlock  = "unlock" // remove a stale index.lock
)

// GitDoParams is one write.
type GitDoParams struct {
	GitParams
	Op      string   `json:"op"`
	Paths   []string `json:"paths,omitempty"`
	Message string   `json:"message,omitempty"`
	Amend   bool     `json:"amend,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Create  bool     `json:"create,omitempty"`
	// Seen is what the user saw as they asked: the write is refused when
	// the repo is another by now. An older daemon ignores it.
	Seen *vcs.Seen `json:"seen,omitempty"`
}

// GitStatus is the repo, and whether the pane may write to it now (Why,
// when it may not: the agent is working, say).
type GitStatus struct {
	vcs.Status
	Writable bool   `json:"writable"`
	Why      string `json:"why,omitempty"`
	// Places are what there is to look at, if that was asked; nil from a
	// daemon that's older, which would answer a Look with the folder.
	Places     []vcs.Place `json:"places,omitzero"`
	MorePlaces bool        `json:"more_places,omitempty"`
}

// GitDiff is one file's change.
type GitDiff = vcs.Diff

// Gitter is a daemon with the git pane's calls.
type Gitter interface {
	GitStatus(ctx context.Context, p GitStatusParams) (GitStatus, error)
	GitDiff(ctx context.Context, p GitDiffParams) (GitDiff, error)
	GitDo(ctx context.Context, p GitDoParams) (GitStatus, error)
}

// GitStatus asks the daemon for a project's repo.
func (c *Client) GitStatus(ctx context.Context, p GitStatusParams) (GitStatus, error) {
	var r GitStatus
	err := c.call(ctx, MethodGitStatus, p, &r)
	return r, err
}

// GitDiff asks the daemon for one file's change.
func (c *Client) GitDiff(ctx context.Context, p GitDiffParams) (GitDiff, error) {
	var r GitDiff
	err := c.call(ctx, MethodGitDiff, p, &r)
	return r, err
}

// GitDo asks the daemon for one write.
func (c *Client) GitDo(ctx context.Context, p GitDoParams) (GitStatus, error) {
	var r GitStatus
	err := c.call(ctx, MethodGitDo, p, &r)
	return r, err
}

func handleGitPane(ctx context.Context, d any, method string, decode func(any) error) (any, error) {
	g, ok := d.(Gitter)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", method)
	}
	switch method {
	case MethodGitStatus:
		var p GitStatusParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return g.GitStatus(ctx, p)
	case MethodGitDiff:
		var p GitDiffParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return g.GitDiff(ctx, p)
	}
	var p GitDoParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return g.GitDo(ctx, p)
}
