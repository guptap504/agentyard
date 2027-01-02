package broker

import (
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/config"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// exitWithin is how soon after a /exit the harness's process has ended.
const exitWithin = 10 * time.Second

// errClosed: the daemon is ending, and has written down what it heard.
var errClosed = errors.New("the daemon is ending")

// Hook applies one hook from an agent's socket, received at at (the host
// timestamps every hook; guest clocks drift). Replayed hooks from the
// guest spool arrive in order and are applied the same way. The result is
// the ack; for SessionStart it carries the brief.
func (b *Broker) Hook(addr string, p wire.HookParams, at time.Time) (wire.HookResult, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return wire.HookResult{}, errClosed
	}
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return wire.HookResult{}, fmt.Errorf("no local agent %s", addr)
	}
	if b.stoppedNow(a, b.clk.Now()) {
		// Stopped, and no start under way: the hook is the old session's
		// (spooled before the stop, or raced it), or from a harness
		// agentyard didn't start. It must not bring the agent back to
		// life (PLAN "Stops and restarts"). A SessionStart still gets its
		// brief: whoever started it should know the mesh.
		b.audit(audit.Entry{At: at, Kind: "hook_ignored", Agent: addr, Detail: map[string]any{"event": p.Event, "replayed": p.Replayed, "why": "stopped"}})
		var res wire.HookResult
		if p.Event == "SessionStart" || slices.ContainsFunc(p.Events, func(e hn.Event) bool { return e.Kind == hn.SessionStart }) {
			res.Stdout = b.harnessBrief(a)
		}
		b.mu.Unlock()
		return res, nil
	}
	evs := p.Events
	if len(evs) == 0 { // an older guest: the old dialect
		evs = hn.OldDialect(p.Event, p.Input)
	}
	var res wire.HookResult
	var source, reason string
	audited, was := p.Replayed, a.m.Last(statusOf(a.spec).HooksOnly())
	for _, e := range evs {
		// The end of a session isn't the agent's end while its own window
		// runs: that one's exit says so, right after. Else it was another
		// session's that has the agent's hooks too: one that the harness
		// keeps in the background, or in another tab.
		if e.Kind != hn.SessionEnd || a.block.ID == "" {
			a.m.Apply(state.Event{Event: e, At: at})
		}
		a.conv.Hear(e)
		a.hear(e, b.clk.Now())
		source, reason = cmpOr(source, e.Source), cmpOr(reason, e.Reason)
		switch e.Kind {
		case hn.SessionStart, hn.SessionEnd, hn.Error:
			audited = true
		}
		if e.Subagent { // subagent events never change the main session
			continue
		}
		switch {
		case e.Kind == hn.PromptSubmitted || e.Kind == hn.SessionStart:
			a.harnessErr = ""
		case e.Error != "" && e.Kind != hn.ToolEnd: // a tool's failure is the model's to deal with
			a.harnessErr = oneLine(clean(e.Error), 300)
		}
		switch e.Kind {
		case hn.PromptSubmitted:
			a.used, a.signedIn = true, true
			b.confirmed(a, e.Prompt)
			if t := b.brief(a); t != a.briefed && !strings.Contains(e.Prompt, "["+kindBrief+"]") {
				// The mesh changed since the session's brief (or the daemon
				// restarted, so what it got isn't known): the new one comes
				// with this prompt, as context, typed into nothing.
				lead := "agentyard: your peers changed since your last brief. "
				if a.briefed == "" {
					lead = "agentyard: your current brief, in case your peers changed. "
				}
				a.briefed = t
				res.Stdout = lead + b.harnessBrief(a)
				b.audit(audit.Entry{At: at, Kind: "rebriefed", Agent: addr, Detail: map[string]any{"peers": b.peersOf(a.addr)}})
			}
		case hn.TurnEnd, hn.Interrupted, hn.Error:
			a.turn = nil // the turn ended: nothing to re-deliver if it dies now
			a.over = e.Kind == hn.TurnEnd && e.Background == 0
		case hn.SessionEnd:
			a.turn = nil
			// /exit: a child_exited 0 follows, and it's a stop, not a crash.
			// Only from the window the agent has: a restart's close of the
			// old one may have the harness say so too, and that
			// window is gone already; its exit would hold every start.
			a.exiting = e.UserExit && !e.Detached && a.block.ID != ""
			if blk := a.block.ID; a.exiting {
				b.clk.AfterFunc(exitWithin, func() {
					b.mu.Lock()
					if a.block.ID == blk {
						a.exiting = false // it runs on: another session's /exit
					}
					b.mu.Unlock()
					b.kick(a)
				})
			}
		case hn.SessionStart:
			if !e.Detached {
				b.sessionStarted(a, e.Source, p.TTY, at)
			}
			res.Stdout = b.harnessBrief(a)
			a.briefed = b.brief(a)
			if contextOf(a.spec).InstructionsByHook {
				// It takes them in the hook's answer, not from a file (P9).
				res.Instructions = a.spec.Instructions
			}
			if p.Replayed && !a.briefQueued() {
				// Spooled while the broker was down: the harness never got
				// this brief into context, so type it at the next stable
				// idle.
				b.enqueue(a, b.briefDelivery(a), false)
			}
		}
	}
	if audited {
		b.audit(audit.Entry{At: at, Kind: "hook", Agent: addr, Detail: map[string]any{"event": p.Event, "replayed": p.Replayed, "source": source, "reason": reason, "tty": p.TTY}})
	}
	written := b.keepLast(a, was)
	b.mu.Unlock()
	written()
	b.kick(a)
	return res, nil
}

