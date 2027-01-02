package broker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
)

// Up starts a stopped agent with no message (the seam for `agentyard up`).
// A running agent is left alone.
func (b *Broker) Up(addr string) error { return b.UpFor(addr, progress.OpUp) }

// UpFor is Up, reporting its progress under op (`agentyard open` starts a
// stopped agent too).
func (b *Broker) UpFor(addr string, op progress.Op) error { return b.upIf(addr, op, nil) }

// upIf is UpFor, if ok (called with the lock held) still says so.
func (b *Broker) upIf(addr string, op progress.Op, ok func(*agent) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return fmt.Errorf("no local agent %s", addr)
	}
	if a.removed {
		return notStartedAgain(addr)
	}
	if err := b.workerRefusal(a); err != nil {
		return err
	}
	if ok != nil && !ok(a) {
		return nil
	}
	a.stoppedByUser, a.ended = false, false
	if a.stopping() {
		// A stop is cancelling its start: start it again once that's over.
		a.cancelSpawn = cancelUp
		return nil
	}
	if a.m.State(b.clk.Now()) == state.Stopped && !a.spawning {
		b.startedBy(a)
		a.relaunch, a.exiting, a.waiting = true, false, false // a /exit is over once it's stopped
		a.forgetFailure()                                     // a person asked: try now, whatever failed before
		a.secondTry = false
		a.vmReset, a.freshTried, a.reopen = false, false, false
		a.op, a.rep = op, progress.NewReporter(b.sink(), addr, op, b.clk.Now)
		b.kick(a)
	}
	return nil
}

func notStartedAgain(addr string) error {
	return fmt.Errorf("%s was removed from mesh.yaml: it runs until stopped, and isn't started again", addr)
}

// launchWithin is how long Rex has to make an agent's window.
const launchWithin = 30 * time.Second

// startFailed prefixes a failed start's agent.failure.
const startFailed = "start failed: "

// spawnRetry is how long a transiently failed start first waits before
// the next try (spawnBackoff has the rest).
const spawnRetry = 30 * time.Second

// spawn starts a stopped agent (§2.1 spawn sequence), with d's envelope as
// its first prompt (nil: no prompt, as after a Rex restart). It runs
// without the lock; a.spawning keeps other pumps away.
func (b *Broker) spawn(a *agent, d *delivery) {
	b.mu.Lock()
	a.spawning, a.waiting, a.taken = true, false, false
	a.spawns++
	a.launchErr, a.launchExit, a.asks, a.cutShort = "", "", false, false
	if d != nil {
		a.inflight = d
		d.launch = true
	}
	recover := (a.relaunch || (d != nil && d.redeliver)) && !a.renew
	op := a.op
	a.renew, a.used = false, d != nil || recover
	switch {
	case op != "":
	case d != nil && d.redeliver:
		op = progress.OpRecover
	case d != nil:
		op = progress.OpTask
	case a.relaunch:
		op = progress.OpRecover
	default:
		op = progress.OpUp
	}
	rep := b.reporter(a, op)
	a.rep, a.ready, a.launched, a.sessionAt, a.readyFirst = nil, nil, false, time.Time{}, ""
	if d != nil && d.task != nil {
		a.readyFirst = d.kind + " " + d.task.ID
		if d.kind == kindTask {
			a.readyFirst = "task " + d.task.ID
		}
	}
	// Its own context: a stop, restart or start asked for meanwhile
	// cancels it (cancelStart), and the driver calls end with it.
	ctx, hung := context.WithCancelCause(b.ctx)
	cancel := func() { hung(nil) }
	a.spawnCancel, a.cancelSpawn = cancel, ""
	a.watch = b.watchStart(rep, hung)
	a.startPrint = a.wantPrint
	a.offers = b.toolsOf(a) // before it can say anything
	b.persistLocked()       // should this start end the daemon, the next one doesn't try it by itself
	b.mu.Unlock()

	blk, built, created, s, p, ok, err := b.start(ctx, a, d, recover, rep)
	a.watch.stop()
	if stuck, is := errors.AsType[*hungError](context.Cause(ctx)); is && err != nil {
		err = stuck // not what its step says of being ended
	}
	cancel()

	// What was asked meanwhile is done once this start is over, without
	// the lock but before this pump looks again (so nothing starts it in
	// between): a stop puts down what the start got to (its window, its
	// VM), a restart or start begins again. Even when the start won the
	// race and is up.
	var then string
	defer func() {
		if then != "" {
			b.afterCancel(a)
		}
	}()
	b.mu.Lock()
	defer b.mu.Unlock()
	a.spawning = false
	if then = a.cancelSpawn; then == "" {
		a.spawnCancel = nil // else afterCancel's: what's asked until then still counts
	}
	now := b.clk.Now()
	if err != nil && then != "" {
		b.cancelledStart(a, d, rep, then)
		return
	}
	if err != nil {
		b.failStart(a, d, rep, err, p) // retried with backoff, or not until something changes
		return
	}
	a.startOK()
	a.op = ""
	if op != progress.OpRecover {
		// A fresh start: idle_timeout applies only if it was for a message,
		// and nobody has touched it yet. Recovery keeps both.
		a.forMessage, a.touched, a.idleSince = op == progress.OpTask, false, time.Time{}
	}
	a.spec, a.relaunch, a.failure = s, false, ""
	b.repoStarted(a, s, ok)
	a.setWant(s, wantedOf(p))
	a.specErr = ""
	a.spawnPrint, a.spawned, a.createdAs = a.wantPrint, summarize(s), p.Instance.Labels[spec.LabelCreate]
	a.spawned.Version = a.version
	a.made, a.given, a.has = madeForPlan(s, p), givenOf(hostLogins(s, p)), namesOf(hostLogins(s, p))
	a.reloginFor, a.reloginAfter = "", time.Time{}
	a.block, a.badge, a.unsent, a.stoppedByUser, a.ended = blk, "", false, false, false
	b.byBlock[blk.ID] = a
	b.clk.AfterFunc(0, func() { b.lookAtLaunch(a, blk, 5) })
	b.openTabsLocked(a, s)
	if a.ready == rep {
		a.launched = true
		if !a.sessionAt.IsZero() { // SessionStart beat the launch command
			rep.OK(progress.StepHarness, "SessionStart (before the launch command returned)", nil)
		}
	}
	detail := map[string]any{"template": p.Template.Hash, "built": built, "created": created, "block": blk.ID, "continue": a.continued}
	if d != nil && a.atSignIn { // it waits in the queue for that (signInFirst)
		a.inflight, d.launch = nil, false
		a.queue = append([]*delivery{d}, a.queue...)
	} else if d != nil {
		d.attempts++
		d.sentAt = now
		// The prompt is submitted once the harness is up.
		b.armConfirm(a, d, a.m.StartLimit()+b.cfg.Options.ConfirmTimeout)
		detail["task"] = d.taskID()
	}
	b.audit(audit.Entry{Kind: "spawned", Agent: a.addr, Detail: detail})
	b.persistLocked()
}

