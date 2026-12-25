package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/progress"
)

// Removing a machine. With a space there (config.Space) all of it goes:
// its agents, sandboxes, logins and folder. The agentyard of the account's
// owner is left as it is, but for this computer's place in it.

// hostRemoval is what removing a machine does, for the question before.
type hostRemoval struct {
	Name, Target string
	// Space is the folder there that goes ("": none, it's the account's own
	// agentyard, or a machine that only links in).
	Space string
	About spaceAbout
	// Gone: the folder isn't there any more.
	Gone bool
	// Unreachable is why the machine can't be asked, and Command what
	// deletes the folder, typed there.
	Unreachable, Command string
	Listed               []string // its agents that are listed here
	Shared               bool     // other computers use the folder too: it stays
}

// hostOf is a machine to remove, and the ssh side of it (nil: there's
// nothing of ours there to delete).
func (env Env) hostOf(ctx context.Context, name string) (config.Host, *far, error) {
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return config.Host{}, nil, err
	}
	h := m.Host(name)
	if h == nil {
		return config.Host{}, nil, fmt.Errorf("%s has no host named %s", config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome), name)
	}
	if h.URL == "" {
		return *h, nil, nil
	}
	return *h, newFar(ctx, strings.TrimPrefix(h.URL, "ssh://"), h.SSHArgs), nil
}

// reachSpace reaches the machine and turns to our folder there.
func (f *far) reachSpace(id string, rep *progress.Reporter) error {
	if err := f.reach(rep); err != nil {
		return err
	}
	f.rem = f.rem.in(config.SpaceName(id))
	return nil
}

// aboutRemoval says what removing name would do.
func (env Env) aboutRemoval(ctx context.Context, name string) (hostRemoval, error) {
	h, f, err := env.hostOf(ctx, name)
	if err != nil {
		return hostRemoval{}, err
	}
	r := hostRemoval{Name: name, Target: strings.TrimPrefix(h.URL, "ssh://"), Listed: env.agentsOn(name)}
	id := h.RemoteSpaceID()
	if f == nil || id == "" {
		return r, nil
	}
	me, err := config.ID(env.dir())
	if err != nil {
		return r, err
	}
	r.Space, r.Command = h.Home, wipeByHand(h.Home, me)
	if err := f.reachSpace(id, nil); err != nil {
		if ctx.Err() != nil {
			return r, err
		}
		r.Unreachable = err.Error()
		return r, nil
	}
	switch is, err := f.look(); {
	case err != nil:
		r.Unreachable = err.Error()
	case is == "none":
		r.Gone = true
	case is == "link":
		return r, fmt.Errorf("%s on %s is a link or a file, not a folder of agentyard's: agentyard doesn't touch it", h.Home, name)
	case is == "rest": // an earlier removal's last bits
	default:
		if err := f.ask(&r.About, "space", "about", "--for", me); err != nil {
			r.Unreachable = err.Error()
			return r, nil
		}
		r.Shared = len(r.About.Others) > 0
	}
	return r, nil
}

// wipeByHand is the command that deletes a space's folder, typed on its
// machine: agentyard's own removal of what's me's, or without me a plain rm.
func wipeByHand(home, me string) string {
	win := config.IsWindowsPath(home)
	switch {
	case win && me != "":
		return `"` + home + `\bin\agentyard.exe" space remove --for ` + me + ` && rmdir /s /q "` + home + `"`
	case win:
		return `rmdir /s /q "` + home + `"`
	case me != "":
		return home + "/bin/agentyard space remove --for " + me
	}
	return "chmod -R u+w " + home + "; rm -rf " + home
}

// removeOptions say how a machine is removed.
type removeOptions struct {
	// Here: only this computer's side, as the machine isn't reachable.
	Here bool
}