// sessionStarted reports a harness that's up: the start's harness step,
// and the tty its hooks run on. Callers hold mu.
func (b *Broker) sessionStarted(a *agent, source, tty string, at time.Time) {
	if tty != "" {
		a.tty = tty
	}
	a.exiting, a.launchErr, a.asks, a.vmReset, a.launchFails = false, "", false, false, 0
	if b.cfg.Versions != nil && a.spec != nil && a.version != "" {
		b.cfg.Versions.Started(a.spec.Harness, a.version)
	}
	if b.cfg.Versions != nil && a.spec != nil && a.script != "" {
		b.cfg.Versions.Started(hn.PluginOf(a.spec.Harness), a.script)
	}
	if b.cfg.Versions != nil {
		for _, t := range a.tools {
			if t.Name == spec.GVisorTool && a.spec != nil { // what it really runs under: the one in use may have changed since
				t.Version = b.cfg.GVisorEnv.VersionOf(a.spec.VMName())
			}
			b.cfg.Versions.Started(t.Name, t.Version)
		}
	}
	a.fresh, a.freshTried, a.reopen, a.upAt = false, false, false, at
	b.loginEnvNote(a)
	if a.ready != nil {
		if a.launched {
			detail := map[string]any{"source": source}
			if tty != "" {
				detail["tty"] = tty
			}
			msg := "SessionStart: the harness is up; checking its input box"
			if t := statusOf(a.spec).Text.UpByStatus; source == "osc" && t != "" {
				msg = t
			}
			a.ready.OK(progress.StepHarness, msg, detail)
		} else if a.sessionAt.IsZero() {
			a.sessionAt = at
		}
	}
}

// oscApp is the app name of the harness's own OSC 7501 status record (""
// for none: a harness without one, or an agent with no adapter).
func oscApp(s *spec.Spec) string { return statusOf(s).OSCApp }

// ownStatus reports whether st is the harness's own status record (not
// agentyard's badge, nor another program's).
func ownStatus(s *spec.Spec, st driver.ProgramStatus) bool {
	app := oscApp(s)
	return app != "" && st.ID == "" && st.App == app
}

