package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/update"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
)

// lifecycler is a daemon connection that starts and stops agents.
type lifecycler interface {
	Up(ctx context.Context, agents []string) (map[string]string, error)
	Down(ctx context.Context) (map[string]string, error)
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	Open(ctx context.Context, agent string) (control.OpenResult, error)
	Shutdown(ctx context.Context) error
}

// rexServer is the Rex server named for this run instead of the home's
// own: -S, else $AGENTYARD_REX_SERVER ("" for none).
func (env Env) rexServer() string {
	if env.RexServer != "" {
		return env.RexServer
	}
	return env.Getenv(daemon.EnvRexServer)
}

// rexAddr is the Rex server agentyard uses: the one named (rexServer),
// else the home's own (rexhome).
func (env Env) rexAddr() string { return rexhome.Server(env.dir(), env.rexServer()) }

// daemon connects to the daemon, starting it first if none runs (like
// Rex's --autostart).
func (env Env) daemon(ctx context.Context) (lifecycler, registry.Source, error) {
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) && env.StartDaemon != nil {
		if err = env.StartDaemon(ctx, env.dir(), env.rexServer()); err != nil {
			return nil, nil, fmt.Errorf("starting the daemon: %w", err)
		}
		src, err = env.Dial(ctx, env.dir())
	}
	if err != nil {
		return nil, nil, err
	}
	lc, ok := src.(lifecycler)
	if !ok {
		return nil, nil, errors.New("this daemon can't start or stop agents")
	}
	if st, ok := src.(statuser); ok {
		if s, err := st.Status(ctx); err == nil && (s.Daemon == nil || s.Daemon.Older(update.BuildID())) {
			fmt.Fprintf(env.Stderr, "agentyard: warning: %s\n", OlderDaemon)
		}
	}
	return lc, src, nil
}

// OlderDaemon says the daemon is another (usually older) build than this
// command, and what to do.
const OlderDaemon = "the daemon runs another agentyard build than this one (started before an upgrade?), so it may not know what this one writes, such as a new mesh.yaml key: agentyard daemon restart (agents keep running)"

// runDaemon is `agentyard daemon`: the daemon, in the foreground. Its log
// goes to stderr: readable and coloured on a terminal, JSON Lines
// otherwise (as in agentyardd.log).
func runDaemon(ctx context.Context, args []string, env Env) error {
	if len(args) > 0 && args[0] == "restart" {
		return runDaemonRestart(ctx, args[1:], env)
	}
	fs := newFlagSet("daemon", "daemon [-S server] [--color auto|always|never]", env)
	server := fs.String("S", env.rexServer(), "a Rex server (rex -S) instead of agentyard's own; default $AGENTYARD_REX_SERVER")
	colorMode := fs.String("color", "auto", "log colour on a terminal: auto, always or never")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		// daemon stop would otherwise start a second daemon.
		return usagef("daemon takes no %q: it runs the daemon (agentyard down stops it and every agent; daemon restart restarts it)", pos[0])
	}
	color, err := progress.ColorEnabled(*colorMode, env.ErrTTY, env.Getenv)
	if err != nil {
		return usagef("%v", err)
	}
	// List this home, so agents added in another home can't take its
	// agents' names (their sandboxes would share a name).
	_ = config.RegisterHome(env.UserHome, env.dir())
	return daemon.Run(ctx, daemon.Options{
		Dir: env.dir(), UserHome: env.UserHome, RexServer: *server, TZ: env.TZ, Getenv: env.Getenv, Log: env.Stderr,
		LogTTY: env.ErrTTY, LogColor: color, Version: Version,
		Manage: newManager(env).handle, Admin: newOrchAdmin(env),
	})
}

