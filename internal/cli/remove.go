package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// runRemove is `agentyard remove <project> [--purge] [--here]`: stop the
// agent if it runs, close its terminals, and take the project out of
// mesh.yaml, as the app's Remove does; another machine's (name@machine, or
// its name when no other agent has it) there and here.
// --purge also deletes its VM, its state dir (logins, history) and its
// template if no other agent uses it; otherwise remove says what's left.
func runRemove(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("remove", "remove <project> [--purge] [--here]", env)
	purge := fs.Bool("purge", false, "also delete its VM, its state dir (logins, conversation history) and its template if no other agent uses it")
	here := fs.Bool("here", false, "another machine's project: only take it off this computer's list; there it stays, and runs on")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("remove takes one agent: its name, or name@machine for another machine's")
	}
	name := pos[0]
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	if a, err := config.ParseAddress(name); err == nil && a.Sub != "" {
		if *here {
			return usagef("--here is for a project on another machine, and %s is a subagent", name)
		}
		if err := m.CheckAgent(name); err != nil {
			// Removed before, without --purge.
			if dirs := slices.DeleteFunc(spec.SubDirs(env.dir(), a.Name, a.Sub), func(d string) bool { return !isDir(d) }); *purge && a.Host == "" && config.FirstOf(name) == name && len(dirs) > 0 {
				for _, dir := range dirs {
					if err := wipeState(dir); err != nil {
						return err
					}
				}
				fmt.Fprintf(env.Stdout, "%s: deleted what was left of it\n", name)
				return nil
			}
			return err
		}
		if a.Host != "" {
			if err := newUIBackend(env).Remove(ctx, name, *purge); err != nil {
				return err
			}
			fmt.Fprintf(env.Stdout, "removed %s on %s\n", a.There(), a.Host)
			return nil
		}
		return env.removeAgent(ctx, name, *purge)
	}
	// name@host is that machine's; a bare name this machine's, or the one
	// other machine's that has it. Two that it could be: said, not guessed.
	p, err := m.FindProject(name)
	if err != nil {
		return err
	}
	if p != nil && p.Host == "" {
		name = p.Name
	}
	if p != nil && p.Host != "" && !strings.Contains(name, "@") {
		// Only another machine has the name now. What a removed agent of
		// this machine left here has it too, and --purge may have meant that.
		if fi, err := os.Stat(filepath.Join(env.dir(), "state", name)); err == nil && fi.IsDir() {
			return fmt.Errorf("%s is on %s, and this computer still keeps what a %s of its own left behind: write %s to remove %s's (agentyard clean removes what's kept here)", name, p.Host, name, p.Address(), p.Host)
		}
	}
	switch {
	case p != nil && p.Host != "":
		return env.removeElsewhere(ctx, p, *purge, *here)
	case *here:
		return usagef("--here is for a project on another machine, and %s isn't one", name)
	case p == nil && *purge: // removed before, without --purge
		if left, _, err := env.removeLeftovers(ctx, name, "", true); left || err != nil {
			return err
		}
	}
	return env.removeAgent(ctx, name, *purge)
}

// removeElsewhere removes another machine's project: there, by its own
// agentyard, and from this computer's list. here does only the latter.
func (env Env) removeElsewhere(ctx context.Context, p *config.Project, purge, here bool) error {
	switch {
	case here && purge:
		return usagef("--here leaves %s on %s as it is: --purge has nothing to delete", p.Name, p.Host)
	case here:
		if _, err := config.RemoveProject(config.MeshFile(env.dir()), env.UserHome, p.Address().String()); err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "removed %s@%s from this computer's list; on %s it stays as it is\n", p.Name, p.Host, p.Host)
		return nil
	}
	b := newUIBackend(env)
	r, _ := b.Removal(ctx, p.Address().String()) // what it can't say, the removal does
	if err := b.Remove(ctx, p.Address().String(), purge); err != nil {
		return fmt.Errorf("%w\n(agentyard remove %s --here only takes it off this computer's list)", err, p.Address())
	}
	if r.Terminals.Open > 0 {
		fmt.Fprintf(env.Stdout, "%s\n", closedLine(p.Address().String(), r.Terminals))
	}
	fmt.Fprintf(env.Stdout, "removed %s on %s, and from this computer's list\n", p.Name, p.Host)
	if purge {
		fmt.Fprintf(env.Stdout, "deleted what agentyard kept of it on %s: its sandbox, logins and conversation history\n", p.Host)
	} else {
		fmt.Fprintf(env.Stdout, "left behind on %s: its saved state and its sandbox, if it has one; agentyard clean there removes them\n", p.Host)
	}
	return nil
}

