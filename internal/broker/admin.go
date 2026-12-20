package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Admin makes the agentyard_* changes an orchestrator asks for, the way
// the app makes them (the CLI's backend): mesh.yaml edits, and starts and
// stops through the daemon, which sends another machine's to it. The
// broker decides who may ask for what; Admin only does it.
type Admin interface {
	Start(ctx context.Context, agent string) (string, error)
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	// AddProject adds a project and returns its address.
	AddProject(ctx context.Context, p wire.AddProjectParams) (string, error)
	RemoveProject(ctx context.Context, agent string, purge bool) error
	Settings(ctx context.Context, agent string) (json.RawMessage, error)
	// SetSettings changes the named keys of Settings's result.
	SetSettings(ctx context.Context, agent string, changes map[string]json.RawMessage) error
	Link(from, to string, oneWay bool) error
	Unlink(from, to string, oneWay bool) error
}

// AdminRequest is an agentyard_* call held for the user's approval: it
// runs, as its orchestrator asked, once they approve its task.
type AdminRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// isAdmin reports whether method is one of the agentyard_* tools.
func isAdmin(method string) bool { return slices.Contains(wire.AdminMethods, method) }

// adminCall is an agentyard_* tool call from caller.
func (b *Broker) adminCall(ctx context.Context, caller, method string, params json.RawMessage) (any, error) {
	b.mu.Lock()
	a := b.agents[caller]
	orch := a != nil && a.spec != nil && a.spec.Kind == spec.KindOrchestrator
	b.mu.Unlock()
	if !orch {
		return nil, toolErr("%s is only for orchestrators: you can send tasks to your peers with a2a_send_task", method)
	}
	if b.cfg.Admin == nil && method != wire.MethodStatus && method != wire.MethodPause && method != wire.MethodResume {
		return nil, toolErr("this agentyard can't make changes for an orchestrator (run by a test, or an older build)")
	}
	return b.execAdmin(ctx, caller, method, params, nil)
}