// runUp is `agentyard up [projects…]`: start resident agents (or the named
// ones) and show each one's progress until it's up.
func runUp(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("up", "up [--no-wait] [--json] [-q] [-v] [--color auto|always|never] [projects…]", env)
	noWait := fs.Bool("no-wait", false, "return once the starts are requested")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if err := env.checkAgents(pos...); err != nil {
		return err
	}
	lc, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	names := pos
	if len(names) == 0 {
		if names, err = env.residents(); err != nil {
			return err
		}
	}
	start, err := env.askStarts(ctx, src, names)
	if err != nil {
		return err
	}
	if len(start) < len(names) { // you cancelled some
		if len(start) == 0 {
			return cancelled(strings.Join(names, ", "), "started")
		}
		pos = start
	}
	// Subscribe before asking, so the first events can't be missed.
	var st *control.EventStream
	if !*noWait {
		st, err = subscribe(ctx, src, pos)
		switch {
		case errors.Is(err, progress.ErrUnsupported): // an older daemon: poll
		case err != nil:
			return err
		default:
			defer st.Close()
		}
	}
	res, err := lc.Up(ctx, pos)
	if err != nil {
		return err
	}
	if len(res) == 0 {
		fmt.Fprintln(env.Stdout, "no resident agents (name the projects to start: agentyard up <project>…)")
		return nil
	}
	agents := slices.Sorted(maps.Keys(res))
	var r *progress.Renderer
	if st != nil {
		if r, err = pf.renderer(env, agents, false); err != nil {
			return err
		}
	}
	var starting []string
	for _, a := range agents {
		if res[a] == "starting" && !*noWait {
			starting = append(starting, a)
			continue
		}
		if r != nil {
			r.Event(progress.Event{Time: time.Now(), Agent: a, Op: progress.OpUp, Step: progress.StepReady, Status: progress.Skip, Msg: res[a]})
			continue
		}
		fmt.Fprintf(env.Stdout, "%s: %s\n", a, res[a])
	}
	if st == nil {
		return waitUp(ctx, env, src, starting)
	}
	return waitEvents(ctx, st, r, starting)
}

// waitUp waits until each agent has left stopped/building/starting.
func waitUp(ctx context.Context, env Env, src registry.Source, agents []string) error {
	start := time.Now()
	left := slices.Clone(agents)
	var failed []string
	began := map[string]bool{} // seen past stopped: back to stopped means the start failed
	for len(left) > 0 {
		live, err := src.Live(ctx)
		if err != nil {
			return err
		}
		var still []string
		for _, a := range left {
			l := live[a]
			switch l.State {
			case state.Stopped, state.Building, state.Starting, state.Unknown:
				if l.State != state.Stopped {
					began[a] = true
				}
				if time.Since(start) < 5*time.Minute && !(l.State == state.Stopped && began[a]) {
					still = append(still, a)
					continue
				}
				failed = append(failed, a)
			case state.Error, state.Blocked:
				failed = append(failed, a)
			}
			s := string(l.State)
			if l.StateReason != "" {
				s += " (" + string(l.StateReason) + ")"
			}
			fmt.Fprintf(env.Stdout, "%s: %s (%.1f s)\n", a, s, time.Since(start).Seconds())
		}
		left = still
		if len(left) > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s didn't come up cleanly: see agentyard status and agentyard log --agent %s", strings.Join(failed, ", "), failed[0])
	}
	return nil
}

// runDown is `agentyard down`: stop every agent, then the daemon, then
// agentyard's own Rex server (stopAgentyard, as the app's Stop agentyard…
// and the uninstaller do). It's the only bulk stop.
func runDown(ctx context.Context, args []string, env Env) error {
	if len(args) > 0 {
		return usagef("down takes no arguments: it stops every agent (agentyard stop <project> stops one)")
	}
	// One that died may have left agents running, which only a daemon stops;
	// one that was stopped left none. Where none has run, starting one to stop
	// it would set this machine up first (Rex, a download).
	var src registry.Source
	if _, err := env.Dial(ctx, env.dir()); errors.Is(err, registry.ErrNoDaemon) && (daemon.AllStopped(env.dir()) || daemon.NeverRan(env.dir())) {
		fmt.Fprintln(env.Stdout, "daemon: stopped already")
	} else if _, src, err = env.daemon(ctx); err != nil {
		return err
	}
	return stopAgentyard(ctx, env, src, stopOptions{Timeout: 10 * time.Second}, func(l string) { fmt.Fprintln(env.Stdout, l) })
}

