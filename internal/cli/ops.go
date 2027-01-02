package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/driver/gvisor"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/template"
)

// runLog is `agentyard log [-f] [--trace T] [--task T] [--agent A] [--kind K] [-n N] [--json]`.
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
		fmt.Fprintln(env.Stderr, "agentyard: no audit log yet (the daemon writes "+path+")")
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
	if human != nil && f.Task != "" {
		writeTaskFooter(env.Stdout, f.Task, entries)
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

// runRollback is `agentyard rollback <agent> <task> [--yes] [--force]`:
// show what restoring the project folder to the checkpoint taken before
// the task would undo (its commits and diffstat), and with --yes do it.
// It refuses while the agent is working, or while the folder has
// uncommitted changes, unless --force; either way what it replaces is
// kept at refs/agentyard/undone/<task>.
func runRollback(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("rollback", "rollback <agent> <task> [--yes] [--force]  (without --yes it only shows what it would undo)", env)
	yes := fs.Bool("yes", false, "roll back (without it, only show what would be undone)")
	force := fs.Bool("force", false, "even while the agent is working, or with uncommitted changes in the folder")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 {
		return usagef("usage: agentyard rollback <agent> <task> [--yes] [--force]")
	}
	s, err := env.localSpec(pos[0])
	if err != nil {
		return err
	}
	if s.Path == "" {
		return fmt.Errorf("%s has no project folder of its own (an orchestrator's projects are rolled back through their own agents)", s.Address())
	}
	task, where := pos[1], config.AbbrevPath(s.Path, env.UserHome)
	gitDir, undoDir := where, where // the folder as a git command here names it
	if runtime.GOOS == "windows" {
		gitDir, undoDir = `"`+s.Path+`"`, s.Path // no ~ in cmd or PowerShell
	}
	g := checkpoint.Git{}
	pv, err := g.Preview(ctx, s.Path, task)
	if err != nil {
		// A worker's task never touched the checkout: it landed as a branch.
		branch := spec.WorkerBranch(task)
		if checkpoint.HasBranch(ctx, s.Path, branch) {
			return fmt.Errorf("%s ran in an ephemeral worker and landed as branch %s; %s itself wasn't touched, so there's nothing to roll back (git -C %s branch -D %s drops the branch)", task, branch, where, gitDir, branch)
		}
		return err
	}
	w := env.Stdout
	if pv.Nothing() {
		fmt.Fprintf(w, "%s: nothing to undo: %s is the same as at the checkpoint before %s (%s)\n", s.Address(), where, task, short7(pv.Checkpoint))
		return nil
	}
	writeRollbackPreview(w, s.Address(), where, task, pv)
	// Refusals, unless --force.
	l, err := env.liveOf(ctx, s.Address())
	if err != nil {
		return err
	}
	var refuse []string
	switch {
	case l == nil:
	case l.State == state.Working || l.State == state.Waiting || l.State == state.Blocked || l.State == state.Starting:
		what := string(l.State)
		if l.Task != nil {
			what += " on " + *l.Task
		}
		refuse = append(refuse, fmt.Sprintf("%s is %s in that folder: let it finish, or agentyard stop %s", s.Address(), what, s.Address()))
	}
	if len(pv.Dirty) > 0 {
		refuse = append(refuse, fmt.Sprintf("%s has uncommitted changes (%s): commit or stash them first", where, plural(len(pv.Dirty), "path")))
	}
	if len(refuse) > 0 && !*force {
		return fmt.Errorf("not rolling back: %s. --force rolls back anyway (what it replaces is kept at %s)", strings.Join(refuse, "; "), checkpoint.UndoneRef(task))
	}
	if !*yes {
		fmt.Fprintf(w, "Nothing changed yet: agentyard rollback %s %s --yes rolls back.\n", s.Address(), task)
		return nil
	}
	saved, err := g.Restore(ctx, s.Path, task)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s: rolled %s back to before %s.\n", s.Address(), where, task)
	fmt.Fprintf(w, "What it replaced is kept at %s (%s). To get it back:\n  %s\n", checkpoint.UndoneRef(task), short7(saved), checkpoint.UndoCommand(undoDir, task))
	return nil
}

// writeRollbackPreview says what a rollback undoes: the commits since the
// checkpoint and the files that differ from it.
func writeRollbackPreview(w io.Writer, addr, where, task string, pv checkpoint.Preview) {
	fmt.Fprintf(w, "agentyard rollback %s %s puts %s back to the checkpoint taken before %s (%s", addr, task, where, task, short7(pv.Checkpoint))
	if pv.Base != "" {
		fmt.Fprintf(w, ", on top of %s", short7(pv.Base))
	}
	fmt.Fprintln(w, ").")
	if n := len(pv.Commits); n > 0 {
		on := ""
		if pv.Branch != "" {
			on = " from " + pv.Branch
		}
		fmt.Fprintf(w, "It removes %s%s:\n", plural(n, "commit"), on)
		for _, c := range pv.Commits {
			fmt.Fprintf(w, "  %s\n", c)
		}
	}
	if pv.DiffStat != "" {
		fmt.Fprintln(w, "and these changes since the checkpoint (uncommitted ones included):")
		for l := range strings.SplitSeq(pv.DiffStat, "\n") {
			fmt.Fprintf(w, "  %s\n", strings.TrimSpace(l))
		}
	}
	if len(pv.Dirty) > 0 {
		fmt.Fprintf(w, "%s has uncommitted changes now (%s); they're replaced too.\n", where, plural(len(pv.Dirty), "path"))
	}
	fmt.Fprintf(w, "Nothing is lost: what it replaces is kept at %s.\n", checkpoint.UndoneRef(task))
}

func short7(sha string) string { return sha[:min(len(sha), 7)] }

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// liveOf is the agent's live record from a running daemon (no autostart);
// nil when no daemon runs.
func (env Env) liveOf(ctx context.Context, addr string) (*registry.Live, error) {
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	live, err := src.Live(ctx)
	if err != nil {
		return nil, err
	}
	l, ok := live[addr]
	if !ok {
		return nil, nil
	}
	return &l, nil
}

// runBuild is `agentyard build [project]`: build missing templates ahead of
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
		return usagef("usage: agentyard build [project]")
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
	if specs, err = env.approvedSpecs(ctx, m, names); err != nil {
		return err
	}
	r, err := pf.renderer(env, names, false)
	if err != nil {
		return err
	}
	vmb := &template.Builder{VM: smolvm.New(env.dir()), Disk: env.diskCheck(m), Memory: sys.MemoryNow}
	var ctrb *template.Builder  // isolation: devcontainer's, made when one needs it
	done := map[string]string{} // hash and layers → the agent they were built for
	for _, s := range specs {
		if !slices.Contains(names, s.Address()) {
			continue
		}
		rep := progress.NewReporter(progress.SinkFunc(r.Event), s.Address(), progress.OpBuild, nil)
		if len(s.Held) > 0 {
			rep.Warn(progress.StepSpec, "built without what its "+config.SpecFileName+" asks for, which you haven't allowed (agentyard approve "+s.Address()+"): "+plaintext.Visible(strings.Join(s.Held, "; ")), map[string]any{"held": s.Held})
		}
		penv := spec.Env{Dir: env.dir(), TZ: env.TZ}
		hostIsolation(env, &penv)
		p, err := spec.PlanSpawn(s, penv)
		if err != nil {
			rep.Fail(progress.StepSpec, "", err, "agentyard spec "+s.Address(), nil)
			return err
		}
		if p.Isolation == spec.IsolationNone {
			rep.Skip(progress.StepTemplate, "no template: without isolation the agent uses this machine's own tools", nil)
			continue
		}
		b := vmb
		if p.Isolation == spec.IsolationContainer {
			if ctrb == nil {
				ctr, err := env.containerCLI(ctx)
				if err != nil {
					return err
				}
				ctrb = &template.Builder{VM: ctr, Disk: env.diskCheck(m)}
			}
			b = ctrb
		}
		if p.Isolation == spec.IsolationGVisor {
			g := env.gvisorCLI()
			if g == nil {
				return errors.New("isolation: gvisor: gVisor isn't set up here (agentyard setup)")
			}
			b = &template.Builder{VM: g, Disk: env.diskCheck(m)}
		}
		h := p.Template.Hash
		var keys, missing []string
		for _, l := range p.Template.Layers {
			keys = append(keys, l.Key)
			if !template.HaveLayer(l) {
				missing = append(missing, l.Title)
			}
		}
		detail := map[string]any{"hash": h, "path": p.Template.Path, "layers": keys}
		id := h + " " + p.Template.Image + " " + strings.Join(keys, " ")
		if by, ok := done[id]; ok {
			detail["shared_with"] = by
			rep.Skip(progress.StepTemplate, fmt.Sprintf("template %s and its layers are shared with %s (done above)", h, by), detail)
			continue
		}
		done[id] = s.Address()
		if ok, err := b.Have(ctx, p.Template); err != nil {
			return err
		} else if ok {
			detail["cached"] = true
			what := "template " + h + " is cached"
			if len(keys) > 0 {
				var ts []string
				for _, l := range p.Template.Layers {
					ts = append(ts, l.Title)
				}
				noun := "layer"
				if len(ts) > 1 {
					noun = "layers"
				}
				what = fmt.Sprintf("template %s and its %s (%s) are cached", h, noun, strings.Join(ts, ", "))
			}
			rep.OK(progress.StepTemplate, what+": nothing to build", detail)
			continue
		}
		detail["cached"] = false
		if have, _ := os.Stat(p.Template.Path); have != nil && have.Size() > 0 {
			rep.Start(progress.StepTemplate, fmt.Sprintf("template %s is cached; filling layers %s (once each: seconds plus the download)", h, strings.Join(missing, ", ")), detail)
		} else {
			rep.Start(progress.StepTemplate, fmt.Sprintf("building template %s from %s (a few minutes)", h, or(s.Toolchain.Image, "the default image")), detail)
		}
		if err := b.Build(progress.With(ctx, rep), p.Template); err != nil {
			step := rep.Current()
			hint := "agentyard build " + s.Address() + " -v shows each step's output"
			if ns, ok := errors.AsType[*disk.ErrNoSpace](err); ok {
				hint = ns.Hint()
			}
			if nm, ok := errors.AsType[*sys.ErrNoMemory](err); ok {
				hint = nm.Hint()
			}
			rep.Fail(step, "build failed: "+err.Error(), err, hint, nil)
			return err
		}
		rep.OK(progress.StepTemplate, "built "+config.AbbrevPath(p.Template.Path, env.UserHome), detail)
	}
	return nil
}