// removeHost removes name: there, everything of ours, then its entry here.
// Cut anywhere, it can be run again: the entry here goes last.
func (env Env) removeHost(ctx context.Context, name string, o removeOptions, rep *progress.Reporter) (refs []string, err error) {
	h, f, err := env.hostOf(ctx, name)
	if err != nil {
		return nil, err
	}
	id := h.RemoteSpaceID()
	me, err := config.ID(env.dir())
	if err != nil {
		return nil, err
	}
	switch {
	case o.Here && id != "":
		if err := env.leaveBehind(leftSpace{Target: strings.TrimPrefix(h.URL, "ssh://"), Space: id, Home: h.Home, Name: name, Since: time.Now()}); err != nil {
			return nil, err
		}
	case o.Here || f == nil:
	case id != "":
		if err := f.reachSpace(id, rep); err != nil {
			return nil, err
		}
		is, err := f.look()
		switch {
		case err != nil:
			return nil, fmt.Errorf("looking at %s on %s: %w", h.Home, name, err)
		case is == "link":
			return nil, fmt.Errorf("%s on %s is a link or a file, not a folder of agentyard's: agentyard doesn't touch it", h.Home, name)
		case is == "none":
			rep.Info(stepFiles, h.Home+" isn't on "+name+" any more", nil)
		case is == "rest": // of a removal that was cut at its very end, or one with its program deleted
			if err := f.removeRest(env, name, me, h.Home, rep); err != nil {
				return nil, err
			}
		default:
			if err := f.removeSpace(name, me, rep); err != nil {
				return nil, err
			}
		}
	default:
		// The owner's agentyard: only this computer's place in it.
		if err := f.reach(rep); err != nil {
			return nil, err
		}
		if err := f.run(f.rem.agentyard("host", "disallow", "--id", me), nil, io.Discard); err != nil {
			rep.Warn(stepMesh, "this computer is still under hosts: in the mesh.yaml on "+name+": "+err.Error(), nil)
		}
	}
	refs, err = config.RemoveHost(config.MeshFile(env.dir()), env.UserHome, name)
	if err != nil {
		return refs, err
	}
	rep.OK(stepMesh, "took "+name+" out of "+config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome), nil)
	return refs, nil
}

// removeRest removes a space that lacks its program or its file: the
// program is put back to look, and with the file gone as well only what a
// cut removal leaves is deleted.
func (f *far) removeRest(env Env, name, me, home string, rep *progress.Reporter) error {
	if err := f.copyAgentyard(env, name, rep); err != nil {
		return err
	}
	is, err := f.look()
	if err != nil {
		return fmt.Errorf("looking at %s on %s: %w", home, name, err)
	}
	if is == "there" { // only the program was gone
		return f.removeSpace(name, me, rep)
	}
	if left, err := f.out(f.rem.agentyard("space", "bare")); err != nil || !lineWith(left, "bare") {
		return fmt.Errorf("%s on %s has no file that says whose it is, but things in it: agentyard doesn't delete it. Look at it there, then: %s", home, name, wipeByHand(home, ""))
	}
	if err := f.run(f.rem.wipe(), nil, io.Discard); err != nil {
		return fmt.Errorf("deleting %s on %s: %w", home, name, err)
	}
	return nil
}

// removeSpace has the space f is turned to remove itself, then deletes what
// its own program can't.
func (f *far) removeSpace(name, me string, rep *progress.Reporter) error {
	left := false
	err := f.stream(relayTo(rep, func(e progress.Event) { left = left || e.Detail["left"] != nil }), name, "space", "remove", "--for", me)
	if err != nil {
		return fmt.Errorf("removing %s on %s: %w", f.rem.home(), name, err)
	}
	if left { // it's another computer's as well
		return nil
	}
	if err := f.run(f.rem.wipe(), nil, io.Discard); err != nil {
		return fmt.Errorf("deleting %s on %s: %w", f.rem.home(), name, err)
	}
	return nil
}

// relayTo is rep with each event shown to see first.
func relayTo(rep *progress.Reporter, see func(progress.Event)) *progress.Reporter {
	return progress.NewReporter(progress.SinkFunc(func(e progress.Event) { see(e); rep.Relay(e) }), rep.Agent(), progress.OpSetup, nil)
}

// ---- what was left behind

// leftSpace is a folder of this computer's on a machine that couldn't be
// reached when it was removed here.
type leftSpace struct {
	Target string    `json:"target"`
	Space  string    `json:"space"`
	Home   string    `json:"home"`
	Name   string    `json:"name"`
	Since  time.Time `json:"since"`
}

func (env Env) leftFile() string { return filepath.Join(env.dir(), "left-behind.json") }

func (env Env) leftBehind() []leftSpace {
	b, err := os.ReadFile(env.leftFile())
	if err != nil {
		return nil
	}
	var out []leftSpace
	_ = json.Unmarshal(b, &out)
	return out
}