// applyOSC applies the harness's own status record. Some fire no hook at
// launch (Status.ReadyByStatus: one's SessionStart comes with the first prompt
// of a new conversation, never with a continued one), so the first status after
// a spawn stands in for SessionStart: it ends the starting phase, and blocked
// at that point is a sign-in or first-run screen. One may have no blocking hook
// either, so that its blocked always counts (BlocksAlone, P9). Callers hold mu.
func (b *Broker) applyOSC(a *agent, st driver.ProgramStatus, now time.Time) {
	hs := statusOf(a.spec)
	a.heldOSC = nil
	if d := hs.StartFlash; d > 0 && st.State == "blocked" && a.m.Starting() {
		// Held: it counts only if nothing follows it soon (a start's
		// flash of blocked is no sign-in screen).
		held := &st
		a.heldOSC = held
		b.clk.AfterFunc(d, func() {
			b.mu.Lock()
			if a.heldOSC != held {
				b.mu.Unlock()
				return
			}
			b.applyStatus(a, hs, st, b.clk.Now())
			b.mu.Unlock()
			b.kick(a)
		})
		return
	}
	b.applyStatus(a, hs, st, now)
}

// applyTitle applies the status the harness's window title shows
// (Status.Title: "state" or "state/kind"), for a harness with no status
// record of its own, when it differs from the title's last one (a
// spinner's frames are one status). It reports whether it applied one.
// Callers hold mu.
func (b *Broker) applyTitle(a *agent, title string, now time.Time) bool {
	f := statusOf(a.spec).Title
	if f == nil {
		return false
	}
	st, ok := f(title)
	if !ok || st == a.titleState {
		return false
	}
	a.titleState = st
	state, kind, _ := strings.Cut(st, "/")
	b.applyOSC(a, driver.ProgramStatus{State: state, Kind: kind}, now)
	return true
}

// applyStatus is applyOSC once a status counts. Callers hold mu.
func (b *Broker) applyStatus(a *agent, hs hn.Status, st driver.ProgramStatus, now time.Time) {
	a.heldOSC = nil
	if st.State != "clear" && (hs.ReadyByStatus && a.m.Starting() || b.upByStatus(a, hs, now)) {
		b.startedByStatus(a, st.State, st.Kind, now, now)
	}
	if was, _ := a.m.Status(); st.State != "blocked" {
		a.menu = false
	} else if was != state.Blocked { // not a question of its own, whose window you've typed nothing in since it's idle
		a.menu = a.m.State(now) == state.Idle && a.lastKey.After(a.m.Changed()) && now.Sub(a.lastKey) < b.cfg.Options.TypingQuiet
	}
	a.m.Apply(state.OSC{State: st.State, Kind: st.Kind, Msg: st.Msg, At: now, BlocksAlone: hs.BlocksAlone})
}

// upByStatus reports whether a start that's late may go by the harness's
// own status: its hook at launch got lost (one's plugin ends a
// hook that a busy machine is slow with), and a status that says when a dialog is up
// tells an input box from a first-run screen. Callers hold mu.
func (b *Broker) upByStatus(a *agent, hs hn.Status, now time.Time) bool {
	return hs.BlocksAlone && a.m.Starting() && (a.m.StartLate(now) || a.m.Reason(now) == state.ReasonStartTimeout)
}

// startedByStatus has the harness's status, since when it says so, stand for
// SessionStart. Callers hold mu.
func (b *Broker) startedByStatus(a *agent, st, kind string, since, now time.Time) {
	// Just before the status, so the status is the newer word (a sign-in
	// screen is blocked, not idle).
	a.m.Apply(state.Event{Kind: hn.SessionStart, Name: "SessionStart", Source: "osc", At: since.Add(-time.Nanosecond)})
	b.sessionStarted(a, "osc", "", now)
	b.audit(audit.Entry{At: now, Kind: "hook", Agent: a.addr, Detail: map[string]any{"event": "SessionStart", "source": "osc", "osc": st, "kind": kind}})
}

// harnessBrief is brief in the harness's terms (its adapter's Brief: it may
// show tools under other names, or go on by itself while a call waits). Callers hold mu.
func (b *Broker) harnessBrief(a *agent) string {
	t := b.brief(a)
	if f := contextOf(a.spec).Brief; f != nil {
		return f(t)
	}
	return t
}

