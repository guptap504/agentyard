package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/sshagent"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/update"
	"github.com/guptap504/agentyard/internal/wire"
)

// Multi-host (PLAN.md §7): the daemon's links to the hosts under hosts:
// in mesh.yaml. It dials the ones with a URL (ssh … agentyard link
// --stdio), takes the ones the other hosts open through its link socket
// (agentyardd-link.sock), and connects the broker to them: tasks for
// name@host go out, tasks from other hosts' agents come in, and each
// side's cards keep the other's list and status current.

// Drivers replace the real drivers (Options.Drivers).
type Drivers struct {
	VM         driver.VM
	Rex        driver.Rex
	Templates  driver.Templates
	Harness    driver.Harness
	VMRex      func(server string) driver.Rex
	LaunchArgv func(argv []string) []string
}

func (dr *Drivers) apply(c *broker.Config) {
	if dr == nil {
		return
	}
	c.VM, c.Rex, c.Templates, c.Harness, c.VMRex, c.LaunchArgv = dr.VM, dr.Rex, dr.Templates, dr.Harness, dr.VMRex, dr.LaunchArgv
}

// LinkOptions tune the links (zero: link's defaults: ping 1 s × 3,
// backoff 100 ms doubling to 30 s).
type LinkOptions struct {
	Keepalive  time.Duration
	Misses     int
	BackoffMax time.Duration
	Dial       link.DialFunc // default ssh
	ChatGone   time.Duration // chat.Config.Gone
}

// markUsed notes in a space's folder that a computer linked, or that the last
// one left, for whoever looks at the spaces there.
func (d *Daemon) markUsed(now bool) {
	if !d.space() {
		return
	}
	linked := d.ctx.Err() == nil && slices.ContainsFunc(d.Links(), func(l control.LinkInfo) bool { return l.Up })
	if !linked && !now {
		return
	}
	if err := config.MarkUsed(d.o.Dir, linked); err != nil {
		d.log.Debug("noting that this folder is in use", "error", err.Error())
	}
}

// startLinks runs the links while the daemon runs, and returns their stop.
// A failure is logged, and the daemon runs on without links.
func (d *Daemon) startLinks(ctx context.Context, db *audit.Log) (stop func()) {
	st, err := link.OpenStore(db.DB())
	if err != nil {
		d.log.Error("links: " + err.Error())
		return func() {}
	}
	msgs, err := bus.Open(filepath.Join(d.o.Dir, "bus"), d.log)
	if err != nil {
		d.log.Error("links: " + err.Error())
		return func() {}
	}
	lo := d.o.Link
	mgr, err := link.New(link.Options{
		Self: func() string { return d.Broker.Mesh().SelfName() },
		ID: func() string {
			id, err := config.ID(d.o.Dir)
			if err != nil {
				d.log.Warn("this computer's id", "error", err.Error())
			}
			return id
		},
		Hosts: func() []config.Host { return d.Broker.Mesh().Hosts },
		Store: st, Bus: msgs, Local: &linkLocal{d: d}, Log: d.log, Dial: lo.Dial,
		Build:     link.Build{ID: update.BuildID(), Version: d.o.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH},
		Keepalive: lo.Keepalive, Misses: lo.Misses, BackoffMax: lo.BackoffMax,
	})
	if err != nil {
		d.log.Error("links: " + err.Error())
		return msgs.Close
	}
	d.links.Store(mgr)
	d.Broker.SetRemote(linkRemote{mgr})
	sock := link.SocketPath(d.o.Dir)
	ln, err := listen.Unix(sock) // ours: we hold the pid lock
	if err != nil {
		d.log.Error("links: the link socket: " + err.Error())
		return msgs.Close
	}
	lctx, cancel := context.WithCancel(ctx)
	go mgr.Serve(lctx, ln)
	ended := make(chan struct{})
	go func() { mgr.Run(lctx); close(ended) }()
	// Our cards follow our agents' live state, and mesh.yaml (peers decide
	// what each host sees): changes go out as they happen.
	stopSub := d.Broker.Subscribe(func(addr string, _ registry.Live) {
		if !strings.Contains(addr, "@") {
			mgr.CardsChanged()
		}
	})
	// Our agents' start steps go to the host that owns them (it dials us),
	// so its app shows a start here as it shows its own; so do their
	// canvas writes and the cues that their tabs or tab state changed, so
	// that its app shows the change.
	steps, stopSteps := d.SubscribeEvents(nil)
	go func() {
		for {
			select {
			case <-lctx.Done():
				return
			case e := <-steps:
				if !forOwner(e) {
					continue
				}
				sp := link.StepParams{
					Agent: e.Agent, Time: e.Time, Op: string(e.Op), Step: e.Step, Status: string(e.Status),
					Msg: e.Msg, ElapsedMS: e.Elapsed.Milliseconds(),
					Hint: e.Str(progress.DetailHint), Reason: e.Str("reason"),
				}
				if e.Bytes != nil {
					sp.Bytes = &link.StepBytes{Done: e.Bytes.Done, Total: e.Bytes.Total}
				}
				mgr.SendSteps(sp)
			}
		}
	}()
	go func() {
		t := time.NewTicker(meshEvery)
		defer t.Stop()
		for {
			select {
			case <-lctx.Done():
				return
			case <-t.C:
				mgr.CardsChanged()
			}
		}
	}()
	if d.space() {
		go func() {
			t := time.NewTicker(config.UseEvery)
			defer t.Stop()
			for {
				select {
				case <-lctx.Done():
					return
				case <-t.C:
					d.markUsed(false)
				}
			}
		}()
	}
	if hosts := d.Broker.Mesh().Hosts; len(hosts) > 0 {
		var names []string
		for _, h := range hosts {
			names = append(names, h.Name)
		}
		d.log.Info("links: "+strings.Join(names, ", "), "self", d.Broker.Mesh().SelfName(), "host_id", mgr.HostID(), "socket", sock)
	}
	return func() {
		stopSub()
		stopSteps()
		cancel()
		ln.Close()
		os.Remove(sock)
		<-ended
		msgs.Close()
		if _, linked := config.LastUsed(d.o.Dir, time.Now()); linked {
			d.markUsed(true) // not any more
		}
	}
}