// runOne is `agentyard stop <project>`.
func runOne(ctx context.Context, cmd string, args []string, env Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usagef("usage: agentyard %s <project>", cmd)
	}
	if err := env.checkAgents(args[0]); err != nil {
		// One that mesh.yaml has no more runs until it's stopped, which only
		// the daemon that runs knows of.
		if d, derr := env.Dial(ctx, env.dir()); derr == nil {
			if lc, ok := d.(lifecycler); ok && lc.Stop(ctx, args[0]) == nil {
				fmt.Fprintf(env.Stdout, "%s: stopped (mesh.yaml has it no more, so it isn't started again)\n", args[0])
				return nil
			}
		}
		return err
	}
	lc, _, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	if err := lc.Stop(ctx, args[0]); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: stopped\n", args[0])
	return nil
}

// runRestart is `agentyard restart <project>`: stop the agent and start it
// again from its spec, showing the progress until it's back.
func runRestart(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("restart", "restart [--no-wait] [--json] [-q] [-v] [--color auto|always|never] <project>", env)
	noWait := fs.Bool("no-wait", false, "return once the restart is requested")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard restart <project>")
	}
	agent := pos[0]
	if err := env.checkAgents(agent); err != nil {
		return err
	}
	lc, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	switch start, err := env.askStart(ctx, src, agent, true); {
	case err != nil:
		return err
	case !start:
		return cancelled(agent, "restarted")
	}
	var st *control.EventStream
	if !*noWait {
		st, err = subscribe(ctx, src, pos)
		switch {
		case errors.Is(err, progress.ErrUnsupported):
		case err != nil:
			return err
		default:
			defer st.Close()
		}
	}
	if err := lc.Restart(ctx, agent); err != nil {
		return err
	}
	if st == nil {
		fmt.Fprintf(env.Stdout, "%s: restarting\n", agent)
		return nil
	}
	r, err := pf.renderer(env, pos, false)
	if err != nil {
		return err
	}
	return waitEvents(ctx, st, r, pos)
}

// runOpen is `agentyard open <project>`: the project's Rex session with its
// agent (started if stopped, with its progress shown until it's ready)
// and the spec's windows. It succeeds once the session is there, whatever
// state the agent ends in (you're about to look at it).
func runOpen(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("open", "open [--json] [-q] [-v] [--color auto|always|never] <project>", env)
	_ = fs.Bool("no-focus", false, "no effect (kept for scripts: open never switches another app)")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard open <project>")
	}
	agent := pos[0]
	if err := env.checkAgents(agent); err != nil {
		return err
	}
	lc, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	// finish prints the final line: short on a terminal, with the ids in
	// --json.
	finish := func(res control.OpenResult, r *progress.Renderer) {
		hint := ""
		if res.RemoteHost != "" { // on another host: its daemon opened it there
			hint = remoteRexHint(agent, res)
		}
		msg := fmt.Sprintf("open in Rex (session %s): agentyard attach %s shows it here, or the app", res.Session, agent)
		if r == nil && pf.json {
			r, _ = pf.renderer(env, pos, false)
		}
		if r != nil && pf.json {
			detail := map[string]any{"session": res.Session, "session_id": res.SessionID, "windows": res.Windows, "rex_server": firstNonEmpty(res.RexServer, env.rexAddr())}
			if hint != "" {
				detail["hint"] = hint
			}
			r.Event(progress.Event{Time: time.Now(), Agent: agent, Op: progress.OpOpen, Step: progress.StepOpen, Status: progress.OK, Msg: msg, Detail: detail})
			return
		}
		if hint != "" {
			fmt.Fprintln(env.Stderr, hint)
		}
		fmt.Fprintf(env.Stdout, "%s: %s\n", agent, msg)
	}
	res, r, err := openAgent(ctx, env, lc, src, agent, pf)
	if err != nil {
		return err
	}
	finish(res, r)
	return nil
}