// start runs the spawn's driver calls, reporting each step to rep. It
// returns the new agent block.
func (b *Broker) start(ctx context.Context, a *agent, d *delivery, recover bool, rep *progress.Reporter) (blk driver.Block, built, created bool, s *spec.Spec, p *spec.Plan, ok *repoOK, err error) {
	ctx = progress.With(ctx, rep) // the drivers report their own sub-steps
	// 1. Resolve the spec afresh: a spawn always rebuilds from it, held to
	// the repo spec the user approved.
	rep.Begin(progress.StepSpec)
	if s, ok, err = b.resolveStart(a); err != nil {
		return
	}
	if s.Kind == spec.KindProject {
		if fi, serr := os.Stat(s.Path); serr != nil || !fi.IsDir() {
			at := config.AbbrevPath(s.Path, b.cfg.UserHome)
			switch {
			case serr == nil:
				err = fmt.Errorf("its project folder %s is a file now", at)
			case errors.Is(serr, os.ErrNotExist):
				err = fmt.Errorf("%w: %s was moved or deleted. Bring it back, or say where it is now (path: in mesh.yaml)", errNoFolder, at)
			default:
				err = fmt.Errorf("its project folder %s can't be read: %w", at, serr)
			}
			return
		}
	}
	b.mu.Lock()
	owner := b.ownerOf(a)
	b.mu.Unlock()
	if owner != nil {
		b.repoTold(owner, s, rep)
		if len(s.Held) > 0 {
			b.repoHeld(owner, s, rep)
		}
	}
	b.mu.Lock()
	before := a.spawned
	b.mu.Unlock()
	if b.cfg.Versions != nil && before == nil && a.worker == nil && s.NewestHarness() {
		b.cfg.Versions.First(ctx, s.Harness, rep)
		rep.Begin(progress.StepSpec)
		if s, ok, err = b.resolveStart(a); err != nil { // with that version
			return
		}
	}
	version, tools := hn.Plain(s.Toolchain.HarnessVersion), []Tool(nil)
	if b.cfg.HostTool != nil && b.unisolated(s) {
		// Before the plan, which runs the harness it finds installed.
		if version, err = b.cfg.HostTool(ctx, s.Harness, rep); err != nil {
			return
		}
	}
	if b.cfg.VMTool != nil && b.inVM(s) {
		// smolvm too: the plan names the program, and one made before the
		// first start installed it wasn't the next one's, so the agent
		// showed as changed since it started.
		var v string
		if v, err = b.cfg.VMTool(ctx, rep); err != nil {
			return
		}
		tools = []Tool{{smolvmTool, v}}
	}
	if b.cfg.GVisorEnv != nil && b.isolationOf(s) == spec.IsolationGVisor {
		if b.cfg.GVisorTool != nil {
			if err = b.cfg.GVisorTool(ctx, rep); err != nil {
				return
			}
		}
		if v := b.cfg.GVisorEnv.VersionOf(s.VMName()); v != "" {
			tools = []Tool{{spec.GVisorTool, v}}
		}
	}
	b.mu.Lock()
	a.version, a.script, a.tools = version, s.Script, tools
	b.mu.Unlock()
	if b.cfg.LoginAgain != nil {
		b.cfg.LoginAgain()
	}
	has := spec.HasConversation(s.StateDir(b.cfg.Dir), s.Workdir())
	if p, err = spec.PlanSpawn(s, b.planEnvWith(func(e *spec.Env) { e.HasConversation = has; e.GitObjects = b.gitObjectsOf(a) })); err != nil {
		return
	}
	sdetail := specDetail(s, p)
	msg := specMsg(s, p)
	runs := summarize(s)
	runs.Version = version
	if ch := changes(before, runs); len(ch) > 0 {
		msg += " (changed since its last start: " + strings.Join(ch, ", ") + ")"
		sdetail["changed"] = ch
	}
	rep.OK(progress.StepSpec, msg, sdetail)
	// The login it starts with, before anything is built or cloned for it.
	if b.cfg.Login != nil {
		if n := b.cfg.Login(ctx, s, p); n != nil {
			rep.Begin(progress.StepCreds)
			err = &signin.Error{Need: n, Home: b.cfg.UserHome}
			return
		}
	}
	atSignIn := b.cfg.AtSignIn != nil && b.cfg.AtSignIn(ctx, s, p)
	b.mu.Lock()
	a.atSignIn, a.signedIn = atSignIn, false
	b.mu.Unlock()
	// From here on one start at a time in the sandbox and Rex session it
	// shares with its subagents, or they with it.
	release, err := b.lockBox(ctx, a, func(others string) {
		a.watch.turn(true)
		if others != "" {
			rep.Info(progress.StepSpec, "waiting for "+others+", which shares its sandbox and is starting or stopping", nil)
		}
	})
	a.watch.turn(false)
	if err != nil {
		return
	}
	defer release()
	b.mu.Lock()
	for _, o := range b.crewUp(a) {
		if now, ierr := s.IsolationOn(b.planEnv()); ierr == nil && o.block.ID != "" && o.ranIn != "" && o.ranIn != now {
			err = fmt.Errorf("%w (its settings ask for isolation %s, and it's %s now), and %s is running in it: restart %s, which restarts what runs with it", errSharedBox, now, o.ranIn, o.addr, config.MainOf(a.addr))
			break
		}
	}
	b.mu.Unlock()
	if err != nil {
		return
	}
	// A worker's clone of the project (worker.go).
	if p, err = b.workerWorkspace(ctx, a, s, p, rep); err != nil {
		return
	}
	if p.Isolation != spec.IsolationNone && homeFolder(s.Path, b.cfg.UserHome) {
		// Its sandbox would get all of it: ssh keys, agentyard's own secrets
		// and control socket, every other project.
		err = fmt.Errorf("%s's project folder is the home folder (path: %s): its sandbox would get everything in it (ssh keys, agentyard's own secrets and control socket, every other project), which undoes its isolation. Set path: to the project's own folder; or, for an agent that works on this machine as you, isolation: none", s.Name, config.AbbrevPath(s.Path, b.cfg.UserHome))
		return
	}
	if was, lerr := b.stopLeft(a, s); lerr != nil {
		rep.Info(progress.StepVM, "couldn't stop the sandbox it ran in before ("+lerr.Error()+"); starting it anyway", nil)
	} else if was != "" {
		rep.Info(progress.StepVM, "stopped "+was, nil)
	}
	b.mu.Lock()
	a.ranIn, _ = s.IsolationOn(b.planEnv())
	b.mu.Unlock()
	if p.Isolation == spec.IsolationNone {
		// No sandbox here: nothing to build or start, and nothing contains
		// the agent. Each start says so.
		rep.Skip(progress.StepTemplate, "no template: without isolation the agent uses this machine's own tools", nil)
		if err = os.MkdirAll(s.StateDir(b.cfg.Dir), 0o700); err != nil {
			return
		}
		msg := spec.HostNote(b.cfg.HostUser)
		switch {
		case b.cfg.Isolation != spec.IsolationNone:
			msg = "isolation: none in its settings: the agent runs as " + b.cfg.HostUser + ", and can read and change everything this account can"
		case b.cfg.HostWhy != "":
			msg += " (" + b.cfg.HostWhy + ")"
		}
		rep.Warn(progress.StepVM, msg, map[string]any{"isolation": spec.IsolationNone})
	} else {
		// 2. The template: build it if missing (about a minute; the sender's
		// progress says building).
		rep.Begin(progress.StepTemplate)
		tpls, vmd := b.templatesOf(p), b.vmOf(s)
		if p.Isolation == spec.IsolationContainer && b.cfg.Container == nil {
			err = errors.New("isolation: devcontainer: this daemon has no container driver")
			return
		}
		if p.Isolation == spec.IsolationGVisor && b.cfg.GVisor == nil {
			err = errors.New("isolation: gvisor: this daemon has no gVisor driver")
			return
		}
		var have bool
		have, err = tpls.Have(ctx, p.Template)
		if err != nil {
			return
		}
		tdetail := map[string]any{"hash": p.Template.Hash, "path": p.Template.Path, "cached": have}
		if !have {
			b.mu.Lock()
			a.m.Apply(state.BuildStarted{At: b.clk.Now()})
			b.mu.Unlock()
			b.publish()
			tpl, layers := p.Template.Missing()
			what := fmt.Sprintf("building template %s: it isn't there yet (a few minutes, once for every agent like it)", p.Template.Hash)
			done := "built template " + p.Template.Hash
			if !tpl && len(layers) > 0 {
				what = fmt.Sprintf("template %s is cached; filling %s (once each: seconds plus the download)", p.Template.Hash, strings.Join(layers, ", "))
				done = "filled " + strings.Join(layers, ", ")
			}
			tdetail["layers_missing"] = layers
			rep.Start(progress.StepTemplate, what, tdetail)
			if err = tpls.Build(ctx, p.Template); err != nil {
				if _, ok := errors.AsType[*sys.ErrNoMemory](err); !ok { // which has nothing to do with this one
					err = fmt.Errorf("template %s: %w", p.Template.Hash, err)
				}
				return
			}
			built = true
			rep.OK(progress.StepTemplate, done, tdetail)
		} else {
			msg := "template " + p.Template.Hash + " is cached"
			if ts := p.Template.Titles(); len(ts) > 0 {
				msg += ", with " + strings.Join(ts, ", ")
			}
			rep.OK(progress.StepTemplate, msg, tdetail)
		}
		// 3. The instance: start it if its labels match the plan, otherwise
		// recreate it (never while the harness runs: we only get here stopped).
		// smolvm refuses a missing mount source, and reset removes the state dir.
		rep.Begin(progress.StepVM)
		if err = makeState(s.StateDir(b.cfg.Dir)); err != nil {
			return
		}
		if s.RexInVM() {
			if err = ensureRexDir(b.cfg.Dir); err != nil {
				return
			}
		}
		name := p.Instance.Name
		var m driver.Machine
		m, err = vmd.Machine(ctx, name)
		if err != nil {
			return
		}
		var vmMsg string
		vdetail := map[string]any{"name": name}
		switch {
		case m.Exists && labelsMatch(m.Labels, p.Instance.Labels):
			b.mu.Lock()
			restart := a.restartVM
			a.restartVM = false
			b.mu.Unlock()
			switch {
			case m.Running && restart && b.sharedBox(a, "") == nil:
				// rex: vm: its Rex server died with the VM up, and only a machine
				// start runs the workload again.
				if err = vmd.Stop(ctx, name); err == nil {
					err = vmd.Start(ctx, name)
				}
				vmMsg = "restarted " + name + " to bring back the Rex server inside it"
				vdetail["action"] = "restarted"
			case m.Running:
				vmMsg = name + " is already running (same template and create args as the plan)"
				vdetail["action"] = "reused"
				// Its exec left the last harness running when its window
				// went (a restart keeps the sandbox): end it now, so its last
				// hooks come before this start, not in it. The launch
				// checks again.
				if eerr := vmd.Exec(ctx, name, s.EndHarness()); eerr != nil {
					rep.Info(progress.StepVM, "couldn't end the harness the last start left in "+name+" ("+eerr.Error()+"); the launch will", nil)
				}
			default:
				err = vmd.Start(ctx, name)
				vmMsg = "started " + name + " (it was stopped; same template and create args as the plan)"
				vdetail["action"] = "started"
			}
		default:
			reason, why := recreateWhy(m, p.Instance.Labels)
			vdetail["reason"] = reason
			if fe := b.foreignVM(m); fe != nil {
				err = fe // D2: never delete another home's (or a hand-made) VM
				return
			}
			if m.Running {
				if err = b.sharedBox(a, why); err != nil {
					return
				}
			}
			if b.cfg.ContainerTool != nil && p.Isolation == spec.IsolationContainer {
				var tools []Tool
				if tools, err = b.cfg.ContainerTool(ctx, rep); err != nil {
					return
				}
				b.mu.Lock()
				a.tools = tools
				b.mu.Unlock()
				rep.Begin(progress.StepVM)
			}
			if m.Exists {
				vdetail["action"] = "recreated"
				vmMsg = "recreated " + name + ": " + why
				if err = vmd.Delete(ctx, name); err != nil {
					return
				}
			} else {
				vdetail["action"] = "created"
				vmMsg = "created " + name + " (new) from template " + p.Template.Hash
			}
			create := createArgv(p)
			if create == nil {
				err = fmt.Errorf("the plan has no create command")
				return
			}
			if err = writeContainerFiles(p); err != nil {
				return
			}
			if err = vmd.Create(ctx, create); err != nil {
				return
			}
			if p.Isolation == spec.IsolationContainer {
				b.madeContainer(a)
			}
			err = vmd.Start(ctx, name)
			created = true
		}
		if err != nil {
			return
		}
		if p.Worker != nil && p.Worker.Staged {
			r, can := vmd.(driver.RootExec)
			if !can {
				err = fmt.Errorf("%s: a staged worker workspace needs smolvm", name)
				return
			}
			if err = r.ExecRoot(ctx, name, spec.WorkerChown); err != nil {
				err = fmt.Errorf("handing the worker's workspace in %s to the agent user: %w", name, err)
				return
			}
		}
		rep.OK(progress.StepVM, vmMsg, vdetail)
		if c := p.Container; c != nil {
			rep.Info(progress.StepVM, "mounts: "+strings.Join(c.Mounts, ", "), map[string]any{"mounts": c.Mounts})
			rep.Info(progress.StepVM, egressMsg(c.Relay.Allow)+"; no network of its own: everything goes through the daemon's proxy", map[string]any{"egress": c.Relay.Allow})
			if c.Note != "" {
				rep.Info(progress.StepVM, c.Note, nil)
			}
		} else if create := createArgv(p); create != nil && p.Container == nil {
			short, full, md := mounts(create, b.mesh().Home)
			rep.Info(progress.StepVM, "mounts: "+short, map[string]any{"mounts": md, progress.DetailFull: "mounts: " + full})
			hosts := egress(create)
			rep.Info(progress.StepVM, egressMsg(hosts), map[string]any{"egress": hosts})
		}
		if w, waits := vmd.(driver.RelayWaiter); waits {
			// Its harness asks the daemon through the relay as it starts.
			if err = w.WaitRelay(ctx, name); err != nil {
				return
			}
		}
	}
	if s.RexInVM() {
		if err = b.connectVMRex(ctx, a, p, rep); err != nil {
			return
		}
	}
	// 4. Render the harness config from the host, before the harness
	// starts (that step also reports the credentials, where it writes a login).
	rep.Begin(progress.StepRender)
	if err = render.Started(b.cfg.Dir, s, p); err != nil {
		return
	}
	if err = b.harnessOf(p).Render(ctx, s, p, created); err != nil {
		return
	}
	rep.OK(progress.StepRender, "rendered "+s.Harness+"'s config into "+config.AbbrevPath(s.StateDir(b.cfg.Dir), b.mesh().Home), map[string]any{"files": len(p.Render), "created": created})
	if err = b.renderSSH(s, p, rep); err != nil {
		return
	}
	// 5. Rex: the agent window in the project's session.
	rep.Begin(progress.StepRex)
	envelope := ""
	if d != nil && !atSignIn {
		envelope = d.text
	}
	b.mu.Lock()
	last := b.rexOf(a) // where its last window is
	var unwatch []func()
	if !s.RexInVM() && a.vmRex != nil { // moved from rex: vm to rex: host
		unwatch = append(unwatch, a.stopVMWatch)
		a.vmRex, a.stopVMWatch = nil, nil
	}
	// It last ran on another server (elsewhere.go): this start is on the
	// daemon's.
	moved, from, uw := b.leaveOther(a)
	unwatch = append(unwatch, uw...)
	rex := b.rexOf(a)
	dead := a.deadLaunch
	a.deadLaunch = driver.Block{}
	b.mu.Unlock()
	for _, f := range unwatch {
		if f != nil {
			f()
		}
	}
	if dead.ID != "" {
		_ = last.CloseBlock(ctx, dead.SessionID, dead.ID) // the last launch's dead window
	}
	if moved {
		rep.Info(progress.StepRex, "it last ran on "+serverName(from)+", where an older agentyard started it: from now on it runs on agentyard's own", map[string]any{"from": from})
	}
	if !s.RexInVM() { // Rex may have quit since the daemon started
		var started bool
		if started, err = driver.StartRex(ctx, rex); err != nil {
			return
		} else if started {
			rep.Info(progress.StepRex, "started the Rex server: none was running", nil)
		}
	}
	session, exists, err := rex.FindSession(ctx, p.Rex.Session)
	if err != nil {
		return
	}
	if exists {
		b.closeDead(ctx, rex, session, p.Rex.Window, "")
		b.closeLeft(ctx, a, rex, session, p.Rex.Window)
	}
	// Starting from here: on a warm VM the harness's SessionStart (with
	// its tty) can arrive before the launch command returns.
	b.mu.Lock()
	a.tty, a.exiting, a.heldOSC, a.titleState = "", false, nil, ""
	a.m.Apply(state.Spawned{At: b.clk.Now(), Within: startWithin(s)})
	a.ready, a.lateWarned = rep, false
	b.mu.Unlock()
	// Recovery continues the conversation that was cut off, if there is
	// one: a harness continuing with none to continue may exit at once.
	cont := recover && has
	launch := p.Rex.NewSession.Argv
	if exists {
		launch = p.Rex.NewWindow.Argv
	}
	launch = keepOpen(p.Launch.Fill(launch, envelope, cont))
	b.mu.Lock()
	if a.fresh { // continuing died at launch: a new conversation
		launch = p.Launch.Fresh(launch)
	}
	// The plan itself continues an unisolated agent's conversation when
	// this account has one, so this says what the launch does.
	cont = p.Launch.Continues(launch)
	// Where others of the harness keep their conversations with it, the last
	// one there may be a subagent's or its main agent's: it goes by its own.
	mixed := p.Launch.Shared && (s.Sub != "" || len(s.Subs) > 0)
	if cont && mixed && s.Sub != "" && a.conv.ID() == "" {
		launch, cont = p.Launch.Fresh(launch), false
	}
	a.continued = cont
	contHow := p.Launch.ContinueText()
	if cont && p.Launch.Reopen != nil && (a.reopen || a.conv.Moved != "" || mixed && a.conv.ID() != "") {
		// Its conversation isn't where continuing looks: the harness moved
		// it to its background.
		first, args := p.Launch.Reopen(a.conv)
		launch = spec.LaunchFirst(launch, first)
		if args != nil {
			launch, contHow = p.Launch.Resume(launch, args), strings.Join(args, " ")
		} else if mixed && s.Sub != "" { // it was never written: not another's in its place
			launch, cont, a.continued = p.Launch.Fresh(launch), false, false
		}
	}
	b.mu.Unlock()
	if b.cfg.LaunchArgv != nil {
		launch = b.cfg.LaunchArgv(launch)
	}
	if err = ctx.Err(); err != nil {
		return
	}
	// A stop doesn't cut this short: the window may be made by then, and
	// only its answer says which to close again (afterCancel). Without it
	// the harness ran on, stopped as far as anyone could see.
	lctx, done := context.WithTimeout(context.WithoutCancel(ctx), launchWithin)
	if exists {
		blk, err = rex.NewWindow(lctx, launch)
	} else {
		blk, err = rex.NewSession(lctx, launch)
	}
	done()
	if err != nil {
		b.closeLeftSoon(a)
		return
	}
	rdetail := map[string]any{"session": p.Rex.Session, "session_id": blk.SessionID, "window": p.Rex.Window, "block": blk.ID, "new_session": !exists}
	if exists {
		rep.OK(progress.StepRex, fmt.Sprintf("window %s in the existing Rex session %s (block %s)", p.Rex.Window, p.Rex.Session, shortID(blk.ID)), rdetail)
	} else {
		rep.OK(progress.StepRex, fmt.Sprintf("new Rex session %s with window %s (block %s)", p.Rex.Session, p.Rex.Window, shortID(blk.ID)), rdetail)
	}
	var how []string
	task := ""
	if s.Model != "" {
		how = append(how, "model "+s.Model)
	}
	if cont {
		how = append(how, contHow)
	}
	if d != nil && d.task != nil {
		task = d.task.ID
		if atSignIn {
			how = append(how, "task "+task+" once you've signed in to it")
		} else {
			how = append(how, "task "+task+" as its first prompt")
		}
	}
	launched := "launched " + s.Harness
	if len(how) > 0 {
		launched += " (" + strings.Join(how, ", ") + ")"
	}
	waitFor := "; waiting for " + statusText(s, func(t hn.StatusText) string { return t.WaitingFor }, "its first sign of life") // a harness with no hook at launch: its first status
	rep.Start(progress.StepHarness, launched+waitFor, map[string]any{"continue": cont, "task": task})
	b.watch(a, blk.SessionID)
	return
}