// removeAgent removes one of this machine's agents, with a folder or
// without: it's stopped, its terminals are closed and its entry goes;
// with purge, so does what agentyard keeps of it. Every way to remove one
// ends here.
func (env Env) removeAgent(ctx context.Context, name string, purge bool) error {
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	if config.SubOf(name) != "" {
		return env.removeSubagent(ctx, m, name, purge)
	}
	hash, folderless := "", m.WithoutFolder(name) != nil
	if folderless || m.Project(name) != nil {
		if s, err := spec.Resolve(m, name); err == nil {
			hash = s.TemplateHash()
		}
		if err := env.stopForRemove(ctx, name); err != nil {
			return err
		}
	}
	// While mesh.yaml still says which key files are the user's own.
	keys := creds.KeyFiles(localSpecs(m))
	if err := creds.ListKeyCopies(env.dir(), keys); err != nil {
		return err
	}
	var refs []string
	if folderless {
		refs, err = config.RemoveFolderless(config.MeshFile(env.dir()), env.UserHome, name)
	} else {
		refs, err = config.RemoveProject(config.MeshFile(env.dir()), env.UserHome, name)
	}
	if err != nil {
		return err
	}
	env.stopRemoved(ctx, name)
	if len(refs) > 0 {
		fmt.Fprintf(env.Stdout, "removed %s (also from %s)\n", name, strings.Join(refs, ", "))
	} else {
		fmt.Fprintf(env.Stdout, "removed %s\n", name)
	}
	if purge {
		env.awaitStopped(ctx, name)
	}
	_, kept, err := env.removeLeftovers(ctx, name, hash, purge)
	if err == nil && purge && len(kept) > 0 {
		err = fmt.Errorf("%s is removed, but not all of what agentyard keeps of it is deleted: %s. agentyard remove %s --purge tries again", name, strings.Join(kept, "; "), name)
	}
	return err
}

// removeSubagent takes one of this machine's subagents out of its agent: it's
// stopped, and the others and their sandbox stay as they are. With purge its
// conversation and logins go too.
func (env Env) removeSubagent(ctx context.Context, m *config.Mesh, name string, purge bool) error {
	if config.FirstOf(name) != name {
		return fmt.Errorf("%s is one of the instances of %s: change how many it has in its settings, or remove that", name, config.FirstOf(name))
	}
	s, err := spec.Resolve(m, name)
	if err != nil {
		return err
	}
	var all []string // it, with its further instances
	for _, x := range s.Main.Subs {
		if config.FirstOf(x.Address()) == name {
			all = append(all, x.Address())
		}
	}
	stop := func() error {
		src, err := env.Dial(ctx, env.dir())
		if errors.Is(err, registry.ErrNoDaemon) {
			return nil
		} else if err != nil {
			return err
		}
		live, err := src.Live(ctx)
		if err != nil {
			return err
		}
		lc, can := src.(lifecycler)
		if can && slices.ContainsFunc(all, func(x string) bool { l, ok := live[x]; return ok && l.State != state.Stopped }) {
			return lc.Stop(ctx, name) // and all its instances
		}
		return nil
	}
	if err := stop(); err != nil {
		return err
	}
	if err := config.RemoveSubagent(config.MeshFile(env.dir()), env.UserHome, name); err != nil {
		return err
	}
	_ = stop() // a message may have started it since
	fmt.Fprintf(env.Stdout, "removed %s\n", name)
	dir := s.StateDir(env.dir())
	if !purge {
		if isDir(dir) {
			fmt.Fprintf(env.Stdout, "left behind: its conversation and settings (%s); add it again to go on, or delete them with agentyard remove %s --purge\n", config.AbbrevPath(dir, env.UserHome), name)
		}
		return nil
	}
	for _, x := range all {
		env.awaitStopped(ctx, x)
	}
	for _, dir := range spec.SubDirs(env.dir(), s.Name, s.Sub) {
		if err := wipeState(dir); err != nil {
			return fmt.Errorf("%s is removed, but its conversation isn't deleted: %w", name, err)
		}
	}
	fmt.Fprintf(env.Stdout, "deleted its conversation and what else agentyard kept of it\n")
	return nil
}

