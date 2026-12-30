package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/report"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Report is what agentyard knows for a report of a problem (package report).
// It always has something: what can't be read, as what's wrong may be just
// that, is left out.
func (b *uiBackend) Report(ctx context.Context, from string) *report.Facts {
	env := b.env
	snap := b.Snapshot(ctx)
	log := report.ReadLog(daemon.LogFile(env.dir()))
	agents, machines := log.Names()
	known := report.Known{Home: env.UserHome, Folders: map[string]string{}}

	for _, a := range harness.All() {
		known.Public = append(append(known.Public, a.Info().Name, a.Info().Binary), a.Info().Tokens...)
	}
	if u, err := user.Current(); err == nil {
		name := u.Username
		known.User = []string{name, name[strings.LastIndex(name, `\`)+1:], u.Name}
	}
	known.User = append(known.User, filepath.Base(env.UserHome))
	if h, err := os.Hostname(); err == nil {
		known.Machines = append(known.Machines, h)
	}
	if m, err := config.LoadMesh(b.meshFile(), env.UserHome); err == nil {
		for _, h := range m.Hosts {
			known.Machines = append(known.Machines, h.Name)
		}
	}
	e := report.Build(Version, from)
	e.System = sys.OSVersion()
	for _, l := range snap.Links {
		known.Machines = append(known.Machines, l.Host, l.Self)
		if l.Host != "" {
			e.Machines++
		}
		if l.Up {
			e.Links++
		}
	}
	known.Machines = append(known.Machines, machines...)
	switch {
	case snap.Daemon == nil:
		e.Daemon = "stopped"
	case snap.DaemonOlder:
		e.Daemon = "running, of another version than this"
	default:
		e.Daemon = "running"
	}
	if snap.Err != nil {
		e.Daemon += "; " + snap.Err.Error()
	}

	b.mu.Lock()
	specs := b.specs
	b.mu.Unlock()
	f := &report.Facts{Log: log, Now: time.Now()}
	of := map[string]versions.Status{}
	for _, v := range snap.Versions {
		of[v.Harness] = v
	}
	for _, c := range snap.Cards {
		known.Agents = append(known.Agents, c.Address)
		if c.Path != nil {
			known.Folders[c.Address] = *c.Path
		}
		a := report.Agent{Address: c.Address, Kind: string(c.Kind), Harness: c.Harness, Lifecycle: c.Lifecycle, Remote: c.Host != nil, State: string(c.State), StartError: c.StartError}
		if c.StateReason != nil {
			a.StateReason = *c.StateReason
		}
		if sp := specs[c.Address]; sp != nil && c.Host == nil { // another machine's best isn't this one's
			a.Isolation = sp.Isolation
		}
		if c.Host == nil {
			a.Version = of[c.Harness].Version
		}
		f.Agents = append(f.Agents, a)
	}
	for _, a := range agents {
		if !slices.Contains(known.Agents, a) {
			known.Agents = append(known.Agents, a)
		}
	}
	e.Agents = len(snap.Cards)
	f.Scrub = report.NewScrubber(known)
	e.Daemon = f.Scrub.Text(e.Daemon)
	for _, v := range snap.Versions {
		if e.Tools == nil {
			e.Tools = map[string]string{}
		}
		text := v.Text()
		if v.Failed != nil {
			text += fmt.Sprintf("; %s failed %s: %s", v.Failed.Version, cmp.Or(v.Failed.Check, "to start"), v.Failed.Why)
		}
		e.Tools[v.Harness] = f.Scrub.Text(strings.TrimSpace(v.Version + " (" + text + ")"))
	}
	f.Env = e
	return f
}

// runReport is `agentyard report [project] [-m text] [--all] [--no-events]`.
func runReport(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("report", "report [project] [-m text] [--all] [--no-events]  (a problem as a GitHub issue, in Markdown: read it, then file it; nothing is sent)", env)
	said := fs.String("m", "", "what happened, in your words")
	all := fs.Bool("all", false, "all of what the daemon did lately, not only the last steps")
	none := fs.Bool("no-events", false, "nothing of what the daemon did")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usagef("report is about one agent, or none (got %s)", strings.Join(pos, ", "))
	}
	w := report.Words{Happened: *said, AllEvents: *all, NoEvents: *none}
	b := newUIBackend(env)
	defer b.close()
	f := b.Report(ctx, "cli")
	if len(pos) == 1 {
		i := slices.IndexFunc(f.Agents, func(a report.Agent) bool { return a.Address == pos[0] })
		if i < 0 {
			if err := env.checkAgents(pos[0]); err != nil {
				return err
			}
			return fmt.Errorf("no agent %s", pos[0])
		}
		w.Agent = f.Agents[i].Address
	}
	fmt.Fprint(env.Stdout, f.Make(w).Issue())
	if env.IsTTY {
		fmt.Fprintf(env.Stderr, "\nNothing was sent. Issues are public: read it, then paste it at %s\n", report.New)
	}
	return nil
}
