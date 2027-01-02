package daemon

// The app's git pane (control.MethodGit*): this daemon runs git in a
// local project's folder through internal/vcs (never git in the agent's
// sandbox); a project on a linked host has its folder there, and that
// host's daemon runs it for us over the link. Reads are always answered.
// A write waits for the agent: it's refused while the agent is in a turn
// (or starting, blocked, waiting on background tasks), since the agent's
// own git could be writing the same repo; git's lock covers the rest.
// They're the user's calls: the control socket's, and the link's from the
// host that dials in. No agent-facing API has them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/vcs"
)

var _ control.Gitter = (*Daemon)(nil)

// gitHost is where p's project is, as fileHost says.
func (d *Daemon) gitHost(p control.GitParams) (host, name string, err error) {
	return d.fileHost(control.FileParams{Host: p.Host, Agent: p.Agent})
}

// gitRemote asks host's daemon, for name there.
func (d *Daemon) gitRemote(ctx context.Context, host, method string, params, result any) error {
	err := d.control(ctx, host, method, params, result)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return fmt.Errorf("%s's agentyard is older than this one, so its git can't be used here: update it in Machines", host)
	}
	return err
}

// errLookOnly is why nothing is written in another branch or worktree.
var errLookOnly = errors.New("that's only to look at: changes are made in the project's folder alone")

// tree is a local project's folder, or what's looked at in its place.
func (d *Daemon) tree(ctx context.Context, agent, look string) (vcs.Tree, error) {
	folder, err := d.projectFolder(agent)
	if err != nil {
		return nil, err
	}
	return vcs.Look(ctx, folder, look, d.mountOf(agent))
}

// mountOf is where agent's sandbox has its folder, "" if it has no sandbox.
func (d *Daemon) mountOf(agent string) string {
	if s, err := d.specOf(agent); err == nil && s.Isolation != spec.IsolationNone {
		return s.Workdir()
	}
	return ""
}

// repoOf is a local project's folder's repo.
func (d *Daemon) repoOf(agent string) (*vcs.Repo, error) {
	folder, err := d.projectFolder(agent)
	if err != nil {
		return nil, err
	}
	return vcs.Open(folder)
}

// gitWritable says whether the pane may write to agent's repo now: the
// agent isn't running, or it's idle (or its last turn failed).
func (d *Daemon) gitWritable(ctx context.Context, agent string) (bool, string) {
	live, _ := d.Broker.Live(ctx)
	l, ok := live[agent]
	if !ok {
		return true, ""
	}
	switch l.State {
	case state.Stopped, state.Building, state.Idle, state.Error:
		return true, ""
	case state.Waiting:
		return false, agent + " has background tasks running, which may use git: changes here wait until it's idle"
	}
	return false, fmt.Sprintf("%s is %s, and may be using git: changes here wait until it's idle", agent, l.State)
}

func (d *Daemon) GitStatus(ctx context.Context, p control.GitStatusParams) (control.GitStatus, error) {
	host, name, err := d.gitHost(p.GitParams)
	if err != nil {
		return control.GitStatus{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.GitStatus
		err := d.gitRemote(ctx, host, control.MethodGitStatus, p, &r)
		return r, err
	}
	if p.Places {
		return d.places(ctx, name)
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.GitStatus{}, err
	}
	st, err := t.Status(ctx)
	if err != nil {
		return control.GitStatus{}, err
	}
	out := control.GitStatus{Status: st}
	if p.Look == "" {
		out.Writable, out.Why = d.gitWritable(ctx, name)
	}
	return out, nil
}

// places is what there is to look at in name's repo.
func (d *Daemon) places(ctx context.Context, name string) (out control.GitStatus, err error) {
	r, err := d.repoOf(name)
	if err != nil {
		return out, err
	}
	out.Places, out.MorePlaces, err = r.Places(ctx, d.mountOf(name))
	return out, err
}

func (d *Daemon) GitDiff(ctx context.Context, p control.GitDiffParams) (control.GitDiff, error) {
	host, name, err := d.gitHost(p.GitParams)
	if err != nil {
		return control.GitDiff{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.GitDiff
		err := d.gitRemote(ctx, host, control.MethodGitDiff, p, &r)
		return r, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.GitDiff{}, err
	}
	return t.Change(ctx, p.Path, p.Orig, p.Staged, p.Since)
}

func (d *Daemon) GitDo(ctx context.Context, p control.GitDoParams) (control.GitStatus, error) {
	if p.Look != "" {
		return control.GitStatus{}, errLookOnly
	}
	host, name, err := d.gitHost(p.GitParams)
	if err != nil {
		return control.GitStatus{}, err
	}
	if host != "" {
		var r control.GitStatus
		q := p
		q.GitParams = control.GitParams{Agent: name}
		err := d.gitRemote(ctx, host, control.MethodGitDo, q, &r)
		return r, err
	}
	r, err := d.repoOf(name)
	if err != nil {
		return control.GitStatus{}, err
	}
	r.Seen = p.Seen
	r.May = func(ctx context.Context) error {
		if ok, why := d.gitWritable(ctx, name); !ok {
			return errors.New(why)
		}
		return nil
	}
	if err := r.May(ctx); err != nil {
		return control.GitStatus{}, err
	}
	switch p.Op {
	case control.GitStage:
		err = r.Stage(ctx, p.Paths)
	case control.GitUnstage:
		err = r.Unstage(ctx, p.Paths)
	case control.GitDiscard:
		err = r.Discard(ctx, p.Paths)
	case control.GitCommit:
		err = r.Commit(ctx, p.Message, p.Amend)
	case control.GitSwitch:
		err = r.Switch(ctx, p.Branch, p.Create)
	case control.GitFetch:
		err = r.Fetch(ctx)
	case control.GitPull:
		err = r.Pull(ctx)
	case control.GitPush:
		err = r.Push(ctx)
	case control.GitUnlock:
		err = r.Unlock(ctx)
	default:
		return control.GitStatus{}, fmt.Errorf("unknown git op %q", p.Op)
	}
	detail := []any{"agent", name, "op", p.Op}
	if len(p.Paths) > 0 {
		detail = append(detail, "files", len(p.Paths))
	}
	if p.Branch != "" {
		detail = append(detail, "branch", p.Branch)
	}
	if err != nil {
		d.log.Info("git: "+p.Op+" in "+name+" failed: "+err.Error(), detail...)
		return control.GitStatus{}, err
	}
	d.log.Info("git: the user ran "+p.Op+" in "+name, detail...)
	return d.GitStatus(ctx, control.GitStatusParams{Agent: name})
}

// gitFromLink is the dialing host's app at one of our projects' repos.
// It names an agent of this host, never another hop.
func (d *Daemon) gitFromLink(ctx context.Context, host, method string, raw json.RawMessage) (any, error) {
	var p control.GitDoParams // GitParams, a diff's (Path, Orig), or a write
	var diff control.GitDiffParams
	var status control.GitStatusParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Host != "" || strings.Contains(p.Agent, "@") {
		return nil, errors.New("git from another host names a project of this one")
	}
	switch method {
	case control.MethodGitStatus:
		if err := json.Unmarshal(raw, &status); err != nil {
			return nil, err
		}
		return d.GitStatus(ctx, status)
	case control.MethodGitDiff:
		if err := json.Unmarshal(raw, &diff); err != nil {
			return nil, err
		}
		return d.GitDiff(ctx, diff)
	}
	d.log.Info("links: "+host+" runs git "+p.Op+" in "+p.Agent, "host", host)
	return d.GitDo(ctx, p)
}