// toolsOf is the names of the tools a session of a's gets now. Callers hold mu.
func (b *Broker) toolsOf(a *agent) []string {
	s := a.want
	if s == nil {
		s = a.spec
	}
	if b.cfg.Tools == nil || s == nil {
		return nil
	}
	return b.cfg.Tools(s.Kind == spec.KindOrchestrator && s.Sub == "", s.Sub != "")
}

// toolFailed logs a tool call that failed, as the agent's MCP server tells:
// it may never have reached the broker. The log has an entry with the error
// already for some.
func (b *Broker) toolFailed(addr string, p wire.ToolFailedParams) {
	tool, why := oneLine(clean(p.Tool), 60), oneLine(clean(p.Error), 300)
	if tool == "" {
		return
	}
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return
	}
	now := b.clk.Now()
	if now.Sub(a.failedAt) > time.Minute {
		a.failedAt, a.failedN = now, 0
	}
	a.failedN++
	loops := a.failedN > maxFailed // the first ones say as much
	detail := map[string]any{"tool": tool, "error": why}
	if has := p.Answered && (isAdmin(tool) || wire.IsConnector(tool) || wire.IsBrowser(tool)); !has && !loops {
		b.audit(audit.Entry{At: now, Kind: "tool_failed", Agent: addr, Detail: detail})
	}
	b.mu.Unlock()
	if !loops {
		b.note(addr, progress.OpTool, progress.StepTool, tool+" failed: "+why, detail)
	}
}

// maxFailed is how many failed calls of an agent are logged in a minute.
const maxFailed = 20

// oldTools says which of the tools named in the brief the session hasn't got:
// its MCP server is the one of the agentyard it was started by. Callers hold
// mu.
func (b *Broker) oldTools(a *agent) string {
	if b.cfg.Tools == nil || a.block.ID == "" {
		return ""
	}
	const again = "call agentyard_restart for yourself once: you start again with them, and this conversation goes on, with the task you're on"
	if a.offers == nil {
		return " agentyard was updated since your session began. If a tool named here is missing, " + again + "."
	}
	var not []string
	for _, t := range b.toolsOf(a) {
		if !slices.Contains(a.offers, t) {
			not = append(not, t)
		}
	}
	if len(not) == 0 {
		return ""
	}
	return " agentyard was updated since your session began, so you don't have " + strings.Join(not, ", ") + " yet. When you need one, " + again + "."
}

// brief is the SessionStart context, and what this session lacks of it.
// Callers hold mu.
func (b *Broker) brief(a *agent) string {
	t := b.about(a)
	if a.worker != nil {
		return t
	}
	return t + b.ownSandbox(a) + b.oldTools(a)
}

// ownSandbox is what an agent on the bare machine should know of its
// harness's own sandbox for commands. Callers hold mu.
func (b *Broker) ownSandbox(a *agent) string {
	f := contextOf(a.spec).OwnSandbox
	if f == nil || !b.unisolated(a.spec) {
		return ""
	}
	if t := f(spec.HostPermissions(a.spec)); t != "" {
		return " " + t
	}
	return ""
}