// makeState makes an agent's state dir.
func makeState(dir string) error {
	r, err := render.OpenState(dir)
	if err != nil {
		return err
	}
	return r.Close()
}

// openTabsLocked opens, once the start has recorded the agent's block,
// the tabs its last run had (savedtabs.go), then the spec's other windows
// where the session lacks them: this start's, which may hold some back
// (repohold.go). Opening them before the block was recorded found no
// session ("has no Rex session yet"), and the spec's windows never
// opened: seen on a busy 2-CPU host. b.mu is held.
func (b *Broker) openTabsLocked(a *agent, s *spec.Spec) {
	if len(s.Windows) == 0 && (a.saved == nil || len(a.saved.Tabs) == 0) {
		return
	}
	addr, wins := a.addr, s.Windows
	b.clk.AfterFunc(0, func() {
		b.reopenTabs(addr, wins)
		if len(wins) == 0 {
			return
		}
		if _, err := b.openWindows(addr, wins); err != nil {
			b.mu.Lock()
			b.note(addr, progress.OpTabs, progress.StepTabs, "couldn't open every window of the spec: "+err.Error(), map[string]any{"action": "failed"})
			b.mu.Unlock()
		}
	})
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// keepOpen keeps the agent's window when its harness exits, so a launch
// that dies at once (even with status 0, which Rex closes at once) leaves
// its reason to read: Rex's --keep-open, before the command. The broker
// closes the window itself once it's read (launchExited, closeExited).
func keepOpen(argv []string) []string {
	i := slices.Index(argv, "--")
	if i < 0 || slices.Contains(argv[:i], "--keep-open") || len(argv) < 2 || argv[0] != "rex" {
		return argv
	}
	return slices.Concat(argv[:i:i], []string{"--keep-open"}, argv[i:])
}

// createArgv is the plan's `smolvm machine create` command.
func createArgv(p *spec.Plan) []string {
	for _, c := range p.Instance.Recreate {
		if len(c.Argv) > 2 && c.Argv[1] == "machine" && c.Argv[2] == "create" {
			return c.Argv
		}
		if p.Container != nil && len(c.Argv) > 1 && c.Argv[0] == "devcontainer" && c.Argv[1] == "up" {
			return c.Argv
		}
		if _, ok := spec.GVisorCreate(c.Argv); ok && p.Container != nil {
			return c.Argv
		}
	}
	return nil
}

// --- Rex events and recovery (§2.1 "Recovery", §5) ---

// watch follows the agent's Rex session by ID, replacing any earlier
// subscription. Called without the lock.
func (b *Broker) watch(a *agent, sessionID string) {
	b.mu.Lock()
	if a.watching == sessionID || b.closed {
		b.mu.Unlock()
		return
	}
	old := a.stopWatch
	a.watching, a.stopWatch = sessionID, nil
	rex := b.rexOf(a)
	b.mu.Unlock()
	if old != nil {
		old()
	}
	stop, err := rex.Watch(b.ctx, sessionID, b.onRexEvent)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		a.watching = ""
		b.audit(audit.Entry{Kind: "rex_watch_failed", Agent: a.addr, Detail: map[string]any{"session": sessionID, "error": err.Error()}})
		return
	}
	a.stopWatch = stop
	// A window that came before the subscription (the agent's own, after a
	// Rex restart) has no event.
	b.tabsChanged(sessionID)
	// What its tabs show already: the events say only what changes.
	b.clk.AfterFunc(0, func() { b.seedTabs(a, sessionID) })
}

