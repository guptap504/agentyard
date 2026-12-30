package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/store"
)

// `agentyard guest uninstall [--list] [--purge] [--timeout D]` is the
// Windows uninstaller's (and an upgrade's) clean stop: plumbing, not a
// command for people. Without --list it quits the app, stops every agent
// and its VM or sandbox and then the daemon (agentyard down), stops
// agentyard's own Rex server, and ends what's left of agentyard's own
// processes from this install, so its files can be removed. It never
// starts a daemon, and never touches a Rex server agentyard didn't start
// (your own sessions). --purge then removes this agentyard home (agents'
// state, the logins it stored, the browser's sign-ins, settings). --list only prints the agents
// that run, one a line, for the uninstaller to ask about.

// StopOwnRex stops the Rex server agentyard runs for home, when it runs
// one of its own (never another): the daemon's own Rex server sets it.
// nil: there's none to stop.
var StopOwnRex func(ctx context.Context, home string) error

// The seams the tests replace: this agentyard's processes (the app and
// agentyard, started from dir, this one left out), ending one, and
// whether one still runs.
var (
	ownProcesses = ownProcs
	processAlive = rexhome.Alive
	killProcess  = func(pid int) error {
		p, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		return p.Kill()
	}
	selfExe = os.Executable
)

func runUninstall(ctx context.Context, args []string, env Env) int {
	fs := flag.NewFlagSet("guest uninstall", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	list := fs.Bool("list", false, "print the agents that run, one a line; change nothing")
	purge := fs.Bool("purge", false, "then remove this agentyard home")
	timeout := fs.Duration("timeout", time.Minute, "how long agents and the daemon get to stop before they're ended")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(env.Stderr, "usage: agentyard guest uninstall [--list] [--purge] [--timeout D]")
		return exitUsage
	}
	if *list {
		for _, a := range runningAgents(ctx, env) {
			fmt.Fprintln(env.Stdout, a)
		}
		return exitOK
	}
	say := func(l string) { fmt.Fprintln(env.Stdout, l) }
	if err := stopAgentyard(ctx, env, nil, stopOptions{Timeout: *timeout, Force: true, App: true}, say); err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest uninstall:", err)
		if !*purge {
			return exitFail
		}
	}
	if *purge {
		if err := purgeHome(env); err != nil {
			fmt.Fprintln(env.Stderr, "agentyard guest uninstall:", err)
			return exitFail
		}
		fmt.Fprintln(env.Stdout, "removed "+env.dir())
	}
	return exitOK
}

// runningAgents are this machine's agents that run now (an agent on
// another host isn't stopped here), sorted. Agents run on without a daemon
// (one that was killed), and their stop ends them all the same: then these
// are the ones that may run.
func runningAgents(ctx context.Context, env Env) []string {
	var live map[string]registry.Live
	note := ""
	src, err := env.Dial(ctx, env.dir())
	if err == nil {
		live, err = src.Live(ctx)
	}
	if err != nil {
		m, merr := env.loadMesh()
		if merr != nil {
			return nil
		}
		specs, serr := spec.ResolveAll(m)
		if serr != nil {
			return nil
		}
		live, note = env.offlineLive(ctx, specs), " (it may: agentyard's daemon isn't running to tell)"
	}
	var out []string
	for a, l := range live {
		if strings.Contains(a, "@") || l.State == state.Stopped || l.State == "" {
			continue
		}
		out = append(out, a+note)
	}
	slices.Sort(out)
	return out
}

// stopOptions say how far stopAgentyard goes.
type stopOptions struct {
	// Timeout is how long the agents and the daemon get to stop.
	Timeout time.Duration
	// Force ends what doesn't stop: the daemon by its pid, this home's VMs
	// that still run, what's left of this install's processes (the
	// uninstaller, whose files must go).
	Force bool
	// App quits this install's app first, so nothing starts the daemon
	// again meanwhile (the uninstaller; the app's own Stop agentyard…
	// quits itself once it's done).
	App bool
}

