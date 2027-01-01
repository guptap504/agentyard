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
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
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
	// AddAgent adds a project, a scratch agent or an orchestrator, and
	// returns its address.
	AddAgent(ctx context.Context, p wire.AddAgentParams) (string, error)
	// AddSubagent adds one to an agent, and returns its address.
	AddSubagent(ctx context.Context, p wire.AddSubagentParams) (string, error)
	RemoveAgent(ctx context.Context, agent string, purge bool) error
	// Terminals are those agent has open, which its removal closes.
	Terminals(ctx context.Context, agent string) (wire.Terminals, error)
	Settings(ctx context.Context, agent string) (json.RawMessage, error)
	// SetSettings changes the named keys of Settings's result.
	SetSettings(ctx context.Context, agent string, changes map[string]json.RawMessage) error
	// Inspect, Tasks and Activity are how agents do (agentyard_inspect,
	// _tasks and _activity).
	Inspect(ctx context.Context, agent string) (any, error)
	Tasks(ctx context.Context, agents []string, finished bool) (any, error)
	Activity(ctx context.Context, agents []string, limit int) (any, error)
	// Machine is what a machine offers (agentyard_machine), and SetVersion
	// chooses, installs or removes a program's version there.
	Machine(ctx context.Context, p wire.MachineParams) (any, error)
	SetVersion(ctx context.Context, p wire.VersionParams) error
	Link(from, to string, oneWay bool) error
	Unlink(from, to string, oneWay bool) error
	// The tab tools, for an agent on another machine (the broker does a
	// local agent's itself): through the daemon, which asks its host's.
	ReadTab(ctx context.Context, p wire.TabParams) (wire.TabsResult, error)
	OpenTab(ctx context.Context, p wire.TabParams) (wire.Tab, error)
	CloseTab(ctx context.Context, p wire.TabParams) (wire.Tab, error)
}

// selfDelay is how long a stop or restart of the caller itself waits, so
// that its harness gets the tool's result before it goes.
var selfDelay = 2 * time.Second

// AdminRequest is an agentyard_* call held for the user's approval: it
// runs, as its orchestrator asked, once they approve its task.
type AdminRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	// Asks is what the approval showed the user of a repo spec (repohold.go,
	// spec.RepoChange.ID), approved with it. The broker sets it, never the
	// call.
	Asks []string `json:"asks,omitempty"`
}

// isAdmin reports whether method is one of the agentyard_* tools.
func isAdmin(method string) bool {
	return slices.Contains(wire.AdminMethods, method) || method == wire.MethodAddProject || method == wire.MethodRemoveProject
}