// onRexEvent handles a session event: the harness's own status record and the
// agent block's child_exited.
func (b *Broker) onRexEvent(ev driver.Event) {
	b.mu.Lock()
	if ev.Kind == driver.EventWindowCreated || ev.Kind == driver.EventWindowClosed {
		b.tabsChanged(ev.SessionID)
	}
	if ev.Kind == driver.EventPwd || ev.Kind == driver.EventProcess {
		b.saveTabsSoon(ev.SessionID, ev.Block) // a tab's folder or program changed
	}
	if ev.Kind == driver.EventPwd {
		b.mu.Unlock()
		return
	}
	if isTabState(ev.Kind) {
		b.onTabState(ev) // the agent's own tab's too (tabstate.go)
		b.mu.Unlock()
		return
	}
	if ev.Kind == driver.EventBlockClosed {
		b.dropTab(ev.SessionID, ev.Block)
	}
	a := b.byBlock[ev.Block]
	if a == nil || a.block.ID != ev.Block {
		// Not the agent's block: another tab in its session (tabs.go).
		if t := b.agentOfSession(ev.SessionID); t != nil {
			b.onTabEvent(t, ev)
		}
		b.mu.Unlock()
		return
	}
	now := b.clk.Now()
	switch ev.Kind {
	case driver.EventBlockCreated, driver.EventWindowCreated, driver.EventWindowClosed:
		b.mu.Unlock()
		return
	case driver.EventProgramStatus:
		if !ownStatus(a.spec, ev.Status) {
			b.mu.Unlock()
			return // our own badge, or another program
		}
		b.applyOSC(a, ev.Status, now)
	case driver.EventTitle:
		if !b.applyTitle(a, ev.Title, now) {
			b.mu.Unlock()
			return // no status in it, or the same as before
		}
	case driver.EventChildExited:
		blk, rex := a.block, b.rexOf(a)
		switch {
		case a.exiting && ev.ExitCode == 0:
			b.userStopped(a, "exit") // /exit in the pane: SessionEnd, then exit 0
		case b.preSession(a, now):
			b.launchExited(a, ev.ExitCode) // reads the window for why; releases mu
			return
		default:
			b.exited(a)
		}
		// The window is kept on exit (keepOpen): it was the agent's, and
		// nothing more is read from it.
		go b.closeLaunch(rex, blk)
	case driver.EventBlockClosed:
		// A block_closed with no child_exited before it: a person closed the
		// window (Rex.app's undo window has passed). After a child_exited the
		// block is no longer the agent's, so a crash never gets here.
		// window_closed is never a stop: it can be undone for a minute.
		if ev.ByUser {
			b.userStopped(a, "window_closed")
		}
	}
	b.mu.Unlock()
	b.kick(a)
}