// openAgent asks the daemon for the agent's session, starting the agent if
// it's stopped. When the daemon streams progress, the start's steps show
// as they happen (r is then the renderer; nil without a stream).
func openAgent(ctx context.Context, env Env, lc lifecycler, src registry.Source, agent string, pf progressFlags) (control.OpenResult, *progress.Renderer, error) {
	switch start, err := env.askStart(ctx, src, agent, false); {
	case err != nil:
		return control.OpenResult{}, nil, err
	case !start:
		return control.OpenResult{}, nil, cancelled(agent, "started")
	}
	pos := []string{agent}
	st, err := subscribe(ctx, src, pos)
	if errors.Is(err, progress.ErrUnsupported) {
		res, err := lc.Open(ctx, agent)
		return res, nil, err
	}
	if err != nil {
		return control.OpenResult{}, nil, err
	}
	defer st.Close()
	r, err := pf.renderer(env, pos, false)
	if err != nil {
		return control.OpenResult{}, nil, err
	}
	type opened struct {
		res control.OpenResult
		err error
	}
	done := make(chan opened, 1)
	go func() {
		res, err := lc.Open(ctx, agent)
		done <- opened{res, err}
	}()
	var res control.OpenResult
	got, final := false, false
	idle := time.NewTimer(noProgressFor)
	defer idle.Stop()
	events := st.C
	for !got || (res.Started && !final) {
		select {
		case e, ok := <-events:
			if !ok {
				events = nil // the stream ended: just wait for the answer
				final = true
				continue
			}
			if e.Agent != agent {
				continue
			}
			r.Event(e)
			idle.Reset(noProgressFor)
			if e.Final() {
				final = true
			}
		case o := <-done:
			if o.err != nil {
				return control.OpenResult{}, r, o.err
			}
			res, got = o.res, true
		case <-idle.C:
			if got {
				final = true // it has a window; open is done, whatever the agent does next
			}
		case <-ctx.Done():
			return control.OpenResult{}, r, ctx.Err()
		}
	}
	return res, r, nil
}

// checkAgents fails with the list of agents (and a did-you-mean) when a
// name isn't in mesh.yaml, before any daemon is started or asked.
func (env Env) checkAgents(names ...string) error {
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := m.CheckAgent(n); err != nil {
			return err
		}
	}
	return nil
}

