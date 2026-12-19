// broker: the walking skeleton's single-file host broker (throwaway).
//
// Hard-coded mesh: agents frontend and backend, peers both ways. One Unix
// socket per agent (the socket is the identity). Hooks drive the P3 state
// machine; Rex events add Claude's own OSC 7501 status and child_exited.
// Tasks live in memory and are owned by the broker, not by the waiting call.
// Typed delivery goes through scripts/deliver.sh (P2 guards).
//
//	broker [-run NAME] [-branch-mode current|task] [-max-wait 0] [-progress 30s]
//	broker list [--json]      (talks to the running broker's control socket)
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentyard-skeleton/wire"
)

// ---------------------------------------------------------------- config (hard-coded)

type agentCfg struct {
	Name, VM, Session, Desc string
	Peers                   []string
	Reads                   []string
}

var cfgs = []agentCfg{
	{Name: "frontend", VM: "sk-frontend-agent", Session: "sk-frontend",
		Desc: "Go CLI that calls the backend users API (GET /users) and prints users", Peers: []string{"backend"}, Reads: []string{"backend"}},
	{Name: "backend", VM: "sk-backend-agent", Session: "sk-backend",
		Desc: "Go HTTP users API (GET /users); owns the API contract openapi.yaml", Peers: []string{"frontend"}},
}

var (
	home, _    = os.UserHomeDir()
	spikeDir   = filepath.Join(home, ".agentyard-spike")
	sockDir    = filepath.Join(spikeDir, "agents")
	skDir      = filepath.Join(spikeDir, "sk") // state files for deliver.sh, block ids, control socket
	ctlSock    = filepath.Join(skDir, "control.sock")
	skelDir    string
	runDir     string
	branchMode = flag.String("branch-mode", "current", "where backend commits: current | task (agentyard/<task> branch)")
	maxWait    = flag.Duration("max-wait", 0, "cap every wait=true call at this (0 = use the caller's timeout); for testing the typed-reply path")
	progEvery  = flag.Duration("progress", 30*time.Second, "progress interval for waiting a2a_send_task calls")
	runName    = flag.String("run", "dev", "log directory name under skeleton/logs/")
)

// ---------------------------------------------------------------- model

type agent struct {
	agentCfg
	hookState  string
	hookSince  time.Time // when hookState began
	hookLast   time.Time
	hookSeq    int
	lastEvent  string
	bgTasks    int
	oscState   string
	oscMsg     string
	oscAt      time.Time
	exited     bool
	sessionID  string
	queue      []*delivery
	delivering bool
	badged     bool
}

type delivery struct {
	Kind     string // task | reply
	TaskID   string
	From     string
	Body     string
	Queued   time.Time
	Attempts int
	LastWhy  string
}

type task struct {
	ID, From, To, Message string
	Status                string // queued | delivered | working | completed
	Created               time.Time
	DeliveredAt           time.Time
	ConfirmedAt           time.Time
	CompletedAt           time.Time
	Summary               string
	Artifacts             map[string]any
	ToolUseID             any
	Wait                  bool
	waiter                chan struct{} // closed when the reply arrives
	waiterLive            bool
	ReplyVia              string // tool_result | typed | (pending)
}

type broker struct {
	mu     sync.Mutex
	agents map[string]*agent
	tasks  map[string]*task
	nTask  int
	evLog  *os.File
	tkLog  *os.File
	connN  int
}

var b = &broker{agents: map[string]*agent{}, tasks: map[string]*task{}}