// runReset is `agentyard reset <project> --yes`: wipe the agent's state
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
		return usagef("usage: agentyard reset <project> --yes")
	}
	s, err := env.localSpec(pos[0])
	if err != nil {
		return err
	}
	dir := s.StateDir(env.dir())
	if !*yes {
		return usagef("reset wipes %s (logins, conversation history, harness memory): add --yes", dir)
	}
	// Its subagents' states are in its own.
	all := append([]*spec.Spec{s}, s.Subs...)
	var st state.State
	for _, x := range all {
		if st, err = env.liveState(ctx, x.Address()); err != nil {
			return err
		}
		if st != "" && st != state.Stopped {
			return fmt.Errorf("%s is %s: agentyard stop %s first", x.Address(), st, s.Address())
		}
	}
	if st == "" { // no daemon: ask smolvm
		if m, err := smolvm.New(env.dir()).Machine(ctx, s.VMName()); err == nil && m.Running {
			return fmt.Errorf("%s's VM is running: agentyard stop %s first", s.Address(), s.Address())
		}
	}
	if st != "" { // a daemon runs: it drops the agent's tasks first
		if src, err := env.Dial(ctx, env.dir()); err == nil {
			rs, ok := src.(resetter)
			for _, x := range all {
				if !ok {
					break
				}
				res, err := rs.Reset(ctx, x.Address())
				if err != nil && !strings.Contains(err.Error(), "unknown method") { // an older daemon: wipe as before
					return err
				}
				for _, l := range []struct {
					what string
					ids  []string
				}{{"failed back to their senders", res.Failed}, {"cancelled", res.Cancelled}, {"held replies dropped", res.Dropped}} {
					if len(l.ids) > 0 {
						fmt.Fprintf(env.Stdout, "%s: %s: %s\n", x.Address(), l.what, strings.Join(l.ids, ", "))
					}
				}
			}
		}
	}
	if err := wipeState(dir); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: wiped %s\n", s.Address(), dir)
	return nil
}

