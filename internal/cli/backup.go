package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/backup"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
)

// agentyard setup --export and --import, and the app's Back up settings and
// Import settings: package backup, with a daemon that may run. The daemon has
// no call for either: they're the user's alone.

// makeBackup is this computer's settings; app are the desktop app's own.
func (env Env) makeBackup(app json.RawMessage) (*backup.Backup, error) {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return backup.Make(backup.Source{Home: env.dir(), UserHome: env.UserHome, Version: Version, Computer: name, OS: runtime.GOOS, App: app}, time.Now())
}

// planImport is what importing b would do, and which agents run meanwhile.
func (env Env) planImport(ctx context.Context, b *backup.Backup) (backup.Plan, error) {
	p, err := b.Plan(env.dir(), env.UserHome)
	if err != nil {
		return p, err
	}
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return p, nil // no daemon: what may run isn't known, and isn't touched
	}
	live, err := src.Live(ctx)
	if err != nil {
		return p, nil
	}
	for addr, l := range live {
		c := registry.Card{State: l.State}
		if why := string(l.StateReason); why != "" {
			c.StateReason = &why
		}
		if !strings.Contains(addr, "@") && ui.Running(c) {
			p.Running = append(p.Running, addr)
		}
	}
	slices.Sort(p.Running)
	return p, nil
}

// importBackup puts b in place of the settings here. A daemon that runs takes
// up mesh.yaml by itself, and begins anew when it has to read more than that:
// its agents go on.
func (env Env) importBackup(ctx context.Context, b *backup.Backup, takeID bool, app json.RawMessage) (backup.Done, error) {
	done, err := b.Import(env.dir(), env.UserHome, takeID, app, time.Now())
	if err != nil || !done.Restart {
		return done, err
	}
	if _, err := env.Dial(ctx, env.dir()); errors.Is(err, registry.ErrNoDaemon) && !heldDaemon(env.dir()) {
		return done, nil
	}
	if _, err := env.restartDaemon(ctx); err != nil {
		return done, fmt.Errorf("the settings are imported, but the daemon couldn't be restarted, which it needs to take them all up (agentyard daemon restart): %w", err)
	}
	return done, nil
}

func (b *uiBackend) Backup(app json.RawMessage) (*backup.Backup, error) { return b.env.makeBackup(app) }

func (b *uiBackend) ImportPlan(ctx context.Context, from *backup.Backup) (backup.Plan, error) {
	return b.env.planImport(ctx, from)
}

func (b *uiBackend) Import(ctx context.Context, from *backup.Backup, takeID bool, app json.RawMessage) (backup.Done, error) {
	return b.env.importBackup(ctx, from, takeID, app)
}

// runExport is `agentyard setup --export <file>`.
func runExport(env Env, path string) error {
	if isDir(path) {
		path = filepath.Join(path, backup.Name(time.Now()))
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s is there already: name another file", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b, err := env.makeBackup(nil)
	if err != nil {
		return err
	}
	if err := b.Save(path); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Saved agentyard's settings to %s.\nNot in it: %s.\n", path, backup.NotIn)
	if len(b.LeftOut) > 0 {
		fmt.Fprintln(env.Stdout, "Left out of its mesh.yaml, as they are or may be secret, and to be given again on another computer:")
		for _, l := range b.LeftOut {
			fmt.Fprintf(env.Stdout, "  %s\n", l)
		}
	}
	return nil
}

// runImport is `agentyard setup --import <file> [--id backup|own] [--yes]`.
func runImport(ctx context.Context, env Env, path, id string, yes bool) error {
	b, err := backup.Open(path)
	if err != nil {
		return err
	}
	p, err := env.planImport(ctx, b)
	if err != nil {
		return err
	}
	take := p.TakeID
	if id != "" {
		take = p.SameID || id == "backup"
	}
	w := env.Stdout
	list := func(what string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(w, "%s %s\n", what, strings.Join(items, ", "))
		}
	}
	fmt.Fprintf(w, "From %s, %s, agentyard %s. It takes the place of this computer's settings.\n", p.Computer, p.Made.Local().Format("2 January 2006 15:04"), p.Agentyard)
	var agents, missing []string
	for _, a := range p.Agents {
		agents = append(agents, a.Address)
		if a.Missing {
			missing = append(missing, a.Address+" ("+a.Folder+")")
		}
	}
	list("Agents:", agents)
	list("Machines:", p.Machines)
	list("Their folder isn't on this computer (they're listed, and start once it is):", missing)
	for _, m := range p.Moved {
		fmt.Fprintf(w, "%s: %s can't be a path on this computer, so it's %s\n", m.At, m.Was, m.Now)
	}
	list("Not in it, so they leave the list here, with their folders and history kept:", p.Going)
	list("Machines that leave the list, with what's yours there kept:", p.GoingMachines)
	list("They run, and go on as they are until you restart or stop them:", p.Running)
	list("To give again:", p.Again)
	if p.Broken != "" {
		fmt.Fprintf(w, "The mesh.yaml here can't be read, and is replaced: %s\n", p.Broken)
	}
	switch {
	case p.SameID:
	case take:
		fmt.Fprintf(w, "This computer takes the place of %s: machines know it, and its agents there come back. If that one is still in use too, choose --id own.\n", p.Computer)
	default:
		fmt.Fprintf(w, "This computer is used beside %s and keeps its own id, so each machine has to let it in once: agentyard host add <name> <ssh-target>. If it takes that one's place, choose --id backup.\n", p.Computer)
	}
	if !yes {
		if !env.IsTTY || env.Stdin == nil {
			return errors.New("nothing was imported: --yes does it without asking")
		}
		fmt.Fprint(w, "Import it? [y/N] ")
		line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return errors.New("nothing was imported")
		}
	}
	done, err := env.importBackup(ctx, b, take, nil)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "Imported.")
	if done.Kept != "" {
		fmt.Fprintf(w, "What was here is kept in %s.\n", config.AbbrevPath(done.Kept, env.UserHome))
	}
	return nil
}