// onServerEvent handles server-level events: a recreated session gets a
// new subscription (a subscription by label goes blind), a removed one
// takes its agent block with it, and a Rex restart kills every agent's
// harness while the VMs keep running.
func (b *Broker) onServerEvent(ev driver.Event) {
	instance := ""
	if ev.Kind == driver.EventServerRestarted {
		instance, _ = b.cfg.Rex.Instance(b.ctx)
	}
	b.mu.Lock()
	b.instance = cmp.Or(instance, b.instance)
	var resub, kicks, retab []*agent
	var stale []driver.Block
	for _, a := range b.agentList() {
		if a.vmRex != nil || a.otherRex != nil {
			continue // its session is on its VM's own server (rexvm.go), or another (elsewhere.go)
		}
		switch ev.Kind {
		case driver.EventSessionCreated:
			if ev.Label == a.spec.RexSession() && a.watching != ev.SessionID {
				resub = append(resub, a)
			}
		case driver.EventSessionRemoved:
			b.dropSession(ev.SessionID)
			// The session went with the agent's block in it, and no
			// child_exited came first (that would have taken the block
			// away): a person closed the session or its last tab. That's
			// a stop, like closing the window: its VM goes down too.
			if a.block.ID != "" && a.block.SessionID == ev.SessionID {
				a.saved = nil // they closed every tab: none comes back
				b.userStopped(a, "session_closed")
				kicks = append(kicks, a)
			}
			if a.watching == ev.SessionID {
				a.watching = ""
			}
		case driver.EventServerGone:
			// Once an outage: its events wait for the server, and a
			// restart (the daemon starts it again) relaunches the harness.
			if a.block.ID != "" {
				b.note(a.addr, progress.OpRecover, progress.StepRecover, "its Rex server isn't answering: its tabs show nothing new until it's back (agentyard starts it again)", nil)
			}
		case driver.EventServerRestarted:
			if a.watching != "" {
				b.dropSession(a.watching) // every block came back as a plain shell
			}
			a.watching = "" // the old subscriptions are gone with the server
			if a.block.ID != "" {
				retab = append(retab, a)
				stale = append(stale, a.block)
				a.comeBack() // relaunch it to continue (P1)
				b.exited(a)
				b.note(a.addr, progress.OpRecover, progress.StepRecover, "Rex restarted, which ended the harness: relaunching it to continue its conversation", nil)
				kicks = append(kicks, a)
			}
		}
	}
	b.mu.Unlock()
	// The restored blocks are plain shells: close them, so the relaunch
	// doesn't leave a second agent window behind.
	for _, blk := range stale {
		if err := b.cfg.Rex.CloseBlock(b.ctx, blk.SessionID, blk.ID); err != nil {
			b.mu.Lock()
			b.audit(audit.Entry{Kind: "rex_close_failed", Detail: map[string]any{"block": blk.ID, "error": err.Error()}})
			b.mu.Unlock()
		}
	}
	for _, a := range resub {
		b.watch(a, ev.SessionID)
	}
	for _, a := range kicks {
		b.kick(a)
	}
	// Every tab came back as a plain Mac shell: the VM tabs become VM
	// shells again (the VM kept running).
	for i, a := range retab {
		a, session := a, stale[i].SessionID
		b.clk.AfterFunc(0, func() { b.restoreTabs(a, session) })
	}
}