// forOwner says whether one of our agents' events goes to the host that
// owns it: a start step (not build output), a canvas write, a result, or the cue
// that its tabs or what shows on them changed. Never our ports news or
// the cue that our forwards changed: the owner keeps its own (ports.go).
func forOwner(e progress.Event) bool {
	switch {
	case e.Agent == "" || strings.Contains(e.Agent, "@"):
		return false
	case e.Op == progress.OpCanvas || e.Op == progress.OpResult || e.Op == progress.OpSchedule || e.Step == progress.StepTabsChanged || e.Step == progress.StepTabState:
		return true
	}
	return e.Spawn() && !e.Verbose()
}

// Links is every link, for agentyard status (control.Linker).
func (d *Daemon) Links() []control.LinkInfo {
	mgr := d.links.Load()
	if mgr == nil {
		return nil
	}
	var out []control.LinkInfo
	self := d.Broker.Mesh().SelfName()
	for _, s := range mgr.Status() {
		out = append(out, control.LinkInfo{
			Host: s.Host, URL: s.URL, Dials: s.Dials, Up: s.Up, Since: s.Since, Direction: s.Direction,
			RTTMs: float64(s.RTT.Microseconds()) / 1000, Outbox: s.Outbox, Oldest: s.Oldest, LastError: s.LastError,
			HostID: s.HostID, Sessions: s.Sessions, Resends: s.Resends, Self: self,
			Build: s.Build.ID, Version: s.Build.Version, Platform: s.Build.Platform,
		})
	}
	return out
}

var _ control.Linker = (*Daemon)(nil)

// remoteAgent says whether addr is an agent on another host in the mesh,
// and which host.
func (d *Daemon) remoteAgent(addr string) (host, name string, ok bool) {
	a, err := config.ParseAddress(addr)
	if err != nil || a.Host == "" {
		return "", "", false
	}
	m := d.Broker.Mesh()
	if m.ProjectAt(a.Main()) == nil {
		return "", "", false
	}
	return a.Host, a.There(), true
}