// localSpecs are this machine's agents' specs, as far as they resolve.
func localSpecs(m *config.Mesh) []*spec.Spec {
	var names, out = []string{}, []*spec.Spec{}
	for _, p := range m.Projects {
		if p.Host == "" {
			names = append(names, p.Name)
		}
	}
	for _, o := range m.Folderless {
		names = append(names, o.Name)
	}
	slices.Sort(names)
	for _, n := range names {
		if s, err := spec.Resolve(m, n); err == nil {
			out = append(append(out, s), s.Subs...)
		}
	}
	return out
}

// terminaler is a daemon that tells and closes an agent's terminals.
type terminaler interface {
	Terminals(ctx context.Context, p control.TerminalsParams) (wire.Terminals, error)
}

// terminals asks src for them; ok is false for a daemon that can't say
// (an older one). With end it stops the agent and closes them.
func terminals(ctx context.Context, src any, name string, end bool) (t wire.Terminals, ok bool, err error) {
	tl, is := src.(terminaler)
	if !is {
		return t, false, nil
	}
	t, err = tl.Terminals(ctx, control.TerminalsParams{Agent: name, Close: end})
	if err != nil && strings.Contains(err.Error(), "unknown method") {
		return wire.Terminals{}, false, nil
	}
	return t, true, err
}

// closedLine says which of an agent's terminals its removal closed.
func closedLine(name string, t wire.Terminals) string {
	s := fmt.Sprintf("%s: closed its %d open terminals, with what ran in them", name, t.Open)
	if t.Open == 1 {
		s = name + ": closed its open terminal, with what ran in it"
	}
	if len(t.Programs) > 0 {
		s += " (" + strings.Join(t.Programs, ", ") + ")"
	}
	return s
}

// stopForRemove makes sure name's agent isn't running: it stops it, and
// closes the terminals open in its session, through the daemon (or stops
// its VM through smolvm when none runs).
func (env Env) stopForRemove(ctx context.Context, name string) error {
	running := ""
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) && env.leftInRex(ctx, name) {
		_, src, err = env.daemon(ctx) // which alone closes what's in its session
	}
	open := false
	switch {
	case err == nil:
		live, err := src.Live(ctx)
		if err != nil {
			return err
		}
		if l, ok := live[name]; ok && l.State != state.Stopped && !(l.State == state.Error && l.StateReason.StartFailed()) {
			running = string(l.State)
		}
		if running == "" {
			t, _, _ := terminals(ctx, src, name, false)
			open = t.Open > 0
		}
	case errors.Is(err, registry.ErrNoDaemon):
		src = nil
		if env.Smolvm != nil {
			if ms, err := env.Smolvm.Machines(ctx); err == nil {
				for _, mi := range ms {
					if mi.Name == env.agentVM(name) && mi.Running() && mi.Labels[spec.LabelAgent] == name {
						running = "running (its VM is up)"
					}
				}
			}
		}
	default:
		return err
	}
	if running == "" && !open {
		return nil // starting again, it's stopped once it's out (stopRemoved)
	}
	closed, ended, err := terminals(ctx, src, name, true)
	if err != nil {
		return err
	}
	lc, canStop := src.(lifecycler)
	st, canStopVM := env.Smolvm.(interface {
		Stop(context.Context, string) error
	})
	switch {
	case ended:
	case canStop:
		err = lc.Stop(ctx, name)
	case canStopVM:
		err = st.Stop(ctx, env.agentVM(name))
	default:
		err = fmt.Errorf("%s is %s, and this agentyard can't stop it: agentyard stop %s", name, running, name)
	}
	if err != nil {
		return err
	}
	if running != "" {
		fmt.Fprintf(env.Stdout, "%s: stopped\n", name)
	}
	if closed.Open > 0 {
		fmt.Fprintln(env.Stdout, closedLine(name, closed))
	}
	return nil
}