// exited records that the agent's harness is gone (child_exited: the VM,
// the exec or Rex died; no hook fires). The message of the turn it was in
// is re-delivered, which starts it again with --continue. Callers hold mu.
func (b *Broker) exited(a *agent) {
	now := b.clk.Now()
	session := a.block.SessionID
	a.m.Apply(state.ChildExited{At: now})
	if a.block.ID != "" {
		delete(b.byBlock, a.block.ID)
	}
	a.block, a.badge, a.unsent, a.tty, a.exiting, a.workingOn = driver.Block{}, "", false, "", false, ""
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool { return d.kind == kindBrief }) // the next SessionStart briefs it
	redo := a.inflight
	if redo != nil && redo.confirm != nil {
		redo.confirm.Stop()
	}
	if redo == nil && a.turn != nil {
		redo = a.turn
	}
	a.inflight, a.turn = nil, nil
	if rep := a.ready; rep != nil && a.launched {
		a.ready = nil
		msg, detail := "the harness exited"+a.launchExit+" before it was ready", map[string]any{progress.DetailState: string(state.Stopped)}
		if a.launchErr != "" {
			msg += "; its window shows: " + a.launchErr
			detail["window"] = a.launchErr
		} else if a.launchExit != "" {
			msg += ", and its window shows nothing"
		}
		rep.FinalFail(progress.StepReady, msg, "agentyard open "+a.addr+" to see its window; agentyard log --agent "+a.addr, detail)
	}
	redone := ""
	if redo != nil && redo.kind != kindBrief && !obsolete(redo) && (redo.kind != kindTask || redo.task.open()) {
		again := *redo
		again.redeliver, again.asked, again.confirm, again.attempts = true, false, nil, 0
		b.enqueue(a, &again, true)
		redone = redo.kind
		if t := redo.taskID(); t != "" {
			redone += " " + t
		}
	}
	switch {
	case a.relaunch:
		// Restart or a Rex restart: the caller relaunches it and says so.
	case redone != "":
		a.op = progress.OpRecover
		b.note(a.addr, progress.OpRecover, progress.StepRecover, "the harness exited with no hook (its VM, exec or Rex died): starting it again, continuing its conversation, to re-deliver "+redone, map[string]any{"redeliver": redone})
	default:
		// Nothing to redo, so nothing starts it again: it's stopped, and a
		// stopped agent's VM doesn't stay up (8 GB) on its own.
		why := "the harness exited with no hook (its VM, exec or Rex died)"
		if a.launchErr != "" {
			why = "the harness exited at launch (its window's reason is above)"
		}
		b.note(a.addr, progress.OpRecover, progress.StepRecover, why+"; nothing was in flight, so it stays stopped until a message or agentyard up, and its VM is stopped", nil)
		a.stopWhy, a.ended, a.endedAt = "idle_exit", a.launchErr == "" && a.launchExit == "", now
		vm, addr := vmName(a.spec), a.addr
		b.clk.AfterFunc(0, func() { _ = b.finishStop(addr, vm, session) })
	}
	xd := map[string]any{"redeliver": redo != nil}
	if a.launchErr != "" {
		xd["window"] = a.launchErr
	}
	b.audit(audit.Entry{Kind: "agent_exited", Agent: a.addr, Detail: xd})
	b.persistLocked()
}

// writeContainerFiles writes a dev container's devcontainer.json and
// relay.json before its create (nothing for any other plan).
func writeContainerFiles(p *spec.Plan) error {
	if p.Container == nil {
		return nil
	}
	for _, f := range p.Container.Files {
		if err := sys.WriteAtomic(f.Path, []byte(f.Content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// homeFolder reports whether dir is the home folder or above it.
func homeFolder(dir, home string) bool {
	if dir == "" || home == "" {
		return false
	}
	d, h := filepath.Clean(dir), filepath.Clean(home)
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	if r, err := filepath.EvalSymlinks(h); err == nil {
		h = r
	}
	return d == h || d == filepath.Dir(d) || strings.HasPrefix(h, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator))
}