// control asks host's daemon to act on one of its agents (open, shell).
func (d *Daemon) control(ctx context.Context, host, method string, params, result any) error {
	mgr := d.links.Load()
	if mgr == nil {
		return errors.New("this daemon has no links to other hosts")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	switch method {
	case control.MethodTabState, control.MethodFileStat, control.MethodFileList, control.MethodFileRead, control.MethodFilePart, control.MethodFileNames, control.MethodFileSearch, control.MethodKeys, control.MethodPrompt, control.MethodHeld, control.MethodChatStand, control.MethodGitStatus, control.MethodGitDiff, control.MethodSignIn, control.MethodCheck, control.MethodResults, control.MethodSchedules, control.MethodHarnesses, control.MethodConnectors, control.MethodMachineShells:
		// On every tab's change; an open file's stat, every second or two;
		// and your keys, a few times a second while you type, as a search.
		d.log.Debug("links: asking "+host+" to "+method, "host", host)
	default:
		d.log.Info("links: asking "+host+" to "+method, "host", host)
	}
	res, err := mgr.Control(ctx, host, link.ControlParams{Method: method, Params: raw})
	if errors.Is(err, link.ErrClosed) {
		return fmt.Errorf("the link to %s went down before it answered, so it may have done this or not: try again once it's back (%w)", host, err)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	if result == nil { // an answer that says nothing but that it's done
		return nil
	}
	return json.Unmarshal(res, result)
}

// farError is what another host answered about one of its agents, as it reads
// here.
type farError struct {
	error
	msg string
}

func (e farError) Error() string { return e.msg }
func (e farError) Unwrap() error { return e.error }

// controlAgent is control for one of host's agents: its error reads as one
// about an agent here does, with name@host and which machine it means. A link
// that's down is told as control tells it.
func (d *Daemon) controlAgent(ctx context.Context, host, name, method string, params, result any) error {
	return ofAgent(d.control(ctx, host, method, params, result), host, name)
}

func ofAgent(err error, host, name string) error {
	if err == nil || errors.Is(err, link.ErrClosed) {
		return err
	}
	msg := broker.OnHost(strings.TrimPrefix(err.Error(), host+": "), name, host)
	if !strings.HasPrefix(msg, name+"@"+host) {
		msg = host + ": " + msg
	}
	return farError{err, msg}
}

// SendFromUser is a task from you: to one of this host's agents, or to
// one on a host this daemon dials, whose daemon takes it as from its
// user (the link takes control calls only from the host that dials in).
// The task lives on that host: its id here is that host's with @host
// (t-4@devbox), which TaskDetail reads there.
func (d *Daemon) SendFromUser(to, message string) (wire.Task, error) {
	host, name, ok := d.remoteAgent(to)
	if !ok {
		return d.Broker.SendFromUser(to, message)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var t wire.Task
	if err := d.control(ctx, host, "send", control.SendParams{To: name, Message: message}, &t); err != nil {
		if strings.Contains(err.Error(), "unknown control method") {
			return wire.Task{}, fmt.Errorf("%s's agentyard is older than this one and takes no tasks from here: update it in Machines (or agentyard host add %s again)", host, host)
		}
		return wire.Task{}, err
	}
	t.TaskID, t.To = t.TaskID+"@"+host, to
	return t, nil
}

// TaskDetail is a task in full: one of this host's, or (t-4@devbox) one
// you sent to an agent on a host this daemon dials.
func (d *Daemon) TaskDetail(id string) (wire.Task, error) {
	tid, host, remote := strings.Cut(id, "@")
	if !remote || d.Broker.Mesh().Host(host) == nil {
		return d.Broker.TaskDetail(id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var t wire.Task
	if err := d.control(ctx, host, "task", control.TaskParams{TaskID: tid}, &t); err != nil {
		return wire.Task{}, err
	}
	t.TaskID = id
	t.PeerState, t.Error = broker.OnHost(t.PeerState, t.To, host), broker.OnHost(t.Error, t.To, host)
	if t.To != "" && !strings.Contains(t.To, "@") {
		t.To += "@" + host
	}
	return t, nil
}

// SendNow types a queued message in now (broker.SendNow): here, or on the
// machine that queues it, that of the agent it's for.
func (d *Daemon) SendNow(ctx context.Context, id string) (string, error) {
	tid, host, remote := strings.Cut(id, "@") // one you sent there yourself
	if remote = remote && d.Broker.Mesh().Host(host) != nil; !remote {
		if host, tid, remote = d.Broker.QueuedAfar(id); !remote {
			return d.Broker.SendNow(id)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var r control.SentNow
	err := d.control(ctx, host, control.MethodSendNow, control.TaskParams{TaskID: tid}, &r)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return "", fmt.Errorf("%s's agentyard is older than this one and can't be told to send it now: update it in Machines", host)
	}
	return r.Note, err
}

// checkFar asks host for a project's check. It answers at once: a check that
// takes a while is asked for again.
func (d *Daemon) checkFar(ctx context.Context, host string, ask broker.FarCheck) (broker.FarChecked, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var r broker.FarChecked
	if h := d.Broker.Mesh().Host(host); h == nil || h.URL == "" {
		return r, fmt.Errorf("%w: %s dials this machine, and only the one that dials may ask", broker.ErrNoFarCheck, host)
	}
	err := d.control(ctx, host, control.MethodCheck, ask, &r)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return r, fmt.Errorf("%w: the agentyard on %s is older than this one", broker.ErrNoFarCheck, host)
	}
	return r, err
}

// openRemote is agentyard open for an agent on another host: its daemon
// opens the session there, on that host's Rex server.
func (d *Daemon) openRemote(ctx context.Context, host, name string, start bool) (control.OpenResult, error) {
	var res control.OpenResult
	if start {
		if err := d.upRemote(ctx, host, name); err != nil {
			return res, err
		}
	}
	if err := d.controlAgent(ctx, host, name, "open", control.AgentParams{Agent: name, Running: !start}, &res); err != nil {
		return res, d.whyNot(ctx, host, name, err)
	} else if res.NotRunning {
		return res, nil
	}
	res.RemoteHost, res.Started = host, false // its start's progress is on its host
	if h := d.Broker.Mesh().Host(host); h != nil {
		res.RemoteURL = h.URL
	}
	return res, nil
}

// whyNot is err, or why name's start on host failed where err doesn't say: an
// older agentyard there only says that it took too long.
func (d *Daemon) whyNot(ctx context.Context, host, name string, err error) error {
	addr := name + "@" + host
	if live, _ := d.Live(ctx); strings.Contains(err.Error(), " didn't start within ") {
		if l := live[addr]; l.State == state.Error && l.StartError != "" {
			return farError{err, addr + ": start failed: " + l.StartError}
		}
	}
	return err
}

// upRemote starts name on host if it's stopped, before a call that would
// start it there: said as an agent's, since an agentyard from before
// repo_spec takes a start of its user's as a yes to all the repo spec asks
// for. Here the user says yes with RepoAnswer only.
func (d *Daemon) upRemote(ctx context.Context, host, name string) error {
	return d.controlAgent(ctx, host, name, "up", control.AgentsParams{Agents: []string{name}, By: control.ByAgent}, &control.AgentsResult{})
}

// RepoSpec is what agent's repo spec asks for beyond what the user
// approved: here, or as its own host's daemon says.
func (d *Daemon) RepoSpec(ctx context.Context, agent string) (spec.RepoReview, error) {
	return d.repoAsk(ctx, control.MethodRepoSpec, control.RepoAnswerParams{Agent: agent})
}

// RepoAnswer is the user's yes or no to it.
func (d *Daemon) RepoAnswer(ctx context.Context, p control.RepoAnswerParams) (spec.RepoReview, error) {
	return d.repoAsk(ctx, control.MethodRepoAnswer, p)
}

func (d *Daemon) repoAsk(ctx context.Context, method string, p control.RepoAnswerParams) (spec.RepoReview, error) {
	addr := p.Agent
	host, name, ok := d.remoteAgent(addr)
	switch {
	case !ok && method == control.MethodRepoSpec:
		return d.Broker.RepoReview(addr)
	case !ok:
		d.log.Info("the user answers what "+addr+"'s repo spec asks for", "agent", addr, "allow", p.Allow)
		r, err := d.Broker.AnswerRepo(addr, p.Allow, p.Shown)
		d.ensureLogins(d.local()) // it may be another harness's now
		return r, err
	}
	p.Agent = name
	var r spec.RepoReview
	err := d.control(ctx, host, method, p, &r)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		if method == control.MethodRepoSpec {
			return spec.RepoReview{Agent: addr, Older: true}, nil
		}
		return r, fmt.Errorf("%s's agentyard is older than this one and can't take your answer: update it in Machines (or agentyard host add %s again)", host, host)
	}
	r.Agent = addr
	return r, err
}

func (d *Daemon) tabsRemote(ctx context.Context, host string, p control.TabsParams, out any) error {
	if p.Action == control.TabOpen {
		if err := d.upRemote(ctx, host, p.Agent); err != nil {
			return err
		}
	}
	err := d.controlAgent(ctx, host, p.Agent, "tabs", p, out)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return fmt.Errorf("%s's agentyard is older than this one, so its tabs can't be reached from here: update it in Machines (or agentyard host add %s again)", host, host)
	}
	return err
}

func (d *Daemon) shellRemote(ctx context.Context, host, name string, p control.ShellParams) (control.ShellResult, error) {
	var res control.ShellResult
	p.Agent = name
	if !p.Host { // its shell there needs no agent
		if err := d.upRemote(ctx, host, name); err != nil {
			return res, err
		}
	}
	if err := d.controlAgent(ctx, host, name, "shell", p, &res); err != nil {
		return res, d.whyNot(ctx, host, name, err)
	}
	res.RemoteHost, res.Started = host, false
	if h := d.Broker.Mesh().Host(host); h != nil {
		res.RemoteURL = h.URL
	}
	return res, nil
}

// linkRemote is the link as the broker sees it.
type linkRemote struct{ m *link.Manager }

func (r linkRemote) SendTask(host string, t broker.RemoteTask) error {
	return r.m.SendTask(host, link.TaskParams{TaskID: t.ID, From: t.From, To: t.To, Text: t.Message,
		Trace: link.Trace{Local: t.Trace}, Hop: t.Hop, TraceTasks: t.TraceTasks, ToolUseID: t.ToolUseID, Created: t.Created})
}

func (r linkRemote) SendCancel(host, taskID, why string) error {
	return r.m.SendCancel(host, taskID, why)
}

func (r linkRemote) SendReply(host string, p broker.RemoteReply) error {
	return r.m.SendReply(host, link.ReplyParams{TaskID: p.TaskID, RemoteID: p.RemoteID, Status: p.Status, Summary: p.Summary,
		Artifacts: p.Artifacts, Error: p.Error, TraceTasks: p.TraceTasks})
}

func (r linkRemote) SendKill(host, trace string) error { return r.m.SendKill(host, trace) }

func (r linkRemote) SendProgress(host, taskID, status, msg string) bool {
	return r.m.SendProgress(host, link.ProgressParams{TaskID: taskID, Status: status, Message: msg})
}

// linkLocal is the daemon as the link sees it.
type linkLocal struct{ d *Daemon }

func (l *linkLocal) Task(host string, p link.TaskParams) (link.TaskAck, error) {
	l.d.ReloadConfig() // a peer just added on this side applies at once
	id, status, err := l.d.Broker.RemoteTask(host, broker.RemoteTask{ID: p.TaskID, From: p.From, To: p.To, Message: p.Text,
		Trace: p.Trace.Local, Hop: p.Hop, TraceTasks: p.TraceTasks, ToolUseID: p.ToolUseID, Created: p.Created})
	if err != nil {
		l.d.log.Warn("links: refused a task from "+host, "host", host, "from", p.From, "to", p.To, "their_task", p.TaskID, "error", err.Error())
		return link.TaskAck{}, err
	}
	l.d.log.Info("links: task from "+p.From+"@"+host+" for "+p.To, "host", host, "task", id, "their_task", p.TaskID, "trace", p.Trace.Local, "hop", p.Hop)
	return link.TaskAck{TaskID: id, Status: status}, nil
}

func (l *linkLocal) Cancel(host string, p link.CancelParams) error {
	return l.d.Broker.RemoteCancel(host, p.TaskID, p.Why)
}

func (l *linkLocal) Reply(host string, p link.ReplyParams) error {
	err := l.d.Broker.RemoteReply(host, broker.RemoteReply{TaskID: p.TaskID, RemoteID: p.RemoteID, Status: p.Status, Summary: p.Summary,
		Artifacts: p.Artifacts, Error: p.Error, TraceTasks: p.TraceTasks})
	if err == nil {
		l.d.log.Info("links: "+p.Status+" from "+host, "host", host, "task", p.TaskID, "their_task", p.RemoteID)
	}
	return err
}

func (l *linkLocal) Kill(host string, p link.KillParams) error {
	l.d.log.Warn("links: "+host+" killed trace "+p.Trace.Local, "host", host, "trace", p.Trace.Local)
	return l.d.Broker.RemoteKill(host, p.Trace.Local)
}

func (l *linkLocal) Progress(host string, p link.ProgressParams) {
	l.d.Broker.RemoteProgress(host, p.TaskID, p.Status, p.Message)
}

// Step is a start step of one of our agents on host, from that host's
// daemon: it joins this daemon's progress as name@host.
func (l *linkLocal) Step(host string, p link.StepParams) {
	if p.Agent == "" || strings.Contains(p.Agent, "@") || l.d.hub == nil {
		return
	}
	if l.d.Broker.Mesh().ProjectAt(config.Address{Name: config.MainOf(p.Agent), Host: host}) == nil {
		return // not one of ours there
	}
	e := progress.Event{
		Time: p.Time, Agent: p.Agent + "@" + host, Op: progress.Op(p.Op), Step: p.Step,
		Status: progress.Status(p.Status), Msg: broker.OnHost(p.Msg, p.Agent, host), Elapsed: time.Duration(p.ElapsedMS) * time.Millisecond,
	}
	for k, v := range map[string]string{progress.DetailHint: broker.OnHost(p.Hint, p.Agent, host), "reason": p.Reason} {
		if v != "" {
			if e.Detail == nil {
				e.Detail = map[string]any{}
			}
			e.Detail[k] = v
		}
	}
	if p.Bytes != nil {
		e.Bytes = &progress.Bytes{Done: p.Bytes.Done, Total: p.Bytes.Total}
	}
	l.d.hub.Emit(e)
}

// Control is the dialing host's user opening one of our agents' sessions,
// or a shell in it: the same as agentyard open and shell here.
func (l *linkLocal) Control(ctx context.Context, host string, p link.ControlParams) (any, error) {
	// As the control socket does: act on mesh.yaml as it is now, not as the
	// last watch saw it, so an agent just added there can be opened at once.
	l.d.ReloadConfig()
	defer func() {
		if p.Method == "manage" {
			l.d.ReloadConfig() // what it changed is in effect when the answer arrives
		}
	}()
	switch p.Method {
	case "open":
		var ap control.AgentParams
		if err := json.Unmarshal(p.Params, &ap); err != nil {
			return nil, err
		}
		l.d.log.Info("links: "+host+" opens "+ap.Agent, "host", host)
		res, err := l.d.open(ctx, ap.Agent, !ap.Running)
		if err == nil && res.RexServer == "" {
			res.RexServer = l.d.rexEndpoint(ctx) // for its app to reach, over ssh
		}
		return res, err
	case "shell":
		var sp control.ShellParams
		if err := json.Unmarshal(p.Params, &sp); err != nil {
			return nil, err
		}
		l.d.log.Info("links: "+host+" opens a shell in "+sp.Agent, "host", host, "mac_shell", sp.Host)
		res, err := l.d.Shell(ctx, sp)
		if err == nil && res.RexServer == "" {
			res.RexServer = l.d.rexEndpoint(ctx)
		}
		return res, err
	case "tabs":
		var tp control.TabsParams
		if err := json.Unmarshal(p.Params, &tp); err != nil {
			return nil, err
		}
		if strings.Contains(tp.Agent, "@") {
			return nil, errors.New("tabs from another host name an agent of this one")
		}
		l.d.log.Info("links: "+host+" asks to "+tp.Action+" a tab of "+tp.Agent, "host", host, "by", tp.By)
		return l.d.Tabs(ctx, tp)
	case control.MethodSchedules:
		return l.d.schedulesFromLink(p.Params)
	case control.MethodResults:
		return l.d.resultsFromLink(ctx, p.Params)
	case control.MethodMachineShells:
		return l.d.shellsFromLink(ctx, host, p.Params)
	case "canvas":
		return l.d.canvasFromLink(ctx, host, p.Params)
	case control.MethodFileList, control.MethodFileRead, control.MethodFileWrite, control.MethodFileStat, control.MethodFilePart, control.MethodFileNames:
		return l.d.filesFromLink(ctx, host, p.Method, p.Params)
	case control.MethodFileSearch:
		return l.d.searchFromLink(ctx, host, p.Params)
	case control.MethodKeys:
		return l.d.keysFromLink(p.Params)
	case control.MethodPrompt, control.MethodAnswerPrompt:
		return l.d.promptFromLink(ctx, host, p.Method, p.Params)
	case control.MethodHeld, control.MethodDecide, control.MethodInterrupt, control.MethodChatStand:
		return l.d.chatFromLink(ctx, host, p.Method, p.Params)
	case control.MethodGitStatus, control.MethodGitDiff, control.MethodGitDo:
		return l.d.gitFromLink(ctx, host, p.Method, p.Params)
	case control.MethodTabState:
		var ap control.AgentParams
		if err := json.Unmarshal(p.Params, &ap); err != nil {
			return nil, err
		}
		if strings.Contains(ap.Agent, "@") {
			return nil, errors.New("tab state from another host names an agent of this one")
		}
		return l.d.Broker.TabState(ctx, ap.Agent)
	case "port_endpoint":
		return l.d.portEndpoint(ctx, host, p.Params)
	case "machine":
		mi, err := l.d.Machine(ctx, control.MachineParams{})
		mi.LoginsOf = l.d.loginsOf(host)
		return notTheirs(mi), err
	case control.ManageUseLogins:
		return struct{}{}, l.d.useLogins(host)
	case control.MethodVersions, control.MethodUseVersion, control.MethodInstallVersion, control.MethodRemoveVersion:
		var vp control.VersionsParams
		if err := json.Unmarshal(p.Params, &vp); err != nil {
			return nil, err
		}
		vp.Host = ""
		if ofBrowser(vp.Harness) && (p.Method == control.MethodInstallVersion || p.Method == control.MethodRemoveVersion) {
			return nil, errNotYourBrowser
		}
		switch p.Method {
		case control.MethodUseVersion:
			return struct{}{}, l.d.UseVersion(ctx, vp)
		case control.MethodInstallVersion:
			return struct{}{}, l.d.InstallVersion(ctx, vp)
		case control.MethodRemoveVersion:
			return struct{}{}, l.d.RemoveVersion(ctx, vp)
		}
		return struct{}{}, l.d.CheckVersions(ctx, vp)
	case control.MethodHarnesses:
		var hp control.HarnessesParams
		if err := json.Unmarshal(p.Params, &hp); err != nil {
			return nil, err
		}
		if hp.Host = ""; hp.Action == control.HarnessesEverywhere {
			return nil, errors.New("that's for the computer you're at to do")
		}
		return l.d.Harnesses(ctx, hp)
	case control.MethodConnectors:
		var cp control.ConnectorsParams
		if err := json.Unmarshal(p.Params, &cp); err != nil {
			return nil, err
		}
		if cp.Host = ""; cp.Action == control.ConnectorsEverywhere {
			return nil, errors.New("that's for the computer you're at to do")
		}
		cp.Linked = true
		return l.d.Connectors(ctx, cp)
	case control.MethodModels:
		var mp control.ModelsParams
		if err := json.Unmarshal(p.Params, &mp); err != nil {
			return nil, err
		}
		return l.d.Models(ctx, control.ModelsParams{Harness: mp.Harness})
	case "up":
		var ap control.AgentsParams
		if err := json.Unmarshal(p.Params, &ap); err != nil {
			return nil, err
		}
		if len(ap.Agents) == 0 || slices.ContainsFunc(ap.Agents, func(a string) bool { return strings.Contains(a, "@") }) {
			return nil, errors.New("up from another host names agents of this one")
		}
		l.d.log.Info("links: "+host+" starts "+strings.Join(ap.Agents, ", "), "host", host, "by", ap.By)
		if ap.By != "" {
			for _, a := range ap.Agents {
				l.d.Broker.MarkAgentAsk(a)
				defer l.d.Broker.TakeAgentAsk(a)
			}
		}
		res, err := l.d.Up(ctx, ap.Agents)
		return control.AgentsResult{Agents: res}, err
	case control.MethodSignIn:
		var sp control.SignInParams
		if err := json.Unmarshal(p.Params, &sp); err != nil {
			return nil, err
		}
		if strings.Contains(sp.Agent, "@") || sp.Host != "" {
			return nil, errors.New("a sign-in asked for from another host is on this one")
		}
		sp.Remote = true
		if sp.Action == control.SignInStart {
			l.d.log.Info("links: "+host+"'s user signs in here", "host", host, "harness", sp.Harness, "agent", sp.Agent)
		}
		return l.d.signIn(ctx, sp)
	case control.MethodRepoSpec, control.MethodRepoAnswer:
		var rp control.RepoAnswerParams
		if err := json.Unmarshal(p.Params, &rp); err != nil {
			return nil, err
		}
		if strings.Contains(rp.Agent, "@") {
			return nil, errors.New("a repo spec asked about from another host is one of this one's agents'")
		}
		if p.Method == control.MethodRepoSpec {
			return l.d.RepoSpec(ctx, rp.Agent)
		}
		l.d.log.Info("links: "+host+"'s user answers what "+rp.Agent+"'s repo spec asks for", "host", host, "allow", rp.Allow)
		return l.d.RepoAnswer(ctx, rp)
	case "send":
		var sp control.SendParams
		if err := json.Unmarshal(p.Params, &sp); err != nil {
			return nil, err
		}
		if strings.Contains(sp.To, "@") {
			return nil, errors.New("send from another host names an agent of this one")
		}
		l.d.log.Info("links: "+host+"'s user sends a task to "+sp.To, "host", host)
		return l.d.Broker.SendFromUser(sp.To, sp.Message)
	case "task":
		var tp control.TaskParams
		if err := json.Unmarshal(p.Params, &tp); err != nil {
			return nil, err
		}
		if strings.Contains(tp.TaskID, "@") {
			return nil, errors.New("task from another host names a task of this one")
		}
		return l.d.Broker.TaskDetail(tp.TaskID)
	case control.MethodSendNow:
		var tp control.TaskParams
		if err := json.Unmarshal(p.Params, &tp); err != nil {
			return nil, err
		}
		if strings.Contains(tp.TaskID, "@") {
			return nil, errors.New("send_now from another host names a task of this one")
		}
		l.d.log.Info("links: "+host+"'s user sends "+tp.TaskID+" now", "host", host)
		note, err := l.d.Broker.SendNow(tp.TaskID)
		return control.SentNow{Note: note}, err
	case control.MethodCheck:
		var ask broker.FarCheck
		if err := json.Unmarshal(p.Params, &ask); err != nil {
			return nil, err
		}
		if strings.Contains(ask.Agent, "@") {
			return nil, errors.New("check from another host names an agent of this one")
		}
		return l.d.Broker.CheckForHost(host, ask)
	case "stop", "restart":
		var ap control.AgentParams
		if err := json.Unmarshal(p.Params, &ap); err != nil {
			return nil, err
		}
		if strings.Contains(ap.Agent, "@") {
			return nil, errors.New(p.Method + " from another host names an agent of this one")
		}
		l.d.log.Info("links: "+host+" asks to "+p.Method+" "+ap.Agent, "host", host, "by", ap.By)
		if p.Method == "stop" {
			return struct{}{}, l.d.Stop(ctx, ap.Agent)
		}
		if ap.By != "" {
			return struct{}{}, l.d.Broker.AsAgent(ap.Agent, func() error { return l.d.Restart(ctx, ap.Agent) })
		}
		return struct{}{}, l.d.Restart(ctx, ap.Agent)
	case "manage":
		var mp control.ManageParams
		if err := json.Unmarshal(p.Params, &mp); err != nil {
			return nil, err
		}
		if l.d.o.Manage == nil {
			return nil, fmt.Errorf("%s's agentyard can't manage projects from another machine: update it (Machines, Update)", l.d.Broker.Mesh().SelfName())
		}
		l.d.log.Info("links: "+host+" asks to "+mp.Method, "host", host)
		return l.d.o.Manage(ctx, mp.Method, mp.Params)
	}
	return nil, fmt.Errorf("unknown control method %q", p.Method)
}

// rexEndpoint is where this daemon's Rex server listens ("" if it can't
// say).
func (d *Daemon) rexEndpoint(ctx context.Context) string {
	if d.o.RexServer != "" {
		return d.o.RexServer
	}
	if e, ok := d.rex.(interface {
		Endpoint(context.Context) (string, error)
	}); ok {
		if addr, err := e.Endpoint(ctx); err == nil {
			return addr
		}
	}
	return ""
}

// Manage asks host's daemon to manage its agents for this machine's user
// (control.HostManager): the answer as it sent it.
func (d *Daemon) Manage(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error) {
	if d.Broker.Mesh().Host(host) == nil {
		return nil, fmt.Errorf("mesh.yaml has no host named %s", host)
	}
	var raw json.RawMessage
	ask, p := "manage", any(control.ManageParams{Method: method, Params: params})
	if method == control.ManageUseLogins { // the daemon's own: it depends on who asks
		ask, p = method, struct{}{}
	}
	if err := d.control(ctx, host, ask, p, &raw); err != nil {
		if strings.Contains(err.Error(), "unknown control method") {
			return nil, fmt.Errorf("%s's agentyard is older than this one: update it in Machines (or agentyard host add %s again)", host, host)
		}
		return nil, err
	}
	return raw, nil
}

var _ control.HostManager = (*Daemon)(nil)

func (l *linkLocal) Cards(host string, owner bool) []link.Card {
	var out []link.Card
	at := map[string]int{}
	for _, c := range l.d.Broker.CardsFor(host, owner) {
		lc := link.Card{Name: c.Name, Kind: c.Kind, Description: c.Description, Harness: c.Harness, Model: c.Model, Lifecycle: c.Lifecycle,
			Inbound: c.Inbound, ApprovalRequired: c.ApprovalRequired, Path: c.Path, RexSession: c.RexSession,
			State: string(c.State), StateReason: string(c.Reason), StartError: c.StartError, Held: c.Held, OwnLogin: c.OwnLogin, SignIn: c.SignIn, LoginEnded: c.LoginEnded, Update: c.Update, Stale: c.Stale, UpdatedAt: c.UpdatedAt, Awaits: c.Awaits, Silent: c.Silent, Reserved: c.Reserved, Instances: c.Instances}
		if p := c.Peers; p != nil {
			lc.Peers = &link.CardPeers{From: p.From, To: p.To, Here: p.Here, Owner: p.Owner}
		}
		if c.Inbox != nil {
			lc.Inbox = &link.Inbox{Queued: c.Inbox.Queued, AwaitingAccept: c.Inbox.AwaitingAccept, AwaitingApproval: c.Inbox.AwaitingApproval}
		}
		if c.Task != "" {
			lc.Task = &link.TaskRef{ID: c.Task, OriginHost: c.TaskOrigin, OriginID: c.TaskOriginID}
		}
		if c.Trace != "" {
			lc.Trace = &link.Trace{Local: c.Trace}
		}
		if i, ok := at[config.MainOf(c.Name)]; ok {
			out[i].Subs = append(out[i].Subs, lc)
			continue
		}
		at[c.Name] = len(out)
		out = append(out, lc)
	}
	return out
}

func (l *linkLocal) PeerCards(host string, cards []link.Card) {
	var out []broker.RemoteCard
	var all []link.Card
	for _, c := range cards {
		all = append(all, c)
		for _, s := range c.Subs {
			if config.MainOf(s.Name) == c.Name && s.Name != c.Name {
				all = append(all, s)
			}
		}
	}
	for _, c := range all {
		rc := broker.RemoteCard{Name: c.Name, Kind: c.Kind, Description: c.Description, Harness: c.Harness, Model: c.Model, Lifecycle: c.Lifecycle,
			Inbound: c.Inbound, ApprovalRequired: c.ApprovalRequired, Path: c.Path, RexSession: c.RexSession,
			State: state.State(c.State), Reason: state.Reason(c.StateReason), StartError: broker.OnHost(c.StartError, c.Name, host), Held: c.Held, OwnLogin: c.OwnLogin, SignIn: c.SignIn, LoginEnded: c.LoginEnded, Update: c.Update, Stale: c.Stale, UpdatedAt: c.UpdatedAt, Awaits: c.Awaits, Silent: c.Silent, Reserved: c.Reserved, Instances: c.Instances}
		if p := c.Peers; p != nil {
			rc.Peers = &broker.RemotePeers{From: p.From, To: p.To, Here: p.Here, Owner: p.Owner}
		}
		if c.Inbox != nil {
			rc.Inbox = &registry.Inbox{Queued: c.Inbox.Queued, AwaitingAccept: c.Inbox.AwaitingAccept, AwaitingApproval: c.Inbox.AwaitingApproval}
		}
		if c.Task != nil {
			rc.Task = c.Task.Local
		}
		if c.Trace != nil {
			rc.Trace = c.Trace.Local
		}
		out = append(out, rc)
	}
	l.d.Broker.RemoteCards(host, out)
}

func (l *linkLocal) LinkChanged(host string, up bool) {
	l.d.Broker.RemoteLinkChanged(host, up)
	l.d.markUsed(up)
	if up {
		go l.d.tellAgents()
		l.d.lookAtForwarded() // it may have what agents here wait for
	}
}

func (l *linkLocal) Acked(host, method string, params, result json.RawMessage) {
	if method != link.MethodTask {
		return
	}
	var p link.TaskParams
	var a link.TaskAck
	if json.Unmarshal(params, &p) != nil || json.Unmarshal(result, &a) != nil {
		return
	}
	l.d.Broker.RemoteAcked(host, p.TaskID, a.TaskID)
}

func (l *linkLocal) Failed(host, method string, params json.RawMessage, e *wire.Error) {
	if method != link.MethodTask {
		return // a refused cancel, reply or kill: logged by the link
	}
	var p link.TaskParams
	if json.Unmarshal(params, &p) == nil {
		l.d.Broker.RemoteFailed(host, p.TaskID, e.Message)
	}
}

// Machine says what this machine, or a host it dials, offers agents.
func (d *Daemon) Machine(ctx context.Context, p control.MachineParams) (control.MachineInfo, error) {
	if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
		h := d.Broker.Mesh().Host(p.Host)
		if h == nil {
			return control.MachineInfo{}, fmt.Errorf("mesh.yaml has no host named %s", p.Host)
		}
		var mi control.MachineInfo
		if err := d.control(ctx, p.Host, "machine", control.MachineParams{SSH: p.SSH, SSHHosts: p.SSHHosts}, &mi); err != nil {
			return mi, err
		}
		mi.ForwardLogin, mi.Forwardable = h.ForwardLogin, d.hostLogins(ctx, mi.Harnesses...)
		return mi, nil
	}
	mi := control.MachineInfo{OS: runtime.GOOS, Arch: runtime.GOARCH, AnyLogin: true, Versions: d.HarnessStatus(), Available: d.available(), Harnesses: harness.Offers(runtime.GOOS),
		Isolation: new(d.Broker.Mesh().Defaults.Isolation.V)}
	if p.MacPerms && runtime.GOOS == "darwin" {
		st := d.macPerms(ctx)
		mi.MacPerms = &st
	}
	if p.SSH {
		st := sshagent.Check(ctx, sshagent.Source(), p.SSHHosts, sshagent.KnownHostsFiles(d.Broker.Mesh().Home))
		mi.SSH = &st
	}
	if b, err := sys.ReadAtomic(filepath.Join(d.o.Dir, "runtime", "manifest.json")); err == nil && json.Valid(b) {
		mi.Manifest = b
	}
	mi.Logins = d.hostLogins(ctx)
	if d.space() {
		home := d.Broker.Mesh().Home
		mi.Space = &control.SpaceInfo{ID: config.SpaceID(d.o.Dir), Others: config.SeeSpaces(home, d.o.Dir, time.Now()), Owner: config.HasOwnHome(home)}
	}
	// For an app from before Logins.
	if src := d.ownLogin(harness.DefaultName()); src != nil && !d.space() {
		if lg, err := src.Login(ctx); err == nil {
			mi.DefaultLogin, mi.LoginDetail = true, "token "+creds.ExpiryText(lg.Expires(), time.Now())
		} else {
			mi.LoginDetail = err.Error()
		}
	}
	return mi, nil
}

// Models asks the harness on this machine, or on a host it dials, which
// models it can use (setup.ListModels: the user's own binary and login).
func (d *Daemon) Models(ctx context.Context, p control.ModelsParams) (control.ModelsResult, error) {
	if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
		if d.Broker.Mesh().Host(p.Host) == nil {
			return control.ModelsResult{}, fmt.Errorf("mesh.yaml has no host named %s", p.Host)
		}
		var r control.ModelsResult
		err := d.control(ctx, p.Host, control.MethodModels, control.ModelsParams{Harness: p.Harness}, &r)
		return d.withForwarded(ctx, p, r, err)
	}
	ms, err := setup.ListModels(ctx, setup.Options{Home: d.o.Dir, User: d.o.UserHome}, p.Harness)
	r := control.ModelsResult{Models: []control.ModelInfo{}}
	for _, m := range ms {
		r.Models = append(r.Models, control.ModelInfo{ID: m.ID, Label: m.Label, Detail: m.Detail})
	}
	return r, err
}

var _ control.Messenger = (*Daemon)(nil) // the task list: detail, forget, send