// about is the brief of SessionStart (§4.1): who the agent is, its peers,
// and the a2a tools by their exact names (a harness may keep MCP
// tools behind a search, so the names must be in context). It replaces any earlier
// brief and holds no volatile state such as peer status. Callers hold mu.
func (b *Broker) about(a *agent) string {
	if a.worker != nil {
		return b.workerBrief(a)
	}
	s := a.spec
	orch := s.Kind == spec.KindOrchestrator && s.Sub == ""
	host := b.unisolated(s)
	mounted := func(name string) bool { _, ok := s.ReadPaths[name]; return ok && !host } // no VM, no mounts
	peerList := b.peersOf(s.Address())
	var peers, subs []string
	firstSub := ""
	for _, p := range peerList {
		d := "`" + p + "`"
		if main := config.MainOf(p); main == p && s.Sub != "" && p == config.MainOf(s.Address()) {
			d += " (your main agent)"
		} else if main != p && main != config.MainOf(s.Address()) {
			d += " (a subagent of `" + main + "`)"
		}
		if ps := b.specOf(p); ps != nil && strings.TrimSpace(ps.Description) != "" {
			d += ": " + oneLine(ps.Description, 200)
		}
		if ps := b.specOf(p); ps != nil && ps.Instances > 1 {
			d += fmt.Sprintf(" (works on %d tasks at once, each in a new conversation: put all it has to know in the task)", ps.Instances)
		}
		switch {
		case slices.Contains(s.Reads, p) && mounted(p):
			d += fmt.Sprintf(" (its repo is mounted read-only at /peers/%s: read, build and run it there)", p)
		case host && slices.Contains(s.Reads, p) && s.ReadPaths[p] != "":
			d += fmt.Sprintf(" (its repo is at %s: read it, but leave changes to its agent)", s.ReadPaths[p])
		}
		if s.Sub == "" && p != config.MainOf(p) && config.MainOf(p) == s.Address() {
			subs, firstSub = append(subs, d), cmpOr(firstSub, p)
			continue
		}
		peers = append(peers, d)
	}
	var w strings.Builder
	fmt.Fprintf(&w, "agentyard brief (replaces any earlier agentyard brief): you are `%s`", s.Address())
	if s.Sub != "" {
		w.WriteString(b.subBrief(s, host))
	} else if orch {
		w.WriteString(", an orchestrator in an agentyard mesh of project agents. You have no project of your own, and no copy of the projects you coordinate: their agents know their code. To learn how a project works, ask its agent with a2a_send_task; to change one, delegate the change to its agent.")
	} else if s.Kind == spec.KindScratch {
		w.WriteString(", a scratch agent in an agentyard mesh of project agents. You have no project: your home folder is yours to work in. It's inside your sandbox, where the user doesn't see it, and it goes when that's deleted, so put what they're to keep in your answers.")
	} else {
		where := "/workspace"
		if host {
			where = s.Path // no VM: the folder itself
		}
		w.WriteString(", the agent for the project in " + where + ", in an agentyard mesh of project agents.")
	}
	// reads: peeks at projects that aren't peers (peers' mounts are named above).
	var ro []string
	for _, r := range s.Reads {
		if mounted(r) && !slices.Contains(peerList, r) {
			ro = append(ro, fmt.Sprintf("`%s` at /peers/%s", r, r))
		}
	}
	if len(ro) > 0 {
		fmt.Fprintf(&w, " Read-only copies of other projects are mounted for you: %s. Read, build and run them there; you can't edit them.", strings.Join(ro, ", "))
	}
	if f := mountsBrief(s.Mounts, host); f != "" {
		w.WriteString(f)
	}
	if !host && s.UsesSSH(spec.IsolationVM) {
		fmt.Fprintf(&w, " Git over SSH to %s works with the user's SSH keys, through agentyard: the keys aren't in this sandbox, and each use is shown to the user. For ssh itself, use ssh -F /state/ssh/config.", strings.Join(s.SSH.Hosts, ", "))
	}
	if len(subs) > 0 {
		fmt.Fprintf(&w, " You have subagents, each an agent with a conversation of its own that it keeps, who work in your folder and with your access: %s. Hand them work that fits them with a2a_send_task, as to any agent (peer: `%s`), several at once if the pieces are independent. They change the same files as you do: say which are theirs, and leave those alone meanwhile. "+filesUse+" They know only what you tell them and what they did before.", strings.Join(subs, "; "), firstSub)
	}
	if s.Sub == "" && s.NoSubagents() == "" {
		if len(subs) > 0 {
			w.WriteString(" You may add more, change and remove them yourself: agentyard_add_subagent, agentyard_set_settings, agentyard_remove_agent. " + wire.SubagentsUse)
		} else {
			w.WriteString(" You may have subagents, each an agent with a conversation of its own that it keeps, who work in your folder and with your access. You have none yet: when the user asks for one, or there's work to hand over, add it yourself with agentyard_add_subagent (name, description, and if it suits another harness or model), then send it work with a2a_send_task. " + wire.SubagentsUse)
		}
	}
	w.WriteString(" " + wire.UserTypes)
	if !host {
		w.WriteString(" Your tabs are in your sandbox too: a command for the user's own computer is still theirs to run, so give it to them.")
	}
	switch {
	case len(peers) > 0:
		fmt.Fprintf(&w, " Peers: %s.", strings.Join(peers, "; "))
		if slices.ContainsFunc(peerList, func(p string) bool { return config.SubOf(p) != "" && config.MainOf(p) != config.MainOf(s.Address()) }) {
			w.WriteString(" A subagent works in its main agent's project: write to it when the work is just what it's for, and to the main agent for anything else.")
		}
	case len(subs) > 0:
	case orch:
		w.WriteString(" You have no projects yet. When the user wants work done in one, agentyard_status shows the projects agentyard has: agentyard_link from you to one makes it yours, and agentyard_add_agent adds a new one: a project in a folder, or a scratch agent with none.")
	default:
		w.WriteString(" You have no peers now: no agent of another project to send work to. The user can link you with some, and you're told then.")
	}
	switch {
	case len(peers) == 0 && len(subs) == 0 && !orch:
	case orch:
		w.WriteString(" Plan across the projects, then delegate each change to its project's agent with a2a_send_task (peer, message), saying exactly what you need. When pieces of work are independent, send them in parallel: several a2a_send_task calls at once, or wait=false, in which case each reply is typed into your pane as a message when it arrives. When every reply is in, check the results against what you asked (ask an agent to show you, if you need to see code) and summarise them for the user." +
			" The replies carry a summary, a commit, and any deviations or breaking changes: read those first.")
	default:
		w.WriteString(" When your work needs a change in a peer's project, don't make it or work around it yourself: delegate it with the a2a_send_task tool (peer, message), saying exactly what you need. Use it too whenever the user asks you to ask, tell or check with a peer, or a question is best answered by the peer that owns that code. It waits for the reply by default; the reply carries a summary, a commit, and any deviations or breaking changes: read those first.")
	}
	if orch {
		w.WriteString(" You also manage agentyard for the user. Your projects are yours to run: agentyard_start, agentyard_stop and agentyard_restart (agent, reason) start, stop and restart their agents (and stop and restart you), and agentyard_read_tab, agentyard_open_tab and agentyard_close_tab read, open and close their tabs and yours. You may also change agentyard itself: agentyard_add_agent (a project in a folder, a scratch agent with no folder, or an orchestrator), agentyard_add_subagent (one more agent inside yours or a project's, at once) and agentyard_remove_agent, agentyard_get_settings and agentyard_set_settings, agentyard_link and agentyard_unlink (who may send tasks to whom; a link from you to a project makes it yours), agentyard_pause and agentyard_resume (delivery), and agentyard_set_version (the coding agents' and tools' versions). agentyard_machine shows what a machine has: isolation levels, coding agents, their logins, versions and models. agentyard_status shows every agent, which are yours, what each may send to, and who waits for the user. To see how one of yours is doing, agentyard_inspect shows its state, tasks, terminal and last events in one look; agentyard_tasks and agentyard_activity show the tasks and the log of all of yours. Look before you ask an agent how far it is, and tell the user when one is blocked or failed." +
			" Give every change a reason: the user sees it in agentyard's Activity, under your name. Deleting an agent's VM and history, a restart that replaces a VM, a new agent, another version of a program, a link beyond your projects, and a settings change that widens what an agent may reach or do (even one it asked you for) wait for the user's approval: the call returns a task id, and the result is typed in later. You can't change your own settings, nor add machines, sign in or restart the daemon; ask the user for those.")
	}
	w.WriteString(" Messages that start with `[a2a · from <agent> · task <id>]` are tasks for you, from another agent or the user: do the work, then call a2a_reply(task_id, summary, artifacts) once. `[a2a reply · …]` messages are replies to tasks you sent, and `[a2a cancel · …]` cancels a task you have." +
		" agentyard task ids look like t-N. a2a_get_task with no id lists your open tasks, a2a_check_inbox shows full message bodies, a2a_list_peers shows peers' live state, and a2a_cancel_task stops a task you sent.")
	return w.String()
}