// wipeState deletes an agent's state dir. A subagent's is in its main agent's,
// which their sandbox writes: no link in there leads out of it.
func wipeState(dir string) error {
	root, rel := spec.StateRoot(dir)
	if rel == "." {
		return disk.Gone(func() error { return os.RemoveAll(dir) })
	}
	r, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer r.Close()
	return disk.Gone(func() error { return r.RemoveAll(rel) })
}

// gvisorCLI is the gVisor driver for commands that run without the
// daemon (build, clean); nil when setup didn't install gVisor.
func (env Env) gvisorCLI() *gvisor.CLI {
	m, ok := setup.Load(env.dir())
	if !ok || m.GVisor == nil || m.GVisor.Runsc == "" {
		return nil
	}
	return &gvisor.CLI{Home: env.dir(), Env: m.GVisor.Env()}
}

// containerCLI is a dev container engine driver for commands that run
// without the daemon (build): no relays, no proxy.
func (env Env) containerCLI(ctx context.Context) (*container.CLI, error) {
	m, ok := setup.Load(env.dir())
	if !ok || m.Container == nil || m.Container.Engine == "" {
		return nil, errors.New("isolation: devcontainer: no container engine set up here (agentyard setup)")
	}
	c := m.Container
	return &container.CLI{Home: env.dir(), Engine: c.Engine, Node: c.Node, Script: c.CLI, Ctx: ctx}, nil
}