// execAdmin checks and runs one agentyard_* call. held is the approved
// task it comes from, or nil for a call as it's made: then anything the
// user must approve is held as a task instead.
func (b *Broker) execAdmin(ctx context.Context, caller, method string, raw json.RawMessage, held *Task) (any, error) {
	decode := func(v any) error {
		if len(raw) == 0 || string(raw) == "null" {
			return nil
		}
		if err := json.Unmarshal(raw, v); err != nil {
			return toolErr("invalid arguments: %v", err)
		}
		return nil
	}
	ask := func(what, why, reason string) (any, error) {
		if held != nil {
			return nil, nil // approved: go on
		}
		return b.holdAdmin(caller, method, raw, what, why, reason), nil
	}
	switch method {
	case wire.MethodStatus:
		return b.adminStatus(caller), nil

	case wire.MethodStart, wire.MethodStop, wire.MethodRestart:
		var p wire.AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.mayManage(caller, p.Agent); err != nil {
			return nil, err
		}
		verb := strings.TrimPrefix(method, "agentyard_")
		if method == wire.MethodRestart {
			if newVM := b.restartReplacesVM(p.Agent); newVM != "" {
				if r, err := ask("restart "+p.Agent+", which replaces its VM ("+newVM+")", "a restart that replaces a VM", p.Reason); r != nil || err != nil {
					return r, err
				}
			}
		}
		var did string
		var err error
		switch method {
		case wire.MethodStart:
			did, err = b.cfg.Admin.Start(ctx, p.Agent)
			if err == nil {
				did = p.Agent + ": " + or(did, "starting")
			}
		case wire.MethodStop:
			err, did = b.cfg.Admin.Stop(ctx, p.Agent), "stopped "+p.Agent
		default:
			err, did = b.cfg.Admin.Restart(ctx, p.Agent), "restarting "+p.Agent+" (its harness starts again with --continue)"
		}
		return b.adminDone(caller, verb, p.Agent, p.Reason, did, err, held)

	case wire.MethodAddProject:
		var p wire.AddProjectParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.addableFolder(p.Host, p.Path); err != nil {
			return nil, err
		}
		if p.Isolation == spec.IsolationNone {
			target := or(p.Name, filepath.Base(p.Path))
			if r, err := ask("add project "+target+" at "+p.Path+on(p.Host)+" with no isolation: its agent runs as you, with your files", "an agent with no isolation", p.Reason); r != nil || err != nil {
				return r, err
			}
		}
		addr, err := b.cfg.Admin.AddProject(ctx, p)
		did := "added " + addr + on(p.Host) + ": it starts with its first task, or agentyard_start"
		if err == nil && (p.Coordinate == nil || *p.Coordinate) {
			if lerr := b.cfg.Admin.Link(caller, addr, true); lerr != nil {
				did += "; but it isn't one of your projects yet: " + lerr.Error()
			} else {
				did += "; it's one of your projects now"
			}
		}
		return b.adminDone(caller, "add_project", or(addr, p.Path), p.Reason, did, err, held)

	case wire.MethodRemoveProject:
		var p wire.RemoveProjectParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.notSelf(caller, p.Agent, "remove"); err != nil {
			return nil, err
		}
		did := "removed " + p.Agent + " from the mesh (its VM and history are kept; add it again any time)"
		if p.Purge {
			if r, err := ask("remove project "+p.Agent+" and delete its VM, logins and history (purge)", "deleting an agent's VM, logins and history", p.Reason); r != nil || err != nil {
				return r, err
			}
			did = "removed " + p.Agent + " and deleted its VM, logins and history"
		}
		return b.adminDone(caller, "remove_project", p.Agent, p.Reason, did, b.cfg.Admin.RemoveProject(ctx, p.Agent, p.Purge), held)

	case wire.MethodGetSettings:
		var p wire.AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		s, err := b.cfg.Admin.Settings(ctx, p.Agent)
		if err != nil {
			return nil, toolErr("%v", err)
		}
		return s, nil

	case wire.MethodSetSettings:
		var p wire.SetSettingsParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.notSelf(caller, p.Agent, "change the settings of"); err != nil {
			return nil, err
		}
		if len(p.Settings) == 0 {
			return nil, toolErr("settings is empty: name the keys of agentyard_get_settings's result to change, with their new values")
		}
		var keys []string
		for k := range p.Settings {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if iso, ok := p.Settings["isolation"]; ok {
			var v string
			if json.Unmarshal(iso, &v) == nil && v == spec.IsolationNone {
				if r, err := ask("change "+p.Agent+"'s isolation to none: its agent runs as you, with your files", "an agent with no isolation", p.Reason); r != nil || err != nil {
					return r, err
				}
			}
		}
		err := b.cfg.Admin.SetSettings(ctx, p.Agent, p.Settings)
		did := "changed " + p.Agent + "'s " + strings.Join(keys, ", ") + ": a running agent uses them from its next restart (agentyard_status says whether it needs one)"
		return b.adminDone(caller, "set_settings", p.Agent, p.Reason, did, err, held)

	case wire.MethodLink, wire.MethodUnlink:
		var p wire.LinkParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if p.From == "" || p.To == "" {
			return nil, toolErr("name both agents: from and to")
		}
		var err error
		did := ""
		if method == wire.MethodLink {
			err = b.cfg.Admin.Link(p.From, p.To, p.OneWay)
			did = linkWords(p, "may now send tasks to")
		} else {
			err = b.cfg.Admin.Unlink(p.From, p.To, p.OneWay)
			did = linkWords(p, "may no longer send tasks to")
		}
		return b.adminDone(caller, strings.TrimPrefix(method, "agentyard_"), p.From+" → "+p.To, p.Reason, did, err, held)

	case wire.MethodPause, wire.MethodResume:
		var p wire.PauseParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		var ids []string
		var err error
		what := "all delivery on this machine"
		if p.Trace != "" {
			what = "trace " + p.Trace
		}
		if method == wire.MethodPause {
			ids, err = b.Pause(p.Trace)
			what = "paused " + what + ": new tasks wait until it's resumed"
		} else {
			ids, err = b.Resume(p.Trace)
			what = "resumed " + what
		}
		if len(ids) > 0 {
			what += fmt.Sprintf(" (%d tasks: %s)", len(ids), strings.Join(ids, ", "))
		}
		return b.adminDone(caller, strings.TrimPrefix(method, "agentyard_"), or(p.Trace, "all"), p.Reason, what, err, held)
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

func on(host string) string {
	if host == "" {
		return ""
	}
	return " on " + host
}

func linkWords(p wire.LinkParams, verb string) string {
	s := p.From + " " + verb + " " + p.To
	if !p.OneWay {
		s += ", and " + p.To + " " + verb + " " + p.From + " (an orchestrator's link goes one way only)"
	}
	return s
}

// adminDone audits and reports a change an orchestrator made: in the
// audit log and Activity, with its reason, under the orchestrator's name.
func (b *Broker) adminDone(caller, action, target, reason, did string, err error, held *Task) (any, error) {
	detail := map[string]any{"action": action, "target": target, "reason": reason}
	if held != nil {
		detail["approved_task"] = held.ID
	}
	b.mu.Lock()
	if err != nil {
		detail["error"] = err.Error()
		b.audit(audit.Entry{Kind: "orchestrator_refused", Agent: caller, Detail: detail})
	} else {
		detail["did"] = did
		b.audit(audit.Entry{Kind: "orchestrator_action", Agent: caller, Detail: detail})
	}
	b.mu.Unlock()
	if err != nil {
		return nil, toolErr("%s %s: %v", strings.ReplaceAll(action, "_", " "), target, err)
	}
	msg := did
	if reason != "" {
		msg += " (" + oneLine(reason, 160) + ")"
	}
	b.note(caller, progress.OpState, progress.StepState, msg, map[string]any{"change": "orchestrator_action", "action": action, "target": target})
	return wire.AdminResult{OK: true, Did: did}, nil
}

// mayManage checks that caller coordinates target and isn't target.
func (b *Broker) mayManage(caller, target string) error {
	if target == "" {
		return toolErr("name the agent")
	}
	if err := b.notSelf(caller, target, "start, stop or restart"); err != nil {
		return err
	}
	mine := b.mesh().PeersOf(caller)
	if !slices.Contains(mine, target) {
		return toolErr("%q isn't one of your projects%s, so you can't start, stop or restart it. Yours: %s. To make it one, agentyard_link from %s to it.", target, bareHint(target, mine), listOr(mine, "none"), caller)
	}
	return nil
}

func (b *Broker) notSelf(caller, target, verb string) error {
	if target == caller {
		return toolErr("you can't %s yourself: only the user can", verb)
	}
	return nil
}

// restartReplacesVM is why restarting agent replaces its VM, or "".
func (b *Broker) restartReplacesVM(agent string) string {
	live, _ := b.Live(context.Background())
	return live[agent].NewVM
}

// addableFolder refuses folders an orchestrator mustn't make a project
// of: a project's folder is mounted read-write into its agent's sandbox,
// so the home folder, a folder above it, and the hidden and Library
// folders in it (ssh keys, logins, app data) are left to the user.
func (b *Broker) addableFolder(host, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return toolErr("path is empty: give the project's folder")
	}
	refuse := func(why string) error {
		return toolErr("%s %s: a project's folder is shared with its agent, so only the user may add it", path, why)
	}
	var rel string // under the home folder, or "" when it isn't
	sep := string(filepath.Separator)
	switch {
	case host != "": // another machine's: judge the path by its rules (Unix or Windows)
		p := path
		if config.IsWindowsPath(p) || strings.HasPrefix(p, `~\`) {
			p = strings.ReplaceAll(p, `\`, "/")
		}
		if p == "~" || p == "~/" || p == "/" {
			return refuse("is a home folder or above it")
		}
		if !strings.HasPrefix(p, "~/") {
			if config.IsWindowsPath(path) {
				p = p[2:] // the drive
			} else if !strings.HasPrefix(p, "/") {
				return toolErr("give an absolute path, or one starting with ~/")
			}
			if strings.Count(pathpkg.Clean(p), "/") < 3 { // /home/you, C:\Users\you and above
				return refuse("is a home folder or above it")
			}
			return nil
		}
		rel, sep = pathpkg.Clean(strings.TrimPrefix(p, "~/")), "/"
	default:
		home := b.cfg.UserHome
		if home == "" {
			return nil
		}
		p, err := config.ExpandPath(path, home)
		if err != nil {
			return nil // not a path add takes: it says why
		}
		if p == home || filepath.Dir(p) == p || strings.HasPrefix(home, strings.TrimSuffix(p, sep)+sep) {
			return refuse("is your home folder or above it")
		}
		r, err := filepath.Rel(home, p)
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+sep) {
			return nil // outside the home folder
		}
		rel = r
	}
	first, _, _ := strings.Cut(rel, sep)
	if strings.HasPrefix(first, ".") || first == "Library" || first == "AppData" {
		return refuse("is in ~/" + first + ", which holds logins, keys and app data,")
	}
	return nil
}

// holdAdmin makes a task for the user to approve: the call as asked, run
// when they approve it. Its result goes to caller as a reply.
func (b *Broker) holdAdmin(caller, method string, raw json.RawMessage, what, why, reason string) any {
	b.mu.Lock()
	b.nTrace++
	trace := fmt.Sprintf("tr-%d", b.nTrace)
	if from := b.agents[caller]; from != nil {
		if parent := b.tasks[from.current]; parent != nil && parent.open() {
			trace = parent.Trace
		}
	}
	b.nTask++
	now := b.clk.Now()
	msg := "Approve: " + what + "."
	if reason != "" {
		msg += "\n\nWhy, says " + caller + ": " + reason
	}
	msg += "\n\nIt waits for you because it's " + why + "."
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: caller, To: UserSender, Message: msg,
		Trace: trace, Hop: 1, Status: wire.TaskAwaitingApproval, Created: now, Updated: now,
		done: make(chan struct{}), nudge: make(chan struct{}, 1),
		Admin: &AdminRequest{Method: method, Params: raw},
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	b.audit(audit.Entry{Kind: "task_created", Agent: caller, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": UserSender, "via": "agentyard", "method": method, "bytes": len(msg),
	}})
	b.taskEvent(caller, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s: %s asks you to approve: %s (agentyard approve %s, or agentyard deny %s)", t.ID, caller, what, t.ID, t.ID), map[string]any{"reason": "orchestrator"}, 0)
	b.persistLocked()
	b.mu.Unlock()
	b.publish()
	return wire.AdminResult{
		TaskID: t.ID, Status: wire.TaskAwaitingApproval,
		Note: fmt.Sprintf("Not done yet: %s waits for the user to approve it in agentyard, as task %s. If they do, it runs and the result is typed into your pane as [a2a reply · from %s · task %s]; if they deny it, you're told the same way. Don't poll, and don't ask again.", what, t.ID, UserSender, t.ID),
	}
}

// approveAdmin runs an approved agentyard_* request. Callers hold mu; it
// runs on its own and closes the task with what it did.
func (b *Broker) approveAdmin(t *Task) {
	t.Status, t.approved, t.Updated = wire.TaskWorking, true, b.clk.Now()
	b.audit(audit.Entry{Kind: "approved", Agent: t.From, Task: t.ID, Trace: t.Trace})
	b.taskEvent(t.From, t, progress.StepTaskApproval, progress.OK, fmt.Sprintf("%s from %s: approved by you; agentyard does it now", t.ID, t.From), map[string]any{"approved": true}, 0)
	b.persistLocked()
	go func() {
		res, err := b.execAdmin(b.ctx, t.From, t.Admin.Method, t.Admin.Params, t)
		b.mu.Lock()
		defer func() { b.persistLocked(); b.mu.Unlock(); b.publish() }()
		if !t.open() {
			return
		}
		if err != nil {
			why := err.Error()
			if we, ok := errors.AsType[*wire.Error](err); ok {
				why = we.Message
			}
			b.failTask(t, why)
			return
		}
		did := "done"
		if r, ok := res.(wire.AdminResult); ok && r.Did != "" {
			did = r.Did
		}
		t.Status, t.Summary, t.Updated = wire.TaskCompleted, "Approved by the user, and done: "+did+".", b.clk.Now()
		b.audit(audit.Entry{Kind: "replied", Agent: UserSender, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"via": "agentyard"}})
		b.taskEvent(t.From, t, progress.StepTaskReplied, progress.OK, t.ID+": "+did, nil, 0)
		t.closeWaiters()
		b.queueReply(t)
	}()
}

// adminEntry is one agent in agentyard_status.
type adminEntry struct {
	registry.Card
	// Yours: the caller coordinates it, so it may start, stop and restart it.
	Yours     bool     `json:"yours"`
	MaySendTo []string `json:"may_send_to"`
}

// adminStatus is agentyard_status: every agent, which are the caller's,
// who may send tasks to whom, and whether delivery is paused.
func (b *Broker) adminStatus(caller string) any {
	live, _ := b.Live(context.Background())
	all, traces := b.PauseState()
	b.mu.Lock()
	m := b.mesh()
	cards := registry.Build(b.allSpecs(), live, m.Home)
	mine := m.PeersOf(caller)
	b.mu.Unlock()
	out := struct {
		You          string       `json:"you"`
		Yours        []string     `json:"yours"`
		Agents       []adminEntry `json:"agents"`
		PausedAll    bool         `json:"delivery_paused"`
		PausedTraces []string     `json:"paused_traces,omitempty"`
		Note         string       `json:"note"`
	}{You: caller, Yours: mine, PausedAll: all, PausedTraces: traces,
		Note: "yours: the projects you may start, stop and restart. stale: running on older settings, applied by a restart; new_vm says when that restart replaces its VM (the user must approve it)."}
	for _, c := range cards {
		if c.Kind == spec.KindWorker {
			continue
		}
		out.Agents = append(out.Agents, adminEntry{Card: c, Yours: slices.Contains(mine, c.Address), MaySendTo: m.PeersOf(c.Address)})
	}
	return out
}