// stopAgentyard is agentyard's whole stop: every local agent with its VM
// or sandbox, then the daemon (its down), then agentyard's own Rex server
// (StopOwnRex: never one agentyard didn't start). agentyard down, the
// app's Stop agentyard… and the Windows uninstaller all stop through it,
// so they stop the same things. src is the daemon (nil: dial it, never
// starting one). say gets a line per thing done. Agents on other
// machines keep running: their own daemons run them.
func stopAgentyard(ctx context.Context, env Env, src registry.Source, o stopOptions, say func(string)) error {
	sayf := func(f string, a ...any) { say(fmt.Sprintf(f, a...)) }
	var dirs []string // this install's
	if o.App || o.Force {
		if exe, err := selfExe(); err == nil {
			if r, err := filepath.EvalSymlinks(exe); err == nil {
				exe = r
			}
			dirs = append(dirs, filepath.Dir(exe))
		}
		if _, ok := store.Current(); ok {
			dirs = append(dirs, store.Dir(env.UserHome))
		}
	}
	own := func() (out []ownProc) {
		for _, d := range dirs {
			ps, _ := ownProcesses(d)
			out = append(out, ps...)
		}
		return out
	}
	var errs []error

	// 1. The app first, so nothing starts the daemon again meanwhile.
	if o.App {
		for _, p := range appProcesses(own()) {
			if err := killProcess(p); err == nil {
				sayf("quit the app (pid %d)", p)
			}
		}
	}

	// 2. Every agent, then the daemon (it exits once it has answered).
	// Forced, the whole stop has the timeout; otherwise the agents take
	// as long as they take, and the daemon then has it to exit.
	sctx, cancel := ctx, context.CancelFunc(func() {})
	if o.Force {
		sctx, cancel = context.WithTimeout(ctx, o.Timeout)
	}
	defer cancel()
	if src == nil {
		if s, err := env.Dial(sctx, env.dir()); err == nil {
			src = s
		} else if !errors.Is(err, registry.ErrNoDaemon) {
			errs = append(errs, err)
		}
	}
	if src != nil {
		pid := daemonPID(sctx, env, src)
		stopped := false
		if lc, ok := src.(lifecycler); ok {
			res, err := lc.Down(sctx)
			for _, a := range slices.Sorted(maps.Keys(res)) {
				sayf("%s: %s", a, res[a])
			}
			if err == nil {
				wctx, cancel := sctx, context.CancelFunc(func() {})
				if !o.Force {
					wctx, cancel = context.WithTimeout(ctx, o.Timeout)
				}
				// Gone from its socket isn't gone: it still writes its last
				// log line and closes its files, which can't be removed
				// on Windows while they're open.
				stopped = waitNoDaemon(wctx, env) && waitExited(wctx, pid)
				cancel()
			} else {
				errs = append(errs, fmt.Errorf("stopping the agents: %w", err))
			}
		} else {
			errs = append(errs, errors.New("this daemon can't stop agents"))
		}
		switch {
		case stopped:
			say("daemon: stopped")
		case !o.Force:
			if len(errs) == 0 {
				errs = append(errs, errors.New("the daemon is still running after down"))
			}
		case pid <= 0:
			errs = append(errs, errors.New("the daemon didn't stop, and its pid is unknown"))
		default:
			// The agents' stop didn't end, or the daemon's own.
			switch killed, err := env.endDaemon(ctx, src, pid, daemonEnds); {
			case err != nil:
				errs = append(errs, fmt.Errorf("ending the daemon (pid %d): %w", pid, err))
			case killed:
				sayf("ended the daemon (pid %d): it didn't stop in %s", pid, o.Timeout)
			default:
				say("daemon: stopped")
			}
		}
	}

	// 3. This home's VMs that still run (a daemon that was ended, or one
	// that died).
	if o.Force {
		errs = append(errs, stopOwnVMs(ctx, env, sayf)...)
	}

	// 4. agentyard's own Rex server, never another.
	if StopOwnRex != nil {
		if err := StopOwnRex(ctx, env.dir()); err != nil {
			errs = append(errs, fmt.Errorf("stopping agentyard's Rex server: %w", err))
		}
	}

	// 5. What's left of this install's processes (an unisolated agent's
	// agentyard guest launch, a hook), so its files can go.
	if o.Force {
		var ended []int
		for _, p := range own() {
			if err := killProcess(p.PID); err == nil {
				sayf("ended %s (pid %d)", p.Name, p.PID)
				ended = append(ended, p.PID)
			}
		}
		waitAllExited(ctx, ended)
	}
	return errors.Join(errs...)
}