// leftInRex says whether, with no daemon, name still has a session on
// agentyard's own Rex server.
func (env Env) leftInRex(ctx context.Context, name string) bool {
	if RexLabels == nil || env.StartDaemon == nil || env.rexServer() != "" || daemon.AllStopped(env.dir()) {
		return false
	}
	m, err := env.loadMesh()
	if err != nil {
		return false
	}
	s, err := spec.Resolve(m, name)
	if err != nil {
		return false
	}
	labels, err := RexLabels(ctx, env.rexAddr())
	return err == nil && slices.Contains(labels, s.RexSession())
}

// stopRemoved stops name's agent once more, its entry gone from mesh.yaml:
// a restart or a start may have come since stopForRemove, or been halfway,
// and a removed project's agent runs until it's stopped.
func (env Env) stopRemoved(ctx context.Context, name string) {
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return
	}
	if _, ok, _ := terminals(ctx, src, name, true); ok {
		return
	}
	if lc, ok := src.(lifecycler); ok {
		_ = lc.Stop(ctx, name) // refused once the daemon has forgotten it: nothing runs
	}
}

// awaitStopped waits, for a while, until the daemon runs nothing of a
// removed agent: one that was starting stops once its start has ended, and
// nothing of a sandbox that runs is deleted.
func (env Env) awaitStopped(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for ctx.Err() == nil {
		src, err := env.Dial(ctx, env.dir())
		if err != nil {
			return
		}
		live, err := src.Live(ctx)
		if l, ok := live[name]; err != nil || !ok || l.State == state.Stopped {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// agentVM is the VM of this home's agent name (spec.AgentVM).
func (env Env) agentVM(name string) string {
	return spec.AgentVM(spec.VMPrefix(env.dir(), env.UserHome), name)
}

// leftoverOf tells which items of a clean plan are the agent name's: its
// VM, its state dir and its template (hash, "" if not known).
func (env Env) leftoverOf(name, hash string) func(disk.Item) bool {
	stateDir := filepath.Join(env.dir(), "state", name)
	vm := env.agentVM(name)
	return func(it disk.Item) bool {
		switch it.Kind {
		case clean.KindVM, clean.KindContainer, clean.KindSandbox:
			return it.Name == vm
		case clean.KindState:
			return it.Path == stateDir
		case clean.KindSecret:
			return strings.HasPrefix(it.Name, name+".")
		case clean.KindTemplate, clean.KindRootfs:
			return hash != "" && it.Name == hash
		case clean.KindShared:
			return hash != "" && strings.HasPrefix(it.Why, "template "+hash+"'s")
		case clean.KindImage:
			return hash != "" && it.Name == spec.ContainerImage(hash)
		}
		return false
	}
}

// ofTheAgent says whether an item is the agent's alone, as a template
// isn't.
func ofTheAgent(kind string) bool {
	switch kind {
	case clean.KindVM, clean.KindContainer, clean.KindSandbox, clean.KindState, clean.KindSecret:
		return true
	}
	return false
}

// purgeOf works out what removing name with --purge would delete, while
// it's still there (nil: nothing).
func (env Env) purgeOf(ctx context.Context, name string) (*ui.Purge, error) {
	m, err := env.loadMesh()
	if err != nil {
		return nil, err
	}
	hash := ""
	if s, err := spec.Resolve(m, name); err == nil {
		hash = s.TemplateHash()
	}
	without := *m // the mesh as it is once it's gone
	without.Projects = slices.DeleteFunc(slices.Clone(m.Projects), func(p *config.Project) bool { return p.Host == "" && p.Name == name })
	without.Folderless = slices.DeleteFunc(slices.Clone(m.Folderless), func(o *config.Folderless) bool { return o.Name == name })
	p, err := clean.Make(ctx, env.cleanInputs(&without, false))
	if err != nil {
		return nil, err
	}
	mine, vm := env.leftoverOf(name, hash), env.agentVM(name)
	out := &ui.Purge{}
	for i, l := range [][]disk.Item{p.Remove, p.Kept} {
		for _, it := range l {
			// Kept now for its own sandbox that runs, a thing goes once that's
			// stopped; one another agent uses stays.
			if !mine(it) || i == 1 && !ofTheAgent(it.Kind) && !strings.Contains(it.Why, vm) {
				continue
			}
			switch it.Kind {
			case clean.KindVM, clean.KindContainer, clean.KindSandbox:
				out.Sandbox = kindWord(it.Kind)
			case clean.KindState:
				out.State = true
			case clean.KindTemplate, clean.KindRootfs, clean.KindImage:
				out.Template = true
			}
			out.Bytes += it.Bytes
		}
	}
	if out.Sandbox == "" && !out.State {
		return nil, nil
	}
	return out, nil
}

// removeLeftovers deletes (purge) or lists what a removed agent leaves:
// its VM, its state dir and its template if nothing else uses it. any says
// whether there was something, kept what of the agent's alone a purge left.
// agentyard's copy of its API key goes either way: adding it again makes a
// new one from where the key is kept.
func (env Env) removeLeftovers(ctx context.Context, name, hash string, purge bool) (any bool, kept []string, err error) {
	m, err := env.loadMesh()
	if err != nil {
		return false, nil, err
	}
	keys, err := creds.DropKeyCopies(env.dir(), creds.KeyFiles(localSpecs(m)), func(c creds.KeyCopy) bool { return c.Agent == name })
	if err != nil {
		return false, nil, fmt.Errorf("agentyard's copy of its API key: %w", err)
	}
	for _, c := range keys {
		fmt.Fprintf(env.Stdout, "deleted agentyard's copy of its API key (%s)\n", filepath.Base(c.File))
	}
	p, err := clean.Make(ctx, env.cleanInputs(m, false))
	if err != nil {
		return false, nil, err
	}
	mine := env.leftoverOf(name, hash)
	q := p.Only(mine)
	any = len(q.Remove)+len(keys) > 0
	var stay []string
	for i, l := range [][]disk.Item{p.Kept, p.NotOurs} {
		for _, it := range l {
			if mine(it) {
				s := fmt.Sprintf("%s %s (%s)", kindWord(it.Kind), it.Name, it.Why)
				stay = append(stay, s)
				if i == 0 && ofTheAgent(it.Kind) {
					kept = append(kept, s)
				}
			}
		}
	}
	if !purge {
		if len(q.Remove) > 0 {
			var parts []string
			for _, it := range q.Remove {
				what := fmt.Sprintf("%s %s (%s)", kindWord(it.Kind), it.Name, disk.Human(it.Bytes))
				if it.Kind == clean.KindState {
					what = fmt.Sprintf("state dir %s (%s: its logins and conversation history)", it.Name, disk.Human(it.Bytes))
				}
				parts = append(parts, what)
			}
			fmt.Fprintf(env.Stdout, "left behind: %s\n", strings.Join(parts, ", "))
			fmt.Fprintf(env.Stdout, "agentyard clean removes them later (%s); agentyard remove --purge deletes them at once\n", disk.Human(q.Total))
		}
		for _, k := range stay {
			fmt.Fprintf(env.Stdout, "kept: %s\n", k)
		}
		return any, kept, nil
	}
	r := q.Do(ctx)
	for _, it := range r.Removed {
		switch it.Kind {
		case clean.KindState:
			fmt.Fprintf(env.Stdout, "deleted state dir %s (%s): %s's logins and conversation history are gone\n", it.Name, disk.Human(it.Bytes), name)
		case clean.KindTemplate:
			fmt.Fprintf(env.Stdout, "deleted template %s (%s): no other agent uses it\n", it.Name, disk.Human(it.Bytes))
		default:
			fmt.Fprintf(env.Stdout, "deleted %s %s (%s)\n", kindWord(it.Kind), it.Name, disk.Human(it.Bytes))
		}
	}
	for _, k := range stay {
		fmt.Fprintf(env.Stdout, "kept: %s\n", k)
	}
	if env.Smolvm == nil {
		fmt.Fprintf(env.Stdout, "kept: VM %s, if any (smolvm isn't available here)\n", env.agentVM(name))
	}
	if len(r.Failed) > 0 {
		var msgs []string
		for _, f := range r.Failed {
			msgs = append(msgs, fmt.Sprintf("%s %s: %s", kindWord(f.Kind), f.Name, f.Error))
		}
		return any, kept, fmt.Errorf("couldn't delete %s", strings.Join(msgs, "; "))
	}
	return any, kept, nil
}
