package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
)

// sheller is a daemon connection that opens shells (control.Client).
type sheller interface {
	Shell(ctx context.Context, p control.ShellParams) (control.ShellResult, error)
}

// runShell is `agentyard shell <project> [--host] [-- cmd…]`: a new window
// in the project's Rex session running a login shell (or cmd) in its VM,
// as agent in /workspace, the agent started first if it's stopped; with
// --host, a Mac shell in the project folder instead. The window is shown
// in Rex.app.
func runShell(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("shell", "shell [--host] [--no-focus] [--json] [-q] [-v] [--color auto|always|never] <project> [-- cmd…]", env)
	host := fs.Bool("host", false, "a Mac shell in the project folder, not one in its VM")
	noFocus := fs.Bool("no-focus", false, "don't ask Rex.app to show the window")
	var pf progressFlags
	pf.register(fs)
	var cmd []string
	if i := indexOf(args, "--"); i >= 0 {
		args, cmd = args[:i], args[i+1:]
	}
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard shell <project> [--host] [-- cmd…]")
	}
	agent := pos[0]
	if err := env.checkAgents(agent); err != nil {
		return err
	}
	_, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	sh, ok := src.(sheller)
	if !ok {
		return errors.New("this daemon can't open shells; restart it (agentyard down, then agentyard up)")
	}
	call := func() (control.ShellResult, error) {
		res, err := sh.Shell(ctx, control.ShellParams{Agent: agent, Host: *host, Command: cmd, NoFocus: *noFocus})
		if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodShell) {
			err = errors.New("the running daemon is older than this agentyard and can't open shells; restart it (agentyard down, then agentyard up)")
		}
		return res, err
	}
	var res control.ShellResult
	var r *progress.Renderer
	st, err := subscribe(ctx, src, pos)
	switch {
	case errors.Is(err, progress.ErrUnsupported):
		if res, err = call(); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		defer st.Close()
		if r, err = pf.renderer(env, pos, false); err != nil {
			return err
		}
		if res, err = awaitWithProgress(ctx, st, r, agent, call, func(r control.ShellResult) bool { return r.Started }); err != nil {
			return err
		}
	}

	where := "in its VM"
	switch {
	case res.Host && isOrchestrator(env, agent):
		where = "on the Mac, in your home folder (an orchestrator has no folder of its own)"
	case res.Host:
		where = "on the Mac, in the project folder"
	case res.RemoteHost == "" && unisolated(env):
		where = "in the project folder (this machine has no sandbox: it runs as you)"
	}
	msg := fmt.Sprintf("opened window %s %s (session %s)", res.Window, where, res.Session)
	focused, hint := false, ""
	switch {
	case res.RemoteHost != "": // on another host: its daemon opened it there
		hint = remoteRexHint(agent, res.OpenResult)
	case res.RexServer != "":
		hint = rexVMAttach(env, agent, res.Session, res.RexServer)
	case !*noFocus:
		focused, hint = focusInRex(ctx, env, res.Session, res.SessionID, res.WindowID)
	}
	if r == nil && pf.json {
		r, _ = pf.renderer(env, pos, false)
	}
	if r != nil && pf.json {
		detail := map[string]any{"session": res.Session, "session_id": res.SessionID, "window": res.Window, "window_id": res.WindowID, "block": res.Block, "host": res.Host, "started": res.Started, "rex_server": firstNonEmpty(res.RexServer, env.rexServer()), "focused": focused}
		if hint != "" {
			detail["hint"] = hint
		}
		r.Event(progress.Event{Time: time.Now(), Agent: agent, Op: progress.OpOpen, Step: progress.StepOpen, Status: progress.OK, Msg: msg, Detail: detail})
		return nil
	}
	if hint != "" {
		fmt.Fprintln(env.Stderr, hint)
	}
	fmt.Fprintf(env.Stdout, "%s: %s\n", agent, msg)
	return nil
}

// awaitWithProgress runs call while rendering the agent's progress events,
// as open does: once call has answered it returns, unless the call started
// the agent, in which case it waits for the start's final event (or a
// quiet spell).
func awaitWithProgress[T any](ctx context.Context, st *control.EventStream, r *progress.Renderer, agent string, call func() (T, error), started func(T) bool) (T, error) {
	type answer struct {
		res T
		err error
	}
	done := make(chan answer, 1)
	go func() {
		res, err := call()
		done <- answer{res, err}
	}()
	var res T
	got, final := false, false
	idle := time.NewTimer(noProgressFor)
	defer idle.Stop()
	events := st.C
	for !got || (started(res) && !final) {
		select {
		case e, ok := <-events:
			if !ok {
				events, final = nil, true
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
		case a := <-done:
			if a.err != nil {
				return res, a.err
			}
			res, got = a.res, true
		case <-idle.C:
			if got {
				final = true
			}
		case <-ctx.Done():
			return res, ctx.Err()
		}
	}
	return res, nil
}

// rexVMAttach says how to see a rex: vm session, which lives on the VM's
// own Rex server, in Rex.app. agentyard never adds the host itself (it's
// the user's Rex config).
func rexVMAttach(env Env, agent, session, server string) string {
	shown := server
	if p, ok := strings.CutPrefix(server, "unix://"); ok {
		shown = "unix://" + config.AbbrevPath(p, env.UserHome)
	}
	return fmt.Sprintf("%s's session lives on the Rex server in its VM (rex: vm), at %s. In this terminal: agentyard attach %s\n"+
		"To see it in Rex.app instead, once:\n"+
		"  rex hosts add %s-vm %s\n"+
		"then pick host %s-vm in Rex.app and open session %s.",
		agent, shown, agent, agent, server, agent, session)
}

func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return -1
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// isOrchestrator reports whether agent is one of the mesh's orchestrators.
func isOrchestrator(env Env, agent string) bool {
	m, err := env.loadMesh()
	return err == nil && m.Orchestrator(agent) != nil
}