// filesUse is for those who aren't alone in their folder.
const filesUse = "Before you change files there, reserve them with files_reserve, and give them back with files_release when you're done: the others are told who has what. What another has reserved isn't yours to change."

// subBrief says what a subagent is. Callers hold mu.
func (b *Broker) subBrief(s *spec.Spec, host bool) string {
	main := "`" + config.MainOf(s.Address()) + "`"
	out := ", a subagent of " + main
	switch {
	case s.Kind != spec.KindProject:
		out += ": you work in its sandbox and home folder, with its access"
	case host:
		out += ", the agent for the project in " + s.Path + ": you work in that folder too, with its access"
	default:
		out += ", the agent for the project in /workspace: you work in that folder too, in the same sandbox and with its access"
	}
	if s.Instances > 1 || config.FirstOf(s.Address()) != s.Address() {
		out += fmt.Sprintf(", and are one of several who do the work that's sent to `%s`, each task in a new conversation. Another may be doing the same kind of work right now: if you write a file, give it a name that says which task it's for.", config.FirstOf(s.Address()))
	} else {
		out += ", and have a conversation of your own, which goes on from one message to the next."
	}
	if d := strings.TrimSpace(s.Description); d != "" {
		out += " What you're for: " + strings.TrimSuffix(oneLine(d, 300), ".") + "."
	}
	return out + " Others work in the same folder meanwhile, so keep to the files your work needs, and leave changes that aren't yours as they are. " + filesUse + " Each task says whether to commit; if you do, then only your own files, by name, and never on another branch."
}

