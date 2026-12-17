package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/smolmesh/smolmesh/internal/audit"
	"github.com/smolmesh/smolmesh/internal/checkpoint"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/daemon"
	"github.com/smolmesh/smolmesh/internal/disk"
	"github.com/smolmesh/smolmesh/internal/driver/smolvm"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/template"
)

// runLog is `smolmesh log [-f] [--trace T] [--task T] [--agent A] [--kind K] [-n N] [--json]`.
func runLog(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("log", "log [-f] [--trace T] [--task T] [--agent A] [--kind K] [-n N] [--json]  (sentences on a terminal; columns in a pipe)", env)
	follow := fs.Bool("f", false, "keep printing new entries")
	var f audit.Filter
	fs.StringVar(&f.Trace, "trace", "", "only this trace")
	fs.StringVar(&f.Task, "task", "", "only this task")
	fs.StringVar(&f.Agent, "agent", "", "only this agent")
	fs.StringVar(&f.Kind, "kind", "", "only this kind of entry (e.g. delivered)")
	last := fs.Int("n", 0, "only the last N entries (before -f)")
	asJSON := fs.Bool("json", false, "JSON Lines")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("log takes no arguments (got %q); --agent %s shows one agent's entries", pos[0], pos[0])
	}
	if f.Agent != "" {
		if err := env.checkAgents(f.Agent); err != nil {
			return err
		}
	}
	path := daemon.AuditFile(env.dir())
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(env.Stderr, "smolmesh: no audit log yet (the daemon writes "+path+")")
		return nil
	}
	db, err := audit.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	loc := time.Local
	if l, err := time.LoadLocation(env.TZ); err == nil && env.TZ != "" {
		loc = l
	}
	var human *logPrinter
	if env.IsTTY && !*asJSON {
		human = newLogPrinter(env.Stdout, loc, useColor(env), time.Now())
	}
	print := func(e audit.Entry) {
		if human != nil {
			human.print(e)
			return
		}
		if *asJSON {
			b, _ := json.Marshal(e)
			fmt.Fprintf(env.Stdout, "%s\n", b)
			return
		}
		detail := ""
		if len(e.Detail) > 0 {
			b, _ := json.Marshal(e.Detail)
			detail = string(b)
		}
		fmt.Fprintf(env.Stdout, "%s  %-15s %-10s %-6s %-6s %s\n", e.At.In(loc).Format("2006-01-02 15:04:05.000"), e.Kind, dash(e.Agent), dash(e.Task), dash(e.Trace), detail)
	}
	entries, err := db.Query(ctx, f)
	if err != nil {
		return err
	}
	if human != nil { // creation times and the column width, before -n cuts
		for _, e := range entries {
			human.see(e)
		}
	}
	if *last > 0 && len(entries) > *last {
		entries = entries[len(entries)-*last:]
	}
	for _, e := range entries {
		print(e)
		f.After = e.ID
	}
	for *follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(500 * time.Millisecond):
		}
		entries, err := db.Query(ctx, f)
		if err != nil {
			return err
		}
		for _, e := range entries {
			print(e)
			f.After = e.ID
		}
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// localSpec resolves one local agent.
func (env Env) localSpec(name string) (*spec.Spec, error) {
	m, err := env.loadMesh()
	if err != nil {
		return nil, err
	}
	s, err := spec.Resolve(m, name)
	if err != nil {
		return nil, err
	}
	if !s.Local() {
		return nil, fmt.Errorf("%s runs on %s; run this there", s.Address(), s.Host)
	}
	return s, nil
}

// liveState is the agent's state from a running daemon (no autostart);
// "" when no daemon runs.
func (env Env) liveState(ctx context.Context, addr string) (state.State, error) {
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	live, err := src.Live(ctx)
	if err != nil {
		return "", err
	}
	if l := live[addr]; l.State == state.Error && l.StateReason.StartFailed() {
		return state.Stopped, nil // its start failed: nothing runs it
	}
	return live[addr].State, nil
}