func (env Env) leaveBehind(l leftSpace) error {
	all := slices.DeleteFunc(env.leftBehind(), func(x leftSpace) bool { return x.Target == l.Target && x.Space == l.Space })
	b, err := json.MarshalIndent(append(all, l), "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(env.leftFile(), append(b, '\n'), 0o600)
}

// forgetLeft: target's space is in use again, or gone.
func (env Env) forgetLeft(target, space string) {
	all := env.leftBehind()
	kept := slices.DeleteFunc(slices.Clone(all), func(x leftSpace) bool { return x.Target == target && x.Space == space })
	switch {
	case len(kept) == len(all):
	case len(kept) == 0:
		_ = os.Remove(env.leftFile())
	default:
		if b, err := json.MarshalIndent(kept, "", "  "); err == nil {
			_ = atomicfile.Write(env.leftFile(), append(b, '\n'), 0o600)
		}
	}
}

// ---- the command

// runHostRemove is `agentyard host remove <name> [--yes] [--here]`.
func runHostRemove(ctx context.Context, args []string, env Env) error {
	const how = "host remove <name> [--yes] [--here]"
	fs := newFlagSet("host remove", how, env)
	yes := fs.Bool("yes", false, "don't ask")
	here := fs.Bool("here", false, "only this computer's side: the machine can't be reached, and what's on it stays there")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard %s", how)
	}
	name := pos[0]
	var r hostRemoval
	if *here {
		h, _, err := env.hostOf(ctx, name)
		if err != nil {
			return err
		}
		r = hostRemoval{Name: name, Target: strings.TrimPrefix(h.URL, "ssh://"), Listed: env.agentsOn(name)}
		if h.RemoteSpaceID() != "" {
			me, err := config.ID(env.dir())
			if err != nil {
				return err
			}
			r.Space, r.Command = h.Home, wipeByHand(h.Home, me)
		}
	} else if r, err = env.aboutRemoval(ctx, name); err != nil {
		return err
	}
	if r.Unreachable != "" {
		return fmt.Errorf("%s can't be reached, so nothing was removed: %s\nWhen it's back, run this again. Or agentyard host remove %s --here takes it off this computer only; then %s stays on it, until someone there runs\n    %s",
			name, r.Unreachable, name, r.Space, r.Command)
	}
	if !*yes {
		for _, l := range r.text(*here) {
			fmt.Fprintln(env.Stdout, l)
		}
		if !env.IsTTY || env.Stdin == nil {
			return errors.New("nothing was removed: --yes does it without asking")
		}
		fmt.Fprintf(env.Stdout, "Remove %s? [y/N] ", name)
		line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return errors.New("nothing was removed")
		}
	}
	rr, err := pf.renderer(env, []string{name}, false)
	if err != nil {
		return err
	}
	refs, err := env.removeHost(ctx, name, removeOptions{Here: *here}, progress.NewReporter(progress.SinkFunc(rr.Event), name, progress.OpSetup, nil))
	if err != nil {
		return fmt.Errorf("%w\n(%s is still in your list: agentyard host remove %s goes on where this stopped)", err, name, name)
	}
	if pf.json || pf.quiet {
		return nil
	}
	fmt.Fprintf(env.Stdout, "removed %s", name)
	if len(refs) > 0 {
		fmt.Fprintf(env.Stdout, " (also from %s)", strings.Join(refs, ", "))
	}
	fmt.Fprintln(env.Stdout)
	if *here && r.Space != "" {
		fmt.Fprintf(env.Stdout, "%s is still on %s. To delete it, run there:\n    %s\n", r.Space, name, r.Command)
	}
	return nil
}

// text says what a removal does, a line a thing.
func (r hostRemoval) text(here bool) []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	a := r.About
	switch {
	case here && r.Space != "":
		add("%s is taken off this computer's list only. %s stays on it, with its agents and their logins.", r.Name, r.Space)
		return out
	case r.Space == "":
		add("This computer stops linking to %s and forgets it. Nothing else changes there: its agentyard, agents and files stay.", r.Name)
		return out
	case r.Shared:
		add("This computer leaves %s on %s. It stays, with its agents: %s uses it too.", r.Space, r.Name, strings.Join(a.Others, ", "))
		return out
	case r.Gone:
		add("%s isn't on %s any more, so only this computer's entry goes.", r.Space, r.Name)
		return out
	}
	add("This stops and deletes everything of yours on %s, and can't be undone:", r.Name)
	if len(a.Agents) > 0 {
		var names []string
		for _, g := range a.Agents {
			n := g.Name
			if g.Running {
				n += " (running)"
			}
			names = append(names, n)
		}
		add("  agents, with their conversations: %s", strings.Join(names, ", "))
	}
	for _, sb := range a.Sandboxes {
		add("  %s %s (%s)", sb.Kind, or(sb.Agent, sb.Name), disk.Human(sb.Bytes))
	}
	if len(a.Logins) > 0 {
		add("  its copies of your logins: %s", strings.Join(a.Logins, ", "))
	}
	add("  the folder %s (%s)", r.Space, disk.Human(a.Bytes))
	add("Project folders stay as they are.")
	for _, p := range a.Inside {
		add("But %s is a project folder inside it: move it out first.", p)
	}
	return out
}