func logf(format string, a ...any) {
	fmt.Printf("%s  %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, a...))
}

func (br *broker) logTask(t *task, what string) {
	rec := map[string]any{"t": time.Now().Format(time.RFC3339Nano), "what": what, "task": t}
	bs, _ := json.Marshal(rec)
	br.tkLog.Write(append(bs, '\n'))
}

// ---------------------------------------------------------------- state

// combined is the agent state from hooks + Claude's OSC 7501 + child_exited (PLAN §3 rules).
func (a *agent) combined() string {
	if a.exited {
		return "stopped"
	}
	hs, os := a.hookState, a.oscState
	if os == "done" {
		os = "idle"
	}
	switch {
	case hs == "" && os == "":
		return "unknown"
	case os == "":
		return hs
	case hs == "":
		return os
	case hs == os:
		return hs
	case os == "idle" && a.oscAt.After(a.hookSince) && (hs == "working" || hs == "blocked"):
		return "idle" // Esc/interrupt: no hook fires, Claude's own status says idle
	case hs == "idle-bg" && os == "idle":
		return "idle-bg"
	}
	return fmt.Sprintf("disagree(hook=%s,osc=%s)", hs, os)
}

func (a *agent) liveLine() string {
	s := a.combined()
	if a.oscMsg != "" && (s == "working" || s == "blocked") {
		m := a.oscMsg
		if len(m) > 90 {
			m = m[:90] + "…"
		}
		s += " · " + m
	}
	return s
}

// transition: P3's definitive hook → state map, plus background_tasks on Stop.
func (br *broker) transition(a *agent, event string, input json.RawMessage) string {
	var in struct {
		NotificationType string            `json:"notification_type"`
		Trigger          string            `json:"trigger"`
		Source           string            `json:"source"`
		Reason           string            `json:"reason"`
		AgentID          string            `json:"agent_id"`
		SessionID        string            `json:"session_id"`
		BackgroundTasks  []json.RawMessage `json:"background_tasks"`
	}
	json.Unmarshal(input, &in)
	prev := a.hookState
	if in.AgentID != "" && event != "SubagentStop" {
		return prev
	}
	next := ""
	switch event {
	case "SessionStart":
		a.sessionID = in.SessionID
		if in.Source != "compact" {
			next = "idle"
		}
	case "Stop":
		a.bgTasks = len(in.BackgroundTasks)
		if a.bgTasks > 0 {
			next = "idle-bg" // Claude will start its own turn when they finish: not a stable idle
		} else {
			next = "idle"
		}
	case "Interrupt":
		next = "idle"
	case "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "PermissionDenied", "ElicitationResult":
		next = "working"
	case "PermissionRequest", "Elicitation":
		next = "blocked"
	case "PreCompact":
		if in.Trigger == "manual" {
			next = "working"
		}
	case "PostCompact":
		if in.Trigger == "manual" {
			next = "idle"
		}
	case "Notification":
		switch in.NotificationType {
		case "idle_prompt":
			if prev != "idle-bg" {
				next = "idle"
			}
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			next = "blocked"
		}
	case "StopFailure":
		next = "error"
	case "SessionEnd":
		if in.Reason != "clear" && in.Reason != "resume" {
			next = "stopped"
		}
	}
	now := time.Now()
	a.hookLast = now
	a.hookSeq++
	a.lastEvent = event
	if next != "" && next != prev {
		a.hookState = next
		a.hookSince = now
		if next == "idle" || next == "working" {
			a.exited = false
		}
	}
	a.writeStateFile()
	if next != "" && next != prev {
		return prev + "->" + next
	}
	return ""
}

// writeStateFile: the format deliver.sh (P2) reads: "<state> <since_s> <seq> <event> <last_ms> <since_ms>".
func (a *agent) writeStateFile() {
	st := a.hookState
	if st == "" {
		st = "unknown"
	}
	if a.exited {
		st = "stopped"
	}
	line := fmt.Sprintf("%s %d %d %s %d %d\n", st, a.hookSince.Unix(), a.hookSeq, a.lastEvent, a.hookLast.UnixMilli(), a.hookSince.UnixMilli())
	p := filepath.Join(skDir, a.Name+".state")
	os.WriteFile(p+".tmp", []byte(line), 0o600)
	os.Rename(p+".tmp", p)
}

// ---------------------------------------------------------------- brief

func (br *broker) brief(a *agent) string {
	var peers []string
	for _, p := range a.Peers {
		pc := br.agents[p]
		d := fmt.Sprintf("`%s`: %s", p, pc.Desc)
		for _, r := range a.Reads {
			if r == p {
				d += fmt.Sprintf(" (its repo is mounted read-only at /peers/%s, so you can read its code and API contract there)", p)
			}
		}
		peers = append(peers, d)
	}
	s := fmt.Sprintf("agentyard brief (replaces any earlier agentyard brief): you are `%s`, the agent for the project in /workspace, in a agentyard mesh of project agents. Peers: %s. "+
		"When your work needs a change in a peer's project (for example an API change), don't change or work around it yourself: delegate it with the a2a_send_task tool, describing exactly what you need. The peer does the work in its project and replies with a summary (and a commit). Then continue your own work using the reply. "+
		"Messages that start with `[a2a · from <agent> · task <id>]` are tasks from a peer: do the work in /workspace, then call a2a_reply(task_id, summary, artifacts) once. Messages that start with `[a2a reply · …]` are replies to tasks you sent. "+
		"Use a2a_list_peers for live peer state.", a.Name, strings.Join(peers, "; "))
	return s
}

// ---------------------------------------------------------------- connections

type conn struct {
	agent  string
	id     int
	w      *wire.Writer
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
	closed chan struct{}
}

func listen(p string) (net.Listener, error) {
	if _, err := os.Lstat(p); err == nil {
		if c, err := net.DialTimeout("unix", p, 200*time.Millisecond); err == nil {
			c.Close()
			return nil, fmt.Errorf("%s is in use by another listener", p)
		}
		os.Remove(p)
	}
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	os.Chmod(p, 0o600)
	return ln, nil
}

func (br *broker) accept(name string, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		br.mu.Lock()
		br.connN++
		id := br.connN
		br.mu.Unlock()
		go br.serve(&conn{agent: name, id: id, w: wire.NewWriter(c), cancel: map[string]context.CancelFunc{}, closed: make(chan struct{})}, c)
	}
}