// startDaemon is the default Env.StartDaemon: `agentyard daemon` in the
// background, in its own session, logging to $AGENTYARD_HOME/agentyardd.log.
// It returns once the control socket answers.
func startDaemon(ctx context.Context, dir, rexServer string, spawn func(logFile string, args []string) (wait func() error, err error), dial func(context.Context, string) (registry.Source, error)) error {
	if err := config.SpaceOpen(dir); err != nil { // else a program that outlives it makes it again
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// A daemon that holds the home's lock but doesn't answer is starting,
	// or exiting (agentyard down, a restart): wait for it to answer or be
	// gone, rather than start one that can only find it there.
	if answered, err := waitHeldDaemon(ctx, dir, dial); answered || err != nil {
		return err
	}
	args := []string{"daemon"}
	if rexServer != "" {
		args = append(args, "-S", rexServer)
	}
	var from int64 // what this start writes to the log starts here
	if fi, err := os.Stat(daemon.LogFile(dir)); err == nil {
		from = fi.Size()
	}
	wait, err := spawn(daemon.LogFile(dir), args)
	if err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- wait() }()
	deadline := time.After(startWait)
	for {
		if _, err := dial(ctx, dir); err == nil {
			return nil
		}
		select {
		case err := <-exited:
			// Another was started at the same moment and holds the lock:
			// that one will do.
			if answered, werr := waitHeldDaemon(ctx, dir, dial); answered || werr != nil {
				return werr
			}
			return fmt.Errorf("it exited (%v): %s", err, exitReason(daemon.LogFile(dir), from, 3))
		case <-deadline:
			return fmt.Errorf("no answer after %v: see %s", startWait, daemon.LogFile(dir))
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// startWait is how long a daemon that was started, and runs, has to answer:
// a busy laptop took 24 s.
var startWait = 45 * time.Second

// heldEnds is how long a daemon that holds the lock without a socket has to
// answer (it's starting) or to be gone (it's ending).
var heldEnds = 5 * time.Second

// daemonEnds is how long a daemon that's asked to end has for it: it writes
// what it has and closes its files.
var daemonEnds = 10 * time.Second

// stuckEnds is daemonEnds for one that has just left a question unanswered
// for as long as the client waits: it may still end, but hardly will.
var stuckEnds = 2 * time.Second

// heldDaemon is daemon.Held: the tests replace it.
var heldDaemon = daemon.Held

// waitHeldDaemon waits, up to startWait, while a daemon holds dir's lock
// without answering (another command may have started it just now);
// answered says it answered meanwhile.
func waitHeldDaemon(ctx context.Context, dir string, dial func(context.Context, string) (registry.Source, error)) (answered bool, err error) {
	deadline := time.Now().Add(startWait)
	for heldDaemon(dir) {
		if _, err := dial(ctx, dir); err == nil {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("a daemon holds %s but hasn't answered for %v: see %s", daemon.PIDFile(dir), startWait, daemon.LogFile(dir))
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false, nil
}

// exitReason is why a daemon that exited at start did: the last n lines it
// wrote to the log after offset from, a JSON line as its message. Lines of
// earlier runs aren't its reason.
func exitReason(path string, from int64, n int) string {
	b, _ := os.ReadFile(path)
	if from < 0 || from > int64(len(b)) {
		from = 0
	}
	var out []string
	for l := range strings.SplitSeq(strings.TrimSpace(string(b[from:])), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		var j struct {
			Level string `json:"level"`
			Msg   string `json:"msg"`
		}
		if json.Unmarshal([]byte(l), &j) == nil && j.Msg != "" {
			l = j.Msg
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return "it wrote nothing to " + path
	}
	return strings.Join(out[max(0, len(out)-n):], "; ")
}

// SpawnDaemon is the real Env.StartDaemon: exe (this binary) runs
// `daemon` in the background, detached into its own session.
func SpawnDaemon(exe string, dial func(context.Context, string) (registry.Source, error)) func(ctx context.Context, dir, rexServer string) error {
	return func(ctx context.Context, dir, rexServer string) error {
		spawn := func(logFile string, args []string) (func() error, error) {
			f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			cmd := sys.Command(exe, args...)
			cmd.Stdout, cmd.Stderr = f, f
			if app := macperm.App(); app != "" { // macOS judges its agents by this app
				cmd.Env = append(os.Environ(), macperm.EnvApp+"="+app)
			}
			started, err := startDetached(cmd)
			if err != nil {
				return nil, err
			}
			return started.Wait, nil
		}
		return startDaemon(ctx, dir, rexServer, spawn, dial)
	}
}

// runDiscard is `agentyard discard <project>#<task>`: remove an ephemeral
// worker now, kept or not (its task fails if it's still open).
func runDiscard(ctx context.Context, args []string, env Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usagef("usage: agentyard discard <project>#<task>")
	}
	project, _, ok := spec.ParseWorker(args[0])
	if !ok {
		return usagef("discard %q: takes a worker, <project>#<task> (agentyard list --kind worker shows them)", args[0])
	}
	if err := env.checkAgents(project); err != nil {
		return err
	}
	lc, _, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	if err := lc.Stop(ctx, args[0]); err != nil { // stopping a worker discards it
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: discarded\n", args[0])
	return nil
}

// runDaemonRestart is `agentyard daemon restart`: have the daemon end,
// which leaves the agents running (the next daemon adopts them),
// and start this binary's in its place, e.g. after an upgrade, when the
// running one is an older build.
func runDaemonRestart(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("daemon restart", "daemon restart [--if-older]", env)
	ifOlder := fs.Bool("if-older", false, "only if a daemon runs and it's another build than this one (after an update)")
	if _, err := parseFlags(fs, args); err != nil {
		return flagErr(err)
	}
	if *ifOlder {
		src, err := env.Dial(ctx, env.dir())
		if errors.Is(err, registry.ErrNoDaemon) {
			fmt.Fprintln(env.Stdout, "no daemon runs: the next link or command starts this build's")
			return nil
		}
		if err != nil {
			return err
		}
		if st, ok := src.(statuser); ok {
			if s, err := st.Status(ctx); err == nil && s.Daemon != nil && !s.Daemon.Older(update.BuildID()) {
				fmt.Fprintf(env.Stdout, "the daemon (pid %d) already runs this build\n", s.Daemon.PID)
				return nil
			}
		}
	}
	old, err := env.restartDaemon(ctx)
	if err != nil {
		return err
	}
	pid, build, running := 0, "", 0
	if src, err := env.Dial(ctx, env.dir()); err == nil {
		if st, ok := src.(statuser); ok {
			if s, err := st.Status(ctx); err == nil && s.Daemon != nil {
				pid, build = s.Daemon.PID, s.Daemon.Build
				for addr, l := range s.Live {
					if l.State != state.Stopped && !strings.Contains(addr, "@") {
						running++
					}
				}
			}
		}
	}
	if old > 0 {
		fmt.Fprintf(env.Stdout, "restarted the daemon (pid %d → %d, build %s); %d agent(s) kept running\n", old, pid, build, running)
	} else {
		fmt.Fprintf(env.Stdout, "started the daemon (pid %d, build %s): none was running\n", pid, build)
	}
	return nil
}

// stopDaemon ends the running daemon, not its agents, and returns its pid (0:
// none ran).
func (env Env) stopDaemon(ctx context.Context) (int, error) {
	src, err := env.Dial(ctx, env.dir())
	for end := time.Now().Add(heldEnds); err != nil && heldDaemon(env.dir()) && time.Now().Before(end); src, err = env.Dial(ctx, env.dir()) {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	pid, within := 0, daemonEnds
	if err == nil {
		stuck := false
		if st, ok := src.(statuser); ok {
			s, err := st.Status(ctx)
			if stuck = errors.Is(err, control.ErrStuck) || errors.Is(err, control.ErrStranger) || errors.Is(err, io.EOF); err == nil && s.Daemon != nil {
				pid = s.Daemon.PID
			}
		}
		if stuck {
			within = stuckEnds
		}
		if stuck && !heldDaemon(env.dir()) { // its pid file may be of another process by now
			return 0, fmt.Errorf("something that isn't an agentyard daemon has %s: end it (lsof with that path names it) or remove that file, then try again", control.SocketPath(env.dir()))
		}
	} else if src = nil; !heldDaemon(env.dir()) {
		return 0, nil
	}
	if pid == 0 { // it doesn't say: its pid file
		b, _ := os.ReadFile(daemon.PIDFile(env.dir()))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid <= 0 {
		return 0, errors.New("a daemon runs, but its pid is unknown: stop it with agentyard down")
	}
	if _, err := env.endDaemon(ctx, src, pid, within); err != nil {
		return 0, fmt.Errorf("stopping the daemon (pid %d): %w", pid, err)
	}
	return pid, nil
}

// endDaemon has the daemon with this pid end: it's asked on its control
// socket (src; nil: it has none), the same on every OS and by the user's
// programs alone, and killed only if it still runs after within. A
// kill loses what it hadn't written yet; killed says it came to that.
func (env Env) endDaemon(ctx context.Context, src registry.Source, pid int, within time.Duration) (killed bool, err error) {
	if lc, ok := src.(lifecycler); ok {
		wctx, cancel := context.WithTimeout(ctx, within)
		defer cancel()
		// It may be gone before its answer is read; one that can't answer
		// has the time all the same.
		_ = lc.Shutdown(wctx)
		if waitExited(wctx, pid) {
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
	if err := killProcess(pid); err != nil && processAlive(pid) {
		return true, err
	}
	wctx, cancel := context.WithTimeout(ctx, exitWait)
	defer cancel()
	if !waitExited(wctx, pid) {
		return true, fmt.Errorf("it still runs %v after it was killed", exitWait)
	}
	return true, nil
}

// restartDaemon ends the running daemon (agents keep running) and starts
// this binary's. It returns the old daemon's pid (0: none ran).
func (env Env) restartDaemon(ctx context.Context) (int, error) {
	pid, err := env.stopDaemon(ctx)
	if err != nil {
		return 0, err
	}
	if env.StartDaemon == nil {
		return pid, errors.New("this agentyard can't start a daemon")
	}
	if err := env.StartDaemon(ctx, env.dir(), env.rexServer()); err != nil {
		// Another start can win the race once the old one is gone (a link
		// dialling in starts a daemon): a new daemon of this build is the
		// restart done. It holds the pid lock before it answers, so give it
		// a few seconds.
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
			if src, derr := env.Dial(ctx, env.dir()); derr == nil {
				if st, ok := src.(statuser); ok {
					if s, serr := st.Status(ctx); serr == nil && s.Daemon != nil && s.Daemon.PID != pid && !s.Daemon.Older(update.BuildID()) {
						return pid, nil
					}
				}
			}
			select {
			case <-ctx.Done():
				return pid, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		return pid, fmt.Errorf("starting the daemon: %w", err)
	}
	return pid, nil
}