// exitWait is how long a process that was ended gets to be gone (its
// files closed) before the stop goes on without it.
const exitWait = 10 * time.Second

// waitExited waits for pid to exit; pid <= 0 (unknown) counts as gone.
func waitExited(ctx context.Context, pid int) bool {
	for pid > 0 && processAlive(pid) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
}

// waitAllExited waits, up to exitWait, for the processes that were ended
// to be gone: ending one only asks for it.
func waitAllExited(ctx context.Context, pids []int) {
	ctx, cancel := context.WithTimeout(ctx, exitWait)
	defer cancel()
	for _, pid := range pids {
		waitExited(ctx, pid)
	}
}

// ownProc is one of this install's running programs.
type ownProc struct {
	PID  int
	Name string // its file name: agentyard.exe, agentyard-gui.exe
}

// appProcesses are the app's pids among this install's processes.
func appProcesses(ps []ownProc) []int {
	var out []int
	for _, p := range ps {
		if strings.HasPrefix(strings.ToLower(p.Name), "agentyard-gui") {
			out = append(out, p.PID)
		}
	}
	return out
}

// daemonPID is the running daemon's pid: what it says, else its pid file.
func daemonPID(ctx context.Context, env Env, src registry.Source) int {
	if st, ok := src.(statuser); ok {
		if s, err := st.Status(ctx); err == nil && s.Daemon != nil && s.Daemon.PID > 0 {
			return s.Daemon.PID
		}
	}
	b, _ := os.ReadFile(filepath.Join(env.dir(), "agentyardd.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// waitNoDaemon waits for the daemon to stop answering (it exits after
// down answers).
func waitNoDaemon(ctx context.Context, env Env) bool {
	for {
		if _, err := env.Dial(ctx, env.dir()); errors.Is(err, registry.ErrNoDaemon) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// stopOwnVMs stops the smolvm machines this home made that still run.
func stopOwnVMs(ctx context.Context, env Env, say func(string, ...any)) []error {
	if env.Smolvm == nil {
		return nil
	}
	if m, ok := setup.Load(env.dir()); ok && m.Smolvm == nil {
		return nil // this home doesn't use smolvm
	}
	stopper, ok := env.Smolvm.(interface {
		Stop(ctx context.Context, name string) error
	})
	if !ok {
		return nil
	}
	ms, err := env.Smolvm.Machines(ctx)
	if err != nil {
		return nil // no smolvm here, or it doesn't answer: nothing of ours runs in it
	}
	id := spec.HomeID(env.dir())
	var errs []error
	for _, m := range ms {
		if !m.Running() || m.Labels[spec.LabelHome] != id {
			continue
		}
		if err := stopper.Stop(ctx, m.Name); err != nil {
			errs = append(errs, fmt.Errorf("stopping VM %s: %w", m.Name, err))
			continue
		}
		say("stopped VM %s", m.Name)
	}
	return errs
}

// purgeHome removes this agentyard home, when it is one: never the user's
// home, a drive or a folder agentyard didn't make.
func purgeHome(env Env) error {
	dir, err := filepath.Abs(env.dir())
	if err != nil {
		return err
	}
	clean := filepath.Clean(dir)
	if clean == filepath.Clean(env.UserHome) || clean == filepath.Dir(clean) || len(clean) < 4 {
		return fmt.Errorf("not removing %s: it isn't an agentyard home", dir)
	}
	ours := false
	for _, f := range []string{config.MeshFile(dir), filepath.Join(dir, "runtime"), filepath.Join(dir, "agentyardd.log")} {
		if _, err := os.Stat(f); err == nil {
			ours = true
		}
	}
	if !ours {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("not removing %s: it has none of an agentyard home's files", dir)
	}
	// A program that has just exited may still hold a file for a moment
	// on Windows (sharing violations), so a failure is tried again.
	for range purgeTries - 1 {
		if err := os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(purgeRetry)
	}
	return os.RemoveAll(dir)
}

// purgeTries and purgeRetry bound purgeHome's tries: about 5 s in all.
var (
	purgeTries = 20
	purgeRetry = 250 * time.Millisecond
)