func (br *broker) serve(cn *conn, c net.Conn) {
	defer func() {
		close(cn.closed)
		c.Close()
		cn.mu.Lock()
		for _, f := range cn.cancel {
			f()
		}
		cn.mu.Unlock()
	}()
	r := wire.NewReader(c)
	for {
		m, err := r.Next()
		if err != nil {
			return
		}
		if m.Method == "cancel" {
			var p wire.Cancel
			json.Unmarshal(m.Params, &p)
			cn.mu.Lock()
			if f := cn.cancel[string(p.ID)]; f != nil {
				f()
			}
			cn.mu.Unlock()
			logf("%-8s cancel id=%s (waiter gone: Esc/Ctrl-C/TaskStop/exit)", cn.agent, p.ID)
			continue
		}
		if m.Method == "hook" || m.Method == "hello" || m.Method == "ping" {
			br.handleQuick(cn, m)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		cn.mu.Lock()
		cn.cancel[string(m.ID)] = cancel
		cn.mu.Unlock()
		go func(m wire.Msg) {
			defer func() { cn.mu.Lock(); delete(cn.cancel, string(m.ID)); cn.mu.Unlock(); cancel() }()
			res, err := br.handleTool(ctx, cn, m)
			resp := wire.Msg{ID: m.ID}
			if err != nil {
				resp.Error = &wire.Error{Code: -32000, Message: err.Error()}
			} else {
				resp.Result = wire.MustJSON(res)
			}
			if len(m.ID) > 0 {
				if err := cn.w.Send(resp); err != nil {
					logf("%-8s write result id=%s failed: %v", cn.agent, m.ID, err)
					if r, ok := res.(map[string]any); ok && m.Method == "a2a_send_task" && r["status"] == "completed" {
						br.mu.Lock()
						t := br.tasks[r["task_id"].(string)]
						t.ReplyVia = ""
						br.mu.Unlock()
						br.queueReplyTyped(t) // the waiter vanished as we answered: fall back to typing
					}
				}
			}
		}(m)
	}
}

func (br *broker) handleQuick(cn *conn, m wire.Msg) {
	var reply any = struct{}{}
	switch m.Method {
	case "hello":
		reply = map[string]any{"agent": cn.agent, "proto": 1}
	case "ping":
		reply = wire.PingResult{Agent: cn.agent, HostRecvNs: time.Now().UnixNano()}
	case "hook":
		var p wire.HookParams
		json.Unmarshal(m.Params, &p)
		br.mu.Lock()
		a := br.agents[cn.agent]
		tr := br.transition(a, p.Event, p.Input)
		st := a.combined()
		if p.Event == "SessionStart" && !p.Replayed {
			reply = wire.HookResult{Stdout: br.brief(a)}
		}
		br.onHook(a, p.Event, p.Input)
		br.mu.Unlock()
		rec := map[string]any{"t": time.Now().Format(time.RFC3339Nano), "agent": cn.agent, "event": p.Event, "replayed": p.Replayed, "input": p.Input}
		bs, _ := json.Marshal(rec)
		br.mu.Lock()
		br.evLog.Write(append(bs, '\n'))
		br.mu.Unlock()
		if tr != "" || p.Event == "SessionStart" || p.Event == "UserPromptSubmit" || p.Event == "StopFailure" {
			logf("%-8s hook %-17s %-22s => %s %s", cn.agent, p.Event, tr, st, hookDetail(p.Event, p.Input))
		}
	}
	if len(m.ID) > 0 {
		cn.w.Send(wire.Msg{ID: m.ID, Result: wire.MustJSON(reply)})
	}
}

func hookDetail(event string, input json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	var parts []string
	for _, k := range []string{"source", "reason", "notification_type", "tool_name", "error"} {
		if v, ok := m[k]; ok && v != nil {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	if bt, ok := m["background_tasks"].([]any); ok && len(bt) > 0 {
		parts = append(parts, fmt.Sprintf("background_tasks=%d", len(bt)))
	}
	if p, ok := m["prompt"].(string); ok {
		p = strings.ReplaceAll(p, "\n", "⏎")
		if len(p) > 100 {
			p = p[:100] + "…"
		}
		parts = append(parts, fmt.Sprintf("prompt=%q", p))
	}
	return strings.Join(parts, " ")
}

// onHook: confirm typed deliveries (UserPromptSubmit carrying our header) → task working.
func (br *broker) onHook(a *agent, event string, input json.RawMessage) {
	if event != "UserPromptSubmit" {
		return
	}
	var in struct {
		Prompt string `json:"prompt"`
	}
	json.Unmarshal(input, &in)
	for _, t := range br.tasks {
		if t.To == a.Name && t.Status == "delivered" && strings.Contains(in.Prompt, "· task "+t.ID+"]") {
			t.Status = "working"
			t.ConfirmedAt = time.Now()
			br.logTask(t, "confirmed")
			logf("task %s confirmed in %s (UserPromptSubmit carries the header)", t.ID, a.Name)
		}
	}
}

// ---------------------------------------------------------------- tools

func (br *broker) handleTool(ctx context.Context, cn *conn, m wire.Msg) (any, error) {
	switch m.Method {
	case "a2a_list_peers":
		br.mu.Lock()
		defer br.mu.Unlock()
		var out []map[string]any
		for _, p := range br.agents[cn.agent].Peers {
			pa := br.agents[p]
			out = append(out, map[string]any{"name": p, "description": pa.Desc, "state": pa.combined(), "harness": "claude"})
		}
		return out, nil
	case "a2a_send_task":
		return br.sendTask(ctx, cn, m)
	case "a2a_reply":
		var p struct {
			TaskID    string         `json:"task_id"`
			Summary   string         `json:"summary"`
			Artifacts map[string]any `json:"artifacts"`
		}
		json.Unmarshal(m.Params, &p)
		return br.reply(cn.agent, p.TaskID, p.Summary, p.Artifacts)
	case "a2a_get_task":
		var p struct {
			TaskID string `json:"task_id"`
		}
		json.Unmarshal(m.Params, &p)
		br.mu.Lock()
		defer br.mu.Unlock()
		t := br.tasks[p.TaskID]
		if t == nil || (t.From != cn.agent && t.To != cn.agent) {
			return nil, fmt.Errorf("no task %q visible to you", p.TaskID)
		}
		return br.view(t), nil
	case "a2a_check_inbox":
		br.mu.Lock()
		defer br.mu.Unlock()
		var in, out []map[string]any
		ids := make([]string, 0, len(br.tasks))
		for id := range br.tasks {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			t := br.tasks[id]
			if t.To == cn.agent {
				in = append(in, br.view(t))
			}
			if t.From == cn.agent {
				out = append(out, br.view(t))
			}
		}
		return map[string]any{"tasks_for_you": in, "tasks_you_sent": out}, nil
	}
	return nil, fmt.Errorf("unknown method %s", m.Method)
}

func (br *broker) view(t *task) map[string]any {
	v := map[string]any{"task_id": t.ID, "from": t.From, "to": t.To, "status": t.Status, "message": t.Message}
	if t.Status == "completed" {
		v["summary"], v["artifacts"] = t.Summary, t.Artifacts
	} else if a := br.agents[t.To]; a != nil {
		v["peer_state"] = a.liveLine()
	}
	return v
}

func (br *broker) sendTask(ctx context.Context, cn *conn, m wire.Msg) (any, error) {
	var p struct {
		Peer      string `json:"peer"`
		Message   string `json:"message"`
		Wait      *bool  `json:"wait"`
		TimeoutS  *int   `json:"timeout_s"`
		ToolUseID any    `json:"tool_use_id"`
	}
	json.Unmarshal(m.Params, &p)
	wait := p.Wait == nil || *p.Wait
	timeout := 1800 * time.Second
	if p.TimeoutS != nil && *p.TimeoutS > 0 {
		timeout = time.Duration(*p.TimeoutS) * time.Second
	}
	if timeout > time.Hour {
		timeout = time.Hour
	}
	if *maxWait > 0 && timeout > *maxWait {
		timeout = *maxWait
	}
	br.mu.Lock()
	from := br.agents[cn.agent]
	ok := false
	for _, x := range from.Peers {
		ok = ok || x == p.Peer
	}
	if !ok {
		br.mu.Unlock()
		return nil, fmt.Errorf("unknown peer %q; your peers: %s", p.Peer, strings.Join(from.Peers, ", "))
	}
	if strings.TrimSpace(p.Message) == "" {
		br.mu.Unlock()
		return nil, errors.New("message is empty")
	}
	br.nTask++
	t := &task{ID: fmt.Sprintf("t-%d", br.nTask), From: cn.agent, To: p.Peer, Message: p.Message, Status: "queued",
		Created: time.Now(), ToolUseID: p.ToolUseID, Wait: wait, waiter: make(chan struct{}), waiterLive: wait}
	br.tasks[t.ID] = t
	to := br.agents[p.Peer]
	to.queue = append(to.queue, &delivery{Kind: "task", TaskID: t.ID, From: cn.agent, Body: br.taskBody(t), Queued: time.Now()})
	peerState := to.liveLine()
	br.logTask(t, "created")
	br.mu.Unlock()
	logf("task %s created %s → %s wait=%v timeout=%s toolUseId=%v; %s is %s", t.ID, t.From, t.To, wait, timeout, p.ToolUseID, t.To, peerState)
	logf("task %s message: %q", t.ID, oneLine(p.Message, 300))

	if !wait {
		return map[string]any{"task_id": t.ID, "status": "submitted", "note": "the reply will be delivered to you as a message"}, nil
	}
	start := time.Now()
	prog := func(first bool) {
		br.mu.Lock()
		st := to.liveLine()
		status := t.Status
		br.mu.Unlock()
		msg := fmt.Sprintf("%s: %s · task %s %s · %s", t.To, st, t.ID, status, time.Since(start).Round(time.Second))
		if first {
			msg = fmt.Sprintf("task %s sent to %s (%s)", t.ID, t.To, st)
		}
		cn.w.Send(wire.Msg{Method: "progress", Params: wire.MustJSON(wire.Progress{ID: m.ID, Progress: time.Since(start).Seconds() + 1, Message: msg, TaskID: t.ID})})
		logf("progress → %s (task %s): %s", t.From, t.ID, msg)
	}
	prog(true)
	tick := time.NewTicker(*progEvery)
	defer tick.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case <-t.waiter:
			br.mu.Lock()
			t.ReplyVia = "tool_result"
			res := map[string]any{"task_id": t.ID, "status": "completed", "from": t.To, "summary": t.Summary, "artifacts": t.Artifacts,
				"elapsed_s": int(time.Since(start).Seconds())}
			br.logTask(t, "reply returned in tool result")
			br.mu.Unlock()
			logf("task %s reply returned to %s as the tool result after %s", t.ID, t.From, time.Since(start).Round(time.Second))
			return res, nil
		case <-tick.C:
			prog(false)
		case <-deadline.C:
			br.mu.Lock()
			t.waiterLive = false
			br.mu.Unlock()
			logf("task %s wait capped at %s: returning status=working; the reply will be typed", t.ID, timeout)
			return map[string]any{"task_id": t.ID, "status": "working", "note": fmt.Sprintf("%s is still working on it; the reply will be delivered to you as a message when it's done. Don't poll.", t.To)}, nil
		case <-ctx.Done():
			br.mu.Lock()
			t.waiterLive = false
			done := t.Status == "completed"
			br.mu.Unlock()
			logf("task %s waiter gone (cancel or connection closed) after %s; task continues, reply will be typed", t.ID, time.Since(start).Round(time.Second))
			if done {
				br.queueReplyTyped(t)
			}
			return nil, errors.New("cancelled")
		}
	}
}

func (br *broker) taskBody(t *task) string {
	br2 := "Commit on your current branch."
	if *branchMode == "task" {
		br2 = fmt.Sprintf("Commit on a new git branch named agentyard/%s (git switch -c agentyard/%s) and leave that branch checked out; name the branch in your reply.", t.ID, t.ID)
	}
	return fmt.Sprintf("%s\n\n(agentyard: task %s from %s. Do the work in /workspace. %s When done, call a2a_reply with task_id %q, a summary %s can act on, and artifacts {commit, branch, files, tests}.)",
		t.Message, t.ID, t.From, br2, t.ID, t.From)
}

func (br *broker) reply(caller, id, summary string, artifacts map[string]any) (any, error) {
	br.mu.Lock()
	t := br.tasks[id]
	if t == nil || t.To != caller {
		br.mu.Unlock()
		return nil, fmt.Errorf("no task %q addressed to you", id)
	}
	if t.Status == "completed" {
		br.mu.Unlock()
		return nil, fmt.Errorf("task %s already has a reply", id)
	}
	t.Status, t.Summary, t.Artifacts, t.CompletedAt = "completed", summary, artifacts, time.Now()
	live := t.waiterLive
	br.logTask(t, "replied")
	close(t.waiter)
	br.mu.Unlock()
	logf("task %s replied by %s after %s (waiter live: %v): %q artifacts=%v", id, caller, time.Since(t.Created).Round(time.Second), live, oneLine(summary, 300), artifacts)
	if !live {
		br.queueReplyTyped(t)
	}
	return map[string]any{"ok": true, "task_id": id, "delivered_to": t.From}, nil
}

func (br *broker) queueReplyTyped(t *task) {
	br.mu.Lock()
	defer br.mu.Unlock()
	if t.ReplyVia != "" {
		return
	}
	t.ReplyVia = "typed"
	art, _ := json.Marshal(t.Artifacts)
	body := fmt.Sprintf("%s\nartifacts: %s\n(agentyard: this is %s's reply to your task %s. Continue your work with it.)", t.Summary, art, t.To, t.ID)
	a := br.agents[t.From]
	a.queue = append(a.queue, &delivery{Kind: "reply", TaskID: t.ID, From: t.To, Body: body, Queued: time.Now()})
	logf("task %s reply queued for typed delivery into %s", t.ID, t.From)
}

func oneLine(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", "⏎")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// ---------------------------------------------------------------- delivery

func (br *broker) deliveryLoop(a *agent) {
	for {
		time.Sleep(1500 * time.Millisecond)
		br.mu.Lock()
		if len(a.queue) == 0 {
			br.mu.Unlock()
			continue
		}
		d := a.queue[0]
		d.Attempts++
		badge := !a.badged
		br.mu.Unlock()
		code, why := br.deliverOnce(a, d, badge)
		br.mu.Lock()
		switch code {
		case 0, 2:
			a.queue = a.queue[1:]
			a.badged = false
			if t := br.tasks[d.TaskID]; t != nil && d.Kind == "task" {
				t.Status, t.DeliveredAt = "delivered", time.Now()
				if code == 0 && t.ConfirmedAt.IsZero() {
					t.Status, t.ConfirmedAt = "working", time.Now()
				}
				br.logTask(t, "delivered")
			}
			logf("delivery %s %s → %s: %s after %d attempt(s), %s queued (exit %d)", d.Kind, d.TaskID, a.Name,
				map[int]string{0: "DELIVERED+confirmed", 2: "SENT, NOT CONFIRMED"}[code], d.Attempts, time.Since(d.Queued).Round(time.Second), code)
		default:
			if why != d.LastWhy {
				logf("delivery %s %s → %s held (attempt %d): %s", d.Kind, d.TaskID, a.Name, d.Attempts, why)
				d.LastWhy = why
			}
			if strings.Contains(why, "input box") {
				a.badged = true
			}
		}
		br.mu.Unlock()
	}
}

func (br *broker) deliverOnce(a *agent, d *delivery, badge bool) (int, string) {
	blk, _ := os.ReadFile(filepath.Join(skDir, a.Name+".block"))
	block := strings.TrimSpace(string(blk))
	if block == "" {
		return 3, "no agent block recorded"
	}
	if a.exited {
		return 3, "agent block exited (stopped)"
	}
	kind := "a2a"
	if d.Kind == "reply" {
		kind = "a2a reply"
	}
	cmd := exec.Command(filepath.Join(skelDir, "scripts", "deliver.sh"), "-s", a.Session, "-b", block, "-f", d.From, "-t", d.TaskID, "-k", kind, "-p", "auto", d.Body)
	cmd.Env = append(os.Environ(),
		"SM_VM="+a.VM, "SM_AGENT="+a.Name,
		"SM_HOOK_STATE="+filepath.Join(skDir, a.Name+".state"),
		"SM_EVENTS="+filepath.Join(runDir, "events.jsonl"),
		"SM_MAX_INLINE=8000")
	if !badge {
		cmd.Env = append(cmd.Env, "SM_NO_BADGE=1")
	}
	out, _ := cmd.CombinedOutput()
	code := cmd.ProcessState.ExitCode()
	why := strings.TrimSpace(string(out))
	if i := strings.LastIndex(why, "\n"); i >= 0 && code == 75 {
		why = why[i+1:]
	}
	if code == 0 || code == 2 {
		logf("deliver.sh → %s: %s", a.Name, oneLine(why, 400))
	}
	return code, why
}

// ---------------------------------------------------------------- Rex events (OSC 7501, child_exited)

func (br *broker) watchRex(a *agent) {
	// SKELETON FINDING: `rex events -s <label>` binds to the session that label named at start and
	// keeps streaming (nothing) after that session is killed; it never exits. So restart the
	// subscription whenever the agent's block id changes (new session under the same label).
	blockID := func() string {
		b, _ := os.ReadFile(filepath.Join(skDir, a.Name+".block"))
		return strings.TrimSpace(string(b))
	}
	for {
		cur := blockID()
		cmd := exec.Command("rex", "events", "-s", a.Session, "--json")
		out, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			go func() {
				for blockID() == cur {
					time.Sleep(2 * time.Second)
				}
				cmd.Process.Kill()
			}()
			sc := bufio.NewScanner(out)
			sc.Buffer(make([]byte, 64*1024), 4<<20)
			for sc.Scan() {
				br.rexEvent(a, sc.Bytes())
			}
			cmd.Wait()
		}
		time.Sleep(2 * time.Second)
	}
}

func (br *broker) rexEvent(a *agent, line []byte) {
	var ev struct {
		Payload struct {
			Event struct {
				Type    string `json:"type"`
				Payload struct {
					BlockID string          `json:"block_id"`
					Name    string          `json:"name"`
					Payload json.RawMessage `json:"payload"`
				} `json:"payload"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Payload.Event.Type != "block_event" {
		return
	}
	blk, _ := os.ReadFile(filepath.Join(skDir, a.Name+".block"))
	if ev.Payload.Event.Payload.BlockID != strings.TrimSpace(string(blk)) {
		return
	}
	switch ev.Payload.Event.Payload.Name {
	case "program_status_changed":
		var p struct {
			ID     string `json:"id"`
			Record struct {
				State string `json:"state"`
				App   string `json:"app"`
				Msg   string `json:"msg"`
			} `json:"record"`
		}
		json.Unmarshal(ev.Payload.Event.Payload.Payload, &p)
		if p.ID != "" || p.Record.App != "claude-code" {
			return
		}
		br.mu.Lock()
		prev := a.oscState
		a.oscState, a.oscMsg, a.oscAt = p.Record.State, p.Record.Msg, time.Now()
		st := a.combined()
		br.mu.Unlock()
		if prev != p.Record.State {
			logf("%-8s osc  %-8s → %-8s => %s %s", a.Name, prev, p.Record.State, st, oneLine(p.Record.Msg, 80))
		}
		bs, _ := json.Marshal(map[string]any{"t": time.Now().Format(time.RFC3339Nano), "agent": a.Name, "event": "osc7501", "input": p.Record})
		br.mu.Lock()
		br.evLog.Write(append(bs, '\n'))
		br.mu.Unlock()
	case "child_exited":
		br.mu.Lock()
		a.exited = true
		a.writeStateFile()
		br.mu.Unlock()
		logf("%-8s rex child_exited %s => stopped", a.Name, ev.Payload.Event.Payload.Payload)
	}
}

// ---------------------------------------------------------------- control socket (list)

func (br *broker) control(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			sc := bufio.NewScanner(c)
			if !sc.Scan() {
				return
			}
			br.mu.Lock()
			defer br.mu.Unlock()
			switch strings.TrimSpace(sc.Text()) {
			case "list":
				for _, cf := range cfgs {
					a := br.agents[cf.Name]
					rec := map[string]any{"address": a.Name, "name": a.Name, "host": nil, "kind": "project", "state": a.combined(),
						"harness": "claude", "model": "haiku", "inbox": map[string]int{"queued": len(a.queue)}, "vm": a.VM, "rex_session": a.Session,
						"description": a.Desc, "session_id": a.sessionID, "updated_at": a.hookLast.UTC().Format(time.RFC3339)}
					bs, _ := json.Marshal(rec)
					fmt.Fprintln(c, string(bs))
				}
			case "tasks":
				for _, t := range br.tasks {
					bs, _ := json.Marshal(t)
					fmt.Fprintln(c, string(bs))
				}
			}
		}(c)
	}
}

func clientCmd(what string, jsonOut bool) {
	c, err := net.Dial("unix", ctlSock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "broker not running:", err)
		os.Exit(1)
	}
	fmt.Fprintln(c, what)
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		if jsonOut || what != "list" {
			fmt.Println(sc.Text())
			continue
		}
		var r map[string]any
		json.Unmarshal(sc.Bytes(), &r)
		q := r["inbox"].(map[string]any)["queued"]
		fmt.Printf("%s\t%s\t%s\tlocal\t%s\t%v\t%s\n", r["address"], r["kind"], r["state"], r["harness"], q, r["description"])
	}
}

// ---------------------------------------------------------------- main

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "list" || os.Args[1] == "tasks") {
		clientCmd(os.Args[1], len(os.Args) > 2 && os.Args[2] == "--json")
		return
	}
	flag.Parse()
	exe, _ := os.Executable()
	skelDir = filepath.Dir(filepath.Dir(exe)) // skeleton/bin/broker → skeleton
	runDir = filepath.Join(skelDir, "logs", *runName)
	os.MkdirAll(runDir, 0o755)
	os.MkdirAll(sockDir, 0o700)
	os.MkdirAll(skDir, 0o700)
	var err error
	b.evLog, err = os.OpenFile(filepath.Join(runDir, "events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	must(err)
	b.tkLog, err = os.OpenFile(filepath.Join(runDir, "tasks.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	must(err)
	var paths []string
	var lns []net.Listener
	for _, cf := range cfgs {
		a := &agent{agentCfg: cf}
		b.agents[cf.Name] = a
		a.writeStateFile()
		p := filepath.Join(sockDir, cf.Session+".sock")
		ln, err := listen(p)
		must(err)
		lns = append(lns, ln)
		paths = append(paths, p)
		logf("listening %s -> agent %q", p, cf.Name)
		go b.accept(cf.Name, ln)
		go b.watchRex(a)
		go b.deliveryLoop(a)
	}
	cl, err := listen(ctlSock)
	must(err)
	go b.control(cl)
	logf("broker up: run=%s branch-mode=%s max-wait=%s progress=%s logs=%s", *runName, *branchMode, *maxWait, *progEvery, runDir)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	for i, ln := range lns {
		ln.Close()
		os.Remove(paths[i])
	}
	cl.Close()
	os.Remove(ctlSock)
	logf("broker down")
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "broker:", err)
		os.Exit(1)
	}
}