// mountsBrief tells the agent about the user's folders shared with it
// (none with no isolation: it reaches them at their own paths, like the
// rest of the machine).
func mountsBrief(mounts []config.Mount, host bool) string {
	if host || len(mounts) == 0 {
		return ""
	}
	var ro, rw []string
	for _, m := range mounts {
		if m.Writable {
			rw = append(rw, m.At)
		} else {
			ro = append(ro, m.At)
		}
	}
	var parts []string
	if len(ro) > 0 {
		parts = append(parts, "read-only at "+strings.Join(ro, ", "))
	}
	if len(rw) > 0 {
		parts = append(parts, "writable at "+strings.Join(rw, ", ")+" (changes there are the user's own files, outside your project)")
	}
	return " Folders of the user's are shared with you: " + strings.Join(parts, "; ") + "."
}

// adapterOf is s's harness adapter (nil: none, or no spec).
func adapterOf(s *spec.Spec) hn.Adapter {
	if s == nil {
		return nil
	}
	a, err := s.Adapter()
	if err != nil {
		return nil
	}
	return a
}

// contextOf is how s's harness takes agentyard's context (zero: none).
func contextOf(s *spec.Spec) hn.Context {
	if a := adapterOf(s); a != nil {
		return a.Context()
	}
	return hn.Context{}
}

// statusOf is how s's harness shows its status (zero: none).
func statusOf(s *spec.Spec) hn.Status {
	if a := adapterOf(s); a != nil {
		return a.Status()
	}
	return hn.Status{}
}

// cmpOr is the first of a and b that isn't empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// statusText is a text of s's harness's status, or neutral, a harness's
// none, when s has no adapter (every adapter has each one: a test says
// so).
func statusText(s *spec.Spec, f func(hn.StatusText) string, neutral string) string {
	if t := f(statusOf(s).Text); t != "" {
		return t
	}
	return neutral
}