// runRollback is `smolmesh rollback <agent> <task>`: restore the project
// folder to the checkpoint taken before the task (§4.2).
func runRollback(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("rollback", "rollback [--force] <agent> <task>", env)
	force := fs.Bool("force", false, "even while the agent is working")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 {
		return usagef("usage: smolmesh rollback <agent> <task>")
	}
	s, err := env.localSpec(pos[0])
	if err != nil {
		return err
	}
	if s.Path == "" {
		return fmt.Errorf("%s has no project folder", s.Address())
	}
	st, err := env.liveState(ctx, s.Address())
	if err != nil {
		return err
	}
	if !*force && (st == state.Working || st == state.Waiting || st == state.Blocked) {
		return fmt.Errorf("%s is %s: stop it first, or pass --force", s.Address(), st)
	}
	saved, err := checkpoint.Git{}.Restore(ctx, s.Path, pos[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: restored %s to before %s; what it replaced is saved at %s (%s)\n", s.Address(), s.Path, pos[1], checkpoint.RollbackRef(pos[1]), short(saved))
	return nil
}

func short(sha string) string { return sha[:min(len(sha), 12)] }

// runBuild is `smolmesh build [project]`: build missing templates ahead of
// the next spawn. It builds in this process (no daemon needed) and shows
// the same progress events a spawn's build does.
func runBuild(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("build", "build [--json] [-q] [-v] [--color auto|always|never] [project]", env)
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usagef("usage: smolmesh build [project]")
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return err
	}
	var names []string
	for _, s := range specs {
		if s.Local() && (len(pos) == 0 || s.Address() == pos[0]) {
			names = append(names, s.Address())
		}
	}
	if len(names) == 0 && len(pos) == 1 {
		if err := m.CheckAgent(pos[0]); err != nil {
			return err
		}
		return fmt.Errorf("%s runs on another host; build it there", pos[0])
	}
	r, err := pf.renderer(env, names, false)
	if err != nil {
		return err
	}
	b := &template.Builder{VM: smolvm.New(env.dir()), Disk: env.diskCheck(m)}
	done := map[string]string{} // hash → the agent it was built for
	for _, s := range specs {
		if !slices.Contains(names, s.Address()) {
			continue
		}
		rep := progress.NewReporter(progress.SinkFunc(r.Event), s.Address(), progress.OpBuild, nil)
		p, err := spec.PlanSpawn(s, spec.Env{Dir: env.dir(), TZ: env.TZ})
		if err != nil {
			rep.Fail(progress.StepSpec, "", err, "smolmesh spec "+s.Address(), nil)
			return err
		}
		h := p.Template.Hash
		detail := map[string]any{"hash": h, "path": p.Template.Path}
		if by, ok := done[h]; ok {
			detail["shared_with"] = by
			rep.Skip(progress.StepTemplate, fmt.Sprintf("template %s is shared with %s (done above)", h, by), detail)
			continue
		}
		done[h] = s.Address()
		if ok, err := b.Have(ctx, p.Template); err != nil {
			return err
		} else if ok {
			detail["cached"] = true
			rep.OK(progress.StepTemplate, "template "+h+" is cached: nothing to build", detail)
			continue
		}
		detail["cached"] = false
		rep.Start(progress.StepTemplate, fmt.Sprintf("building template %s from %s (about a minute)", h, or(s.Toolchain.Image, "the default image")), detail)
		if err := b.Build(progress.With(ctx, rep), p.Template); err != nil {
			step := rep.Current()
			hint := "smolmesh build " + s.Address() + " -v shows each step's output"
			var ns *disk.ErrNoSpace
			if errors.As(err, &ns) {
				hint = ns.Hint()
			}
			rep.Fail(step, "build failed: "+err.Error(), err, hint, nil)
			return err
		}
		rep.OK(progress.StepTemplate, "built "+config.AbbrevPath(p.Template.Path, env.UserHome), detail)
	}
	return nil
}

// runReset is `smolmesh reset <project> --yes`: wipe the agent's state
// (its logins, conversation history and harness memory). The agent must
// be stopped.
// resetter is a daemon connection that can drop an agent's tasks.
type resetter interface {
	Reset(ctx context.Context, agent string) (control.ResetResult, error)
}

func runReset(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("reset", "reset <project> --yes", env)
	yes := fs.Bool("yes", false, "really wipe it")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: smolmesh reset <project> --yes")
	}
	s, err := env.localSpec(pos[0])
	if err != nil {
		return err
	}
	dir := s.StateDir(env.dir())
	if !*yes {
		return usagef("reset wipes %s (logins, conversation history, harness memory): add --yes", dir)
	}
	st, err := env.liveState(ctx, s.Address())
	if err != nil {
		return err
	}
	if st != "" && st != state.Stopped {
		return fmt.Errorf("%s is %s: smolmesh stop %s first", s.Address(), st, s.Address())
	}
	if st == "" { // no daemon: ask smolvm
		if m, err := smolvm.New(env.dir()).Machine(ctx, s.Name+"-agent"); err == nil && m.Running {
			return fmt.Errorf("%s's VM is running: smolmesh stop %s first", s.Address(), s.Address())
		}
	}
	if st != "" { // a daemon runs: it drops the agent's tasks first
		if src, err := env.Dial(ctx, env.dir()); err == nil {
			if rs, ok := src.(resetter); ok {
				res, err := rs.Reset(ctx, s.Address())
				if err != nil && !strings.Contains(err.Error(), "unknown method") { // an older daemon: wipe as before
					return err
				}
				for _, l := range []struct {
					what string
					ids  []string
				}{{"failed back to their senders", res.Failed}, {"cancelled", res.Cancelled}, {"held replies dropped", res.Dropped}} {
					if len(l.ids) > 0 {
						fmt.Fprintf(env.Stdout, "%s: %s: %s\n", s.Address(), l.what, strings.Join(l.ids, ", "))
					}
				}
			}
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: wiped %s\n", s.Address(), dir)
	return nil
}