// adminCall is an agentyard_* tool call from caller.
func (b *Broker) adminCall(ctx context.Context, caller, method string, params json.RawMessage) (any, error) {
	b.mu.Lock()
	a := b.agents[caller]
	orch := a != nil && a.spec != nil && a.spec.Kind == spec.KindOrchestrator && a.spec.Sub == ""
	b.mu.Unlock()
	var target struct{ Agent string }
	_ = json.Unmarshal(params, &target)
	if !orch {
		own := slices.Contains(wire.MainMethods, method)
		switch {
		case own && config.SubOf(caller) != "":
			return nil, toolErr("%s is for agents that have subagents, and you're one yourself: ask %s", method, config.MainOf(caller))
		case !own && !slices.Contains(wire.SelfMethods, method):
			return nil, toolErr("%s is only for orchestrators: you can send tasks to your peers with a2a_send_task", method)
		case target.Agent != "" && target.Agent != caller && config.MainOf(target.Agent) != caller:
			return nil, toolErr("you may %s only yourself (%s) and your subagents (%s): your peers are theirs to manage, or an orchestrator's", strings.ReplaceAll(strings.TrimPrefix(method, "agentyard_"), "_", " "), caller, listOr(b.subsOf(caller), "none yet"))
		}
	}
	local := isSchedule(method) || method == wire.MethodStatus || method == wire.MethodPause || method == wire.MethodResume
	if tab := method == wire.MethodReadTab || method == wire.MethodOpenTab || method == wire.MethodCloseTab; tab {
		b.mu.Lock()
		local = b.agents[or(target.Agent, caller)] != nil
		b.mu.Unlock()
	}
	if b.cfg.Admin == nil && !local {
		return nil, toolErr("this agentyard can't make that change (run by a test, or an older build)")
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
		return b.holdAdmin(caller, method, raw, what, why, reason, nil), nil
	}
	if isSchedule(method) {
		return b.scheduleCall(ctx, caller, method, decode, ask, held)
	}
	switch method {
	case wire.MethodConnectorUse:
		if held == nil {
			return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
		}
		return b.useApproved(ctx, caller, raw)

	case methodApproveRepo:
		var p wire.AgentParams
		if err := decode(&p); err != nil || held == nil {
			return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
		}
		return b.approveRepo(p.Agent, held)

	case wire.MethodStatus:
		return b.adminStatus(caller), nil

	case wire.MethodInspect, wire.MethodTasks, wire.MethodActivity:
		var p wire.WatchParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		// Its own agents and itself: what others do and are sent is theirs.
		agents := append(b.subsOf(caller), caller)
		if b.isOrchestrator(caller) {
			agents = append(b.mesh().PeersOf(caller), caller)
		}
		if p.Agent != "" || method == wire.MethodInspect {
			if err := b.mayManage(caller, p.Agent); err != nil {
				return nil, err
			}
			agents = []string{p.Agent}
		}
		var out any
		var err error
		switch method {
		case wire.MethodInspect:
			out, err = b.cfg.Admin.Inspect(ctx, p.Agent)
		case wire.MethodTasks:
			out, err = b.cfg.Admin.Tasks(ctx, agents, p.Finished)
		default:
			out, err = b.cfg.Admin.Activity(ctx, agents, p.Limit)
		}
		if err != nil {
			return nil, toolErr("%v", err)
		}
		return out, nil

	case wire.MethodStart, wire.MethodStop, wire.MethodRestart:
		var p wire.AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if p.Agent == "" && !b.isOrchestrator(caller) {
			p.Agent = caller // an agent's own tools name no agent
		}
		if err := b.mayManage(caller, p.Agent); err != nil {
			return nil, err
		}
		verb := strings.TrimPrefix(method, "agentyard_")
		if p.Agent == caller && method == wire.MethodStart {
			return nil, toolErr("you're running already")
		}
		if method == wire.MethodRestart {
			if newVM := b.restartReplacesVM(p.Agent); newVM != "" && held == nil {
				what := "restart " + p.Agent + ", which replaces its VM (" + newVM + ")"
				// An agent's restart leaves out what its repo spec asks for
				// that isn't approved: this approval approves that too.
				var asks []spec.RepoChange
				if r, err := b.RepoReview(p.Agent); err == nil && r.TooMuch == "" && !r.Refused {
					asks = r.Asks()
				}
				if len(asks) > 0 {
					what += ", and lets in what its repo spec now asks for"
				}
				return b.holdAdmin(caller, method, raw, what, "a restart that replaces a VM", p.Reason, asks), nil
			}
			if held != nil && len(held.Admin.Asks) > 0 {
				_, _ = b.AnswerRepo(p.Agent, true, held.Admin.Asks) // a file that changed since is asked about at the start
			}
		}
		if p.Agent == caller {
			return b.selfLifecycle(caller, method, p.Reason, held)
		}
		var did string
		var err error
		switch method {
		case wire.MethodStart:
			err = b.AsAgent(p.Agent, func() (err error) { did, err = b.cfg.Admin.Start(ctx, p.Agent); return err })
			if err == nil {
				did = p.Agent + ": " + or(did, "starting")
			}
		case wire.MethodStop:
			err, did = b.cfg.Admin.Stop(ctx, p.Agent), "stopped "+p.Agent
		default:
			err = b.AsAgent(p.Agent, func() error { return b.cfg.Admin.Restart(ctx, p.Agent) })
			did = "restarting " + p.Agent + " (its harness starts again, continuing its conversation)"
		}
		return b.adminDone(caller, verb, p.Agent, p.Reason, did, err, held)

	case wire.MethodAddAgent, wire.MethodAddProject:
		var p wire.AddAgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := p.Check(); err != nil {
			return nil, toolErr("%v", err)
		}
		if p.Kind == wire.AddProject {
			if err := b.addableFolder(p.Host, p.Path); err != nil {
				return nil, err
			}
		}
		if held == nil {
			what, why, asks := b.addWords(caller, p)
			return b.holdAdmin(caller, method, raw, what, why, p.Reason, asks), nil
		}
		addr, err := b.cfg.Admin.AddAgent(ctx, p)
		if err == nil && p.Kind == wire.AddProject {
			b.preApprove(addr, held.Admin.Asks)
		}
		did := "added " + addr + on(p.Host) + ": it starts with its first task, or agentyard_start"
		if p.Kind != wire.AddProject {
			did = "added " + p.What() + ", " + addr + ": it's starting"
		}
		if err == nil && p.Mine() {
			if lerr := b.cfg.Admin.Link(caller, addr, true); lerr != nil {
				did += "; but it isn't one of yours yet: " + lerr.Error()
			} else {
				did += "; it's one of yours now"
			}
		}
		return b.adminDone(caller, "add_agent", or(addr, or(p.Name, p.Path)), p.Reason, did, err, held)

	case wire.MethodAddSubagent:
		var p wire.AddSubagentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		p.Agent = or(p.Agent, caller)
		if config.SubOf(p.Agent) != "" {
			return nil, toolErr("a subagent has none of its own: ask %s for another", config.MainOf(p.Agent))
		}
		if err := b.mayManage(caller, p.Agent); err != nil {
			return nil, err
		}
		if err := config.NewName(p.Name); err != nil {
			return nil, toolErr("%v", err)
		}
		if strings.TrimSpace(p.Description) == "" {
			return nil, toolErr("say what it's for (description): that's how agents know what to send it")
		}
		if p.Harness != "" {
			if _, ok := hn.Get(p.Harness); !ok {
				return nil, toolErr("no coding agent %q: they are %s", p.Harness, strings.Join(hn.Names(), ", "))
			}
		}
		addr := config.SubAddress(p.Agent, p.Name)
		if slices.Contains(b.peersNow(p.Agent), addr) {
			return nil, toolErr("there's a %s already: message it, or choose another name", addr)
		}
		if err := b.canHaveSub(p.Agent, p.Harness); err != nil {
			return nil, err
		}
		// It needs no approval: it works in its agent's folder and sandbox, and
		// reaches what that does.
		addr, err := b.cfg.Admin.AddSubagent(ctx, p)
		if err != nil {
			return b.adminDone(caller, "add_subagent", or(addr, p.Name), p.Reason, "", err, held)
		}
		b.reload()
		did := "added subagent " + addr
		if runs := strings.TrimSpace(p.Harness + " " + p.Model); runs != "" {
			did += " (" + runs + ")"
		}
		if p.Instances > 1 {
			did += fmt.Sprintf(", which works on up to %d tasks at once", p.Instances)
		}
		did += ": it starts with its first message (a2a_send_task, peer " + addr + ")" + b.firstRestart(caller, addr)
		return b.adminDone(caller, "add_subagent", addr, p.Reason, did, nil, held)

	case wire.MethodMachine:
		var p wire.MachineParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if p.Host != "" && !b.isOrchestrator(caller) {
			return nil, toolErr("your subagents run on your machine: leave host out")
		}
		m, err := b.cfg.Admin.Machine(ctx, p)
		if err != nil {
			return nil, toolErr("%v", err)
		}
		return m, nil

	case wire.MethodSetVersion:
		var p wire.VersionParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := p.Check(); err != nil {
			return nil, toolErr("%v", err)
		}
		if r, err := ask(p.What(), "a program that every agent there uses", p.Reason); r != nil || err != nil {
			return r, err
		}
		return b.adminDone(caller, "set_version", p.Program, p.Reason, "done: "+p.What(), b.cfg.Admin.SetVersion(ctx, p), held)

	case wire.MethodRemoveAgent, wire.MethodRemoveProject:
		var p wire.RemoveAgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.notSelf(caller, p.Agent, "remove"); err != nil {
			return nil, err
		}
		kept, gone := "its VM and history are kept", "its VM, logins and history"
		if config.SubOf(p.Agent) != "" {
			kept, gone = "its conversation is kept", "its conversation" // the sandbox is its agent's
		}
		did := "removed " + p.Agent + " from the mesh (" + kept + "; add it again any time)"
		if p.Purge {
			if r, err := ask("remove "+p.Agent+" and delete "+gone+" (purge)", "deleting "+strings.Replace(gone, "its", "an agent's", 1), p.Reason); r != nil || err != nil {
				return r, err
			}
			did = "removed " + p.Agent + " and deleted " + gone
		} else if held == nil {
			// Its removal closes its terminals, and a person's shell is theirs
			// to close (CloseTab).
			if t, err := b.cfg.Admin.Terminals(ctx, p.Agent); err == nil && t.Open > t.ByAgents {
				what := "remove " + p.Agent + ", which closes your " + openTerminals(t.Open-t.ByAgents) + " there"
				if len(t.Programs) > 0 {
					what += " (running " + strings.Join(t.Programs, ", ") + ")"
				}
				return b.holdAdmin(caller, method, raw, what, "closing terminals you opened", p.Reason, nil), nil
			}
		}
		return b.adminDone(caller, "remove_agent", p.Agent, p.Reason, did, b.cfg.Admin.RemoveAgent(ctx, p.Agent, p.Purge), held)

	case wire.MethodGetSettings:
		var p wire.AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := b.mayManage(caller, p.Agent); err != nil {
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
		if err := b.mayManage(caller, p.Agent); err != nil {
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
		if sub := config.SubOf(p.Agent) != ""; held == nil && !sub { // a subagent has no setting that widens it
			// What widens what the agent may reach or do waits for the user:
			// an agent could otherwise ask its orchestrator to widen it.
			var cur map[string]json.RawMessage
			if raw, err := b.cfg.Admin.Settings(ctx, p.Agent); err == nil {
				_ = json.Unmarshal(raw, &cur)
			}
			if wid := widens(cur, p.Settings); len(wid) > 0 {
				why := "a change that widens what an agent may reach or do"
				if slices.ContainsFunc(wid, func(w string) bool { return strings.HasSuffix(w, "→ none (it runs as you, with your files)") }) {
					why = "an agent with no isolation"
				}
				return b.holdAdmin(caller, method, raw, "change "+p.Agent+"'s settings: "+strings.Join(wid, "; "), why, p.Reason, nil), nil
			}
		}
		err := b.cfg.Admin.SetSettings(ctx, p.Agent, p.Settings)
		did := "changed " + p.Agent + "'s " + strings.Join(keys, ", ") + ": a running agent uses them from its next restart (agentyard_status says whether it needs one)"
		if config.SubOf(p.Agent) != "" {
			did = "changed " + p.Agent + "'s " + strings.Join(keys, ", ") + ": it uses them from its next start (agentyard_restart, if it's running)"
		}
		return b.adminDone(caller, "set_settings", p.Agent, p.Reason, did, err, held)

	case wire.MethodLink, wire.MethodUnlink:
		var p wire.LinkParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if p.From == "" || p.To == "" {
			return nil, toolErr("name both agents: from and to")
		}
		if method == wire.MethodLink && held == nil {
			// Between two of the caller's projects it's the caller's to wire;
			// anything else widens who reaches whom beyond what the user gave
			// it (a link from the caller makes the agent one of its own).
			mine := append(b.mesh().PeersOf(caller), caller) // a link from it to one of its own is one already
			if !slices.Contains(mine, p.From) || !slices.Contains(mine, p.To) {
				var what strings.Builder
				what.WriteString("link: " + linkWords(p, "may send tasks to"))
				for _, x := range []string{p.To, p.From} {
					if (x == p.To && p.From == caller) || (x == p.From && p.To == caller && !p.OneWay) {
						what.WriteString("; " + x + " becomes one of " + caller + "'s projects: it may start, stop and restart it, ask to change its settings, and run commands in its tabs")
					}
				}
				return b.holdAdmin(caller, method, raw, what.String(), "a link beyond the projects "+caller+" coordinates", p.Reason, nil), nil
			}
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

	case wire.MethodReadTab, wire.MethodOpenTab, wire.MethodCloseTab:
		var p wire.TabParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		p.Agent = or(p.Agent, caller)
		p.By = caller
		if p.Agent != caller {
			if err := b.mayManage(caller, p.Agent); err != nil {
				return nil, err
			}
		}
		b.mu.Lock()
		local := b.agents[p.Agent] != nil
		b.mu.Unlock()
		switch method {
		case wire.MethodReadTab:
			if local {
				return b.ReadTab(ctx, p)
			}
			return b.cfg.Admin.ReadTab(ctx, p)
		case wire.MethodOpenTab:
			var t wire.Tab
			var err error
			if local {
				t, err = b.OpenTab(ctx, p)
			} else {
				t, err = b.cfg.Admin.OpenTab(ctx, p)
			}
			if err != nil {
				return nil, tabErr(err)
			}
			_, _ = b.adminDone(caller, "open_tab", p.Agent, p.Reason, "opened tab "+t.Label+" in "+p.Agent, nil, held)
			return map[string]any{"ok": true, "tab": t, "note": "It runs where " + p.Agent + "'s other tabs do: in its sandbox, if it has one, and its folder. agentyard_read_tab with tab " + t.ID + " reads its output; agentyard_close_tab closes it."}, nil
		default:
			var t wire.Tab
			var err error
			if local {
				t, err = b.CloseTab(ctx, p)
			} else {
				t, err = b.cfg.Admin.CloseTab(ctx, p)
			}
			if err != nil {
				return nil, tabErr(err)
			}
			return b.adminDone(caller, "close_tab", p.Agent, p.Reason, "closed tab "+t.Label+" in "+p.Agent+", and ended what ran in it", nil, held)
		}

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

// addWords is what the user reads before they approve a new agent: what it
// would be, why it waits for them, and what its folder's repo spec asks
// for. It waits because its folder goes into its sandbox, read-write, or,
// with no folder, because it's one more agent on the user's logins; and
// because the caller may manage it, which widens what the caller reaches.
func (b *Broker) addWords(caller string, p wire.AddAgentParams) (what, why string, asks []spec.RepoChange) {
	mine := ""
	if p.Mine() {
		mine = ", and becomes one of " + caller + "'s projects (it may start, stop and restart it, and run commands in its tabs)"
	}
	switch p.Kind {
	case wire.AddOrchestrator:
		what = "add orchestrator " + p.Name + ", in a sandbox of its own, which may manage "
		if len(p.Coordinates) == 0 {
			return what + "no agent yet", "an agent that can manage others", nil
		}
		return what + strings.Join(p.Coordinates, ", ") + " (start, stop and restart them, and run commands in their tabs)", "an agent that can manage others", nil
	case wire.AddScratch:
		what = "add scratch agent " + p.Name
		if p.Harness != "" {
			what += " (" + p.Harness + ")"
		}
		return what + ": it has no folder, works in a sandbox of its own" + mine, "a new agent, which uses your login", nil
	}
	what = "add project " + or(p.Name, filepath.Base(p.Path)) + " at " + p.Path + on(p.Host) + ": its agent gets that folder, read-write" + mine
	why = "a new folder for an agent"
	if p.Isolation == spec.IsolationNone {
		what += "; with no isolation: its agent runs as you, with your files"
		why = "an agent with no isolation"
	}
	asks = b.addAsks(p)
	switch {
	case spec.TooMuch(asks) != "":
		what += "; it starts without what its " + config.SpecFileName + " asks for: " + spec.TooMuch(asks)
		asks = nil
	case len(spec.Asks(asks)) > 0:
		what += "; and lets in what its " + config.SpecFileName + " asks for"
	}
	return what, why, asks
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
	b.reload() // so that what it changed applies when the answer arrives
	b.note(caller, progress.OpState, progress.StepState, msg, map[string]any{"change": "orchestrator_action", "action": action, "target": target})
	return wire.AdminResult{OK: true, Did: did}, nil
}

// mayManage checks that target is caller, or a project caller coordinates.
func (b *Broker) mayManage(caller, target string) error {
	if target == "" {
		return toolErr("name the agent")
	}
	if target == caller || config.MainOf(target) == caller {
		return nil
	}
	mine := b.mesh().PeersOf(caller)
	if !b.isOrchestrator(caller) || !slices.Contains(mine, config.FirstOf(target)) {
		return toolErr("%q isn't one of your projects%s, so you can't manage it or its tabs. Yours: %s. To make it one, agentyard_link from %s to it.", target, bareHint(target, mine), listOr(mine, "none"), caller)
	}
	return nil
}

func (b *Broker) isOrchestrator(addr string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	return a != nil && a.spec != nil && a.spec.Kind == spec.KindOrchestrator && a.spec.Sub == ""
}

// selfLifecycle is an agent stopping or restarting itself: it answers
// first, then after selfDelay does it, so the harness has the result
// before it goes. A restart that replaces the VM waits for the user's
// approval, as anyone's does (execAdmin asked already).
func (b *Broker) selfLifecycle(caller, method, reason string, held *Task) (any, error) {
	verb, did := "stop", "stopping you in a few seconds: your harness and sandbox stop, and a new task (or the user) starts you again"
	if method == wire.MethodRestart {
		verb, did = "restart", "restarting you in a few seconds: your harness starts again, continuing this conversation, from your current settings"
	}
	b.clk.AfterFunc(selfDelay, func() {
		var err error
		if method == wire.MethodRestart {
			err = b.AsAgent(caller, func() error { return b.cfg.Admin.Restart(b.ctx, caller) })
		} else {
			err = b.cfg.Admin.Stop(b.ctx, caller)
		}
		if err != nil {
			b.note(caller, progress.OpState, progress.StepState, caller+" asked to "+verb+" itself, which failed: "+err.Error(), map[string]any{"change": "orchestrator_action", "action": verb, "error": err.Error()})
		}
	})
	return b.adminDone(caller, verb, caller, reason, did, nil, held)
}

// tabErr is a tab tool's error, as the model reads it.
func tabErr(err error) error {
	if _, ok := errors.AsType[*wire.Error](err); ok {
		return err
	}
	return toolErr("%v", err)
}

// notSelf refuses what an agent may not do to itself. Its subagents are its
// own to run; the one they're in isn't theirs, nor are the others in it.
func (b *Broker) notSelf(caller, target, verb string) error {
	switch {
	case target == "":
		return toolErr("name the agent")
	case target == caller:
		return toolErr("you can't %s yourself: only the user can", verb)
	case config.SubOf(caller) != "" && config.MainOf(target) == config.MainOf(caller):
		return toolErr("you can't %s %s: only the user can", verb, target)
	}
	return nil
}

// subsOf are the addresses of agent's subagents.
func (b *Broker) subsOf(agent string) []string {
	return slices.DeleteFunc(slices.Clone(b.peersNow(agent)), func(p string) bool { return p == agent || config.MainOf(p) != agent })
}

// canHaveSub says what keeps agent from having a subagent that runs harness
// ("": its own), when it's this machine's: its start would only say so later.
func (b *Broker) canHaveSub(agent, harness string) error {
	b.mu.Lock()
	s := b.specOf(agent)
	b.mu.Unlock()
	if s == nil {
		return nil
	}
	if why := s.NoSubagents(); why != "" {
		return toolErr("%s can't have subagents: %s", agent, why)
	}
	a, ok := hn.Get(harness)
	if harness == "" || !ok {
		return nil
	}
	if iso, err := s.IsolationOn(b.planEnv()); err == nil && !hn.Runs(a, iso) {
		return toolErr("%s doesn't run where %s does (isolation %s): it runs under %s", harness, agent, iso, strings.Join(a.Info().Isolations, ", "))
	}
	return nil
}

// firstRestart is what the caller is told of a subagent just added whose
// coding agent isn't in the sandbox its agent runs in ("" if it needs
// nothing).
func (b *Broker) firstRestart(caller, sub string) string {
	main := config.MainOf(sub)
	live, _ := b.Live(context.Background())
	l := live[main]
	b.mu.Lock()
	m, s := b.specOf(main), b.specOf(sub)
	none := b.unisolated(m)
	b.mu.Unlock()
	if m == nil || s == nil || m.Harness == s.Harness || none || l.Stale == nil || !*l.Stale {
		return ""
	}
	who := "restart " + main
	if main == caller {
		who = "restart yourself"
	}
	out := ". First " + who + " with agentyard_restart: the sandbox that's running doesn't have " + s.Harness
	if l.NewVM != "" {
		out += " (it waits for the user's approval, as it makes the VM anew)"
	}
	return out
}

// restartReplacesVM is why an agent's restart of agent replaces its VM,
// or "": from the spec that restart runs, which leaves out what its repo
// spec asks for that isn't approved (repohold.go).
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
// when they approve it. Its result goes to caller as a reply. asks is what
// it shows of a repo spec, approved with it (nil: none).
func (b *Broker) holdAdmin(caller, method string, raw json.RawMessage, what, why, reason string, asks []spec.RepoChange) any {
	b.mu.Lock()
	msg := "Approve: " + what + "."
	if reason != "" {
		msg += "\n\nWhy, says " + caller + ": " + reason
	}
	msg += "\n\nIt waits for you because it's " + why + "."
	if text := spec.AskText(asks, nil); text != "" {
		msg += "\n\nWhat the repo spec asks for, which its agent can write itself:\n\n" + text
	}
	t := b.newHeldLocked(caller, method, raw, spec.AskIDs(asks), msg, what)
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
		if r, ok := res.(wire.ConnectorAnswer); ok {
			t.Summary, did = r.Text, "it's done"
		}
		b.audit(audit.Entry{Kind: "replied", Agent: UserSender, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"via": "agentyard"}})
		b.taskEvent(t.From, t, progress.StepTaskReplied, progress.OK, t.ID+": "+did, nil, 0)
		t.closeWaiters()
		if t.waiters == 0 {
			b.queueReply(t)
		}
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
		You   string   `json:"you"`
		Yours []string `json:"yours"`
		// Summary counts the agents by state, and NeedUser are those that
		// wait for the user.
		Summary      map[string]int `json:"summary"`
		NeedUser     []string       `json:"need_user"`
		Agents       []adminEntry   `json:"agents"`
		Machines     []string       `json:"machines"` // the others, linked over ssh
		PausedAll    bool           `json:"delivery_paused"`
		PausedTraces []string       `json:"paused_traces,omitempty"`
		Note         string         `json:"note"`
	}{You: caller, Yours: mine, Summary: map[string]int{}, NeedUser: []string{}, PausedAll: all, PausedTraces: traces,
		Note: "yours: the projects you may start, stop and restart. stale: running on older settings, applied by a restart; new_vm says when that restart replaces its VM (the user must approve it)."}
	for _, h := range m.Hosts {
		out.Machines = append(out.Machines, h.Name)
	}
	for _, c := range cards {
		if c.Kind == spec.KindWorker {
			continue
		}
		out.Summary[string(c.State)]++
		if in := c.Inbox; c.State == state.Blocked || in != nil && in.AwaitingAccept+in.AwaitingApproval > 0 {
			out.NeedUser = append(out.NeedUser, c.Address)
		}
		out.Agents = append(out.Agents, adminEntry{Card: c, Yours: slices.Contains(mine, c.Address), MaySendTo: b.peersNow(c.Address)})
	}
	return out
}
