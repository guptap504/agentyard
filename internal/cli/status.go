package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/update"
	"github.com/guptap504/agentyard/internal/versions"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// statuser is a daemon connection that serves `agentyard status`.
type statuser interface {
	Status(ctx context.Context) (control.Status, error)
}

// controller is a daemon connection that can hand over held tasks.
type controller interface {
	Accept(ctx context.Context, task string) error
	Approve(ctx context.Context, task string) error
	Deny(ctx context.Context, task string) error
}

// runStatus is `agentyard status [--json]`: the daemon, each local agent's
// state and inbox, and every task it knows.
func runStatus(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("status", "status [--json]", env)
	asJSON := fs.Bool("json", false, "print the status as one JSON object")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("status takes no arguments (agentyard spec %s shows one agent)", pos[0])
	}
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return env.offlineStatus(ctx, *asJSON)
	}
	if err != nil {
		return err
	}
	s, ok := src.(statuser)
	if !ok {
		return fmt.Errorf("status: this daemon doesn't serve status")
	}
	st, err := s.Status(ctx)
	if err != nil {
		return err
	}
	du := env.diskUsage(ctx)
	if *asJSON {
		return json.NewEncoder(env.Stdout).Encode(statusOutput{DaemonRunning: true, Status: st, Disk: du})
	}
	writeStatus(env.Stdout, st, du, env.UserHome)
	return nil
}

// statusOutput is `status --json`: the daemon's status, plus whether one
// runs (fields are only added).
type statusOutput struct {
	DaemonRunning bool `json:"daemon_running"`
	control.Status
	Disk *diskUsage `json:"disk,omitempty"`
}

// diskUsage is status's disk line: what this home's templates and VMs
// take, the free space, and what agentyard clean would free.
type diskUsage struct {
	clean.Usage
	Volume string `json:"volume"` // a path on the volume with the least free space
	Low    bool   `json:"low"`    // under disk.LowWater free
	home   string // for ~ in the warning
}

// diskUsage measures the home's disk use (nil without Env.Free).
func (env Env) diskUsage(ctx context.Context) *diskUsage {
	if env.Free == nil {
		return nil
	}
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil
	}
	p, err := clean.Make(ctx, env.cleanInputs(m, false))
	if err != nil {
		return nil
	}
	du := &diskUsage{Usage: p.Usage(), Volume: env.dir(), home: env.UserHome}
	du.Free = -1
	for _, path := range []string{env.dir(), env.SmolvmCache} {
		if path == "" {
			continue
		}
		if free, err := env.Free(path); err == nil && (du.Free < 0 || free < du.Free) {
			du.Free, du.Volume = free, path
		}
	}
	if du.Free < 0 {
		return nil
	}
	du.Low = du.Free < disk.LowWater
	return du
}

// writeDisk is status's disk line, and a warning when space is low.
func writeDisk(w io.Writer, du *diskUsage) {
	if du == nil {
		return
	}
	fmt.Fprintf(w, "disk:   templates %s, VMs %s, free %s\n", disk.Human(du.Templates), disk.Human(du.VMs), disk.Human(du.Free))
	if du.Low {
		msg := fmt.Sprintf("warning: only %s free on the volume of %s (under %s): builds and VM creates may fail", disk.Human(du.Free), config.AbbrevPath(du.Volume, du.home), disk.Human(disk.LowWater))
		if du.Frees > 0 {
			msg += "; agentyard clean frees " + disk.Human(du.Frees)
		}
		fmt.Fprintln(w, msg)
	}
}

// offlineStatus is `status` with no daemon: each agent's state from
// smolvm (as list shows it), and no tasks. It isn't an error: the daemon
// starts on demand.
func (env Env) offlineStatus(ctx context.Context, asJSON bool) error {
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return err
	}
	live := env.offlineLive(ctx, specs)
	du := env.diskUsage(ctx)
	st := control.Status{Live: map[string]registry.Live{}, Tasks: []wire.Task{}, Kinds: map[string]string{}}
	for _, s := range specs {
		st.Kinds[s.Address()] = string(s.Kind)
		if st.Lifecycles == nil {
			st.Lifecycles = map[string]string{}
		}
		st.Lifecycles[s.Address()] = s.Lifecycle
		l, ok := live[s.Address()]
		if !ok {
			l = registry.Live{State: state.Unknown}
		}
		st.Live[s.Address()] = l
	}
	used := map[string][]string{}
	for _, s := range specs {
		if s.Local() {
			used[s.Harness] = nil
			if s.Isolation == config.IsolationContainer {
				used[setup.Devcontainer] = nil
				if setup.RunsOwnNode(env.dir()) {
					used[setup.Node] = nil
				}
			}
		}
	}
	if setup.ToolPath(env.dir(), setup.Smolvm) != "" {
		used[setup.Smolvm] = nil
	}
	if setup.ToolPath(env.dir(), setup.Rex) != "" {
		used[setup.Rex] = nil
	}
	if clean.UsesGVisor(env.dir()) {
		used[spec.GVisorTool] = nil
	}
	if _, _, ok := setup.BrowserInstalled(env.dir()); ok {
		used[setup.Browser] = nil
	}
	if _, _, ok := setup.AdBlockerInstalled(env.dir()); ok {
		used[setup.AdBlocker] = nil
	}
	st.Versions = versions.Read(env.dir(), used)
	if asJSON {
		return json.NewEncoder(env.Stdout).Encode(statusOutput{Status: st, Disk: du})
	}
	fmt.Fprintln(env.Stdout, "daemon: not running (it starts on demand: agentyard up, open or restart)")
	writeDisk(env.Stdout, du)
	writeVersions(env.Stdout, st.Versions)
	if len(specs) == 0 {
		fmt.Fprintln(env.Stdout, "\nno agents yet: agentyard add <path>")
		return nil
	}
	writeAgents(env.Stdout, st)
	return nil
}

func writeStatus(w io.Writer, st control.Status, du *diskUsage, home string) {
	if d := st.Daemon; d != nil {
		if d.RexServer == nil { // an older daemon
			rex := d.Rex
			if rex == "" {
				rex = "default server"
			}
			fmt.Fprintf(w, "daemon: running (pid %d, up %s, rex %s)\n", d.PID, time.Since(d.Started).Round(time.Second), rex)
		} else {
			fmt.Fprintf(w, "daemon: running (pid %d, up %s)\n", d.PID, time.Since(d.Started).Round(time.Second))
			writeRexServer(w, d.RexServer, home)
			for _, v := range st.Versions {
				if r := d.RexServer; v.Harness == setup.Rex && r.Own && r.Up && r.Version != "" && v.Version != r.Version {
					fmt.Fprintf(w, "        Rex %s from its next start: its sessions go on until then\n", v.Version)
				}
			}
		}
		if !d.Login.IsZero() && d.LoginVia == "" { // else it has a line below
			fmt.Fprintf(w, "login:  host %s token %s; %s\n", loginHarness().Info().Short, creds.ExpiryText(d.Login, time.Now()), loginHarness().Auth().Host.Text.Renew)
		}
		for _, name := range slices.Sorted(maps.Keys(d.Reused)) {
			for _, l := range d.Reused[name] {
				fmt.Fprintf(w, "login:  %s\n", l)
			}
		}
		if d.Notice != "" {
			fmt.Fprintf(w, "notice: %s\n", d.Notice)
		}
		if d.Older(update.BuildID()) {
			fmt.Fprintf(w, "daemon: %s\n", OlderDaemon)
		}
		if d.MeshError != "" {
			fmt.Fprintf(w, "config: %s (the daemon keeps using the last good config)\n", d.MeshError)
		}
		writeA2ALine(w, d.A2A)
		if d.StoreError != "" {
			fmt.Fprintf(w, "log and tasks: can't be saved now (%s): the daemon keeps them in memory and tries again; don't restart it before they are\n", d.StoreError)
		}
		if d.LastError != "" {
			fmt.Fprintf(w, "credentials: %s\n", d.LastError)
		}
	} else {
		fmt.Fprintln(w, "daemon: running")
	}
	writeDisk(w, du)
	writeVersions(w, st.Versions)
	writeLinks(w, st.Links, time.Now())
	writePaused(w, st.Paused)
	writeGitGuard(w, st.GitGuard, home)
	writeHeld(w, st.Tasks)
	writeAgents(w, st)
	writeWorkers(w, st)
	if len(st.Tasks) == 0 {
		fmt.Fprintln(w, "\nno tasks")
		return
	}
	writeTasks(w, st)
}

// writeVersions is each harness's version here, and smolvm's, and whether it's the newest.
func writeVersions(w io.Writer, vs []versions.Status) {
	for i, v := range vs {
		head := "versions:"
		if i > 0 {
			head = "         "
		}
		fmt.Fprintf(w, "%s %s %s (%s)\n", head, v.Label, harness.Plain(v.Version), v.Text())
		if v.State == versions.Refused && v.Failed.Why != "" {
			fmt.Fprintf(w, "            %s\n", oneLineOf(v.Failed.Why))
		}
		if p := v.Plugin; p != nil {
			fmt.Fprintf(w, "            %s\n", v.PluginText())
			if p.State == versions.Refused && p.Failed.Why != "" {
				fmt.Fprintf(w, "            %s\n", oneLineOf(p.Failed.Why))
			}
		}
	}
}

// writePaused says what agentyard pause holds, first thing: an emergency
// stop must not go unnoticed.
func writePaused(w io.Writer, p *control.PauseInfo) {
	switch {
	case p == nil:
	case p.All:
		fmt.Fprintln(w, "delivery: PAUSED by you: nothing is typed into agents or started for a message; tasks queue (agentyard resume)")
	case len(p.Traces) > 0:
		fmt.Fprintf(w, "delivery: paused for %s: their messages queue (agentyard resume <trace>)\n", strings.Join(p.Traces, ", "))
	}
}

// writeHeld lists the tasks waiting for you: approvals first, then
// accepts, then deferred ones, each with the command that moves it.
func writeHeld(w io.Writer, tasks []wire.Task) {
	groups := []struct{ kind, title, cmds string }{
		{"approval", "Waiting for your approval", "agentyard approve %[1]s  ·  agentyard deny %[1]s"},
		{"accept", "Waiting for you to hand over (you're at the agent's pane)", "agentyard accept %[1]s  ·  agentyard defer %[1]s"},
		{"deferred", "Deferred by you (typed in once nobody is at the agent's pane)", "agentyard accept %[1]s"},
	}
	for _, g := range groups {
		var rows []wire.Task
		for _, t := range tasks {
			if t.Held == g.kind {
				rows = append(rows, t)
			}
		}
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s:\n", g.title)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, t := range rows {
			fmt.Fprintf(tw, "  %s\t%s → %s\t“%s”\t%s\n", t.TaskID, t.From, t.To, t.Message, fmt.Sprintf(g.cmds, t.TaskID))
		}
		tw.Flush()
	}
}

// writeAgents is status's agent table and the subscription load.
func writeAgents(w io.Writer, st control.Status) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	kinds := len(st.Kinds) > 0
	if kinds {
		fmt.Fprintln(tw, "\nAGENT\tKIND\tSTATE\tINBOX\tTASK\tTRACE")
	} else {
		fmt.Fprintln(tw, "\nAGENT\tSTATE\tINBOX\tTASK\tTRACE")
	}
	names := make([]string, 0, len(st.Live))
	for n := range st.Live {
		names = append(names, n)
	}
	slices.Sort(names)
	active := 0
	for _, n := range names {
		l := st.Live[n]
		s := string(l.State)
		if l.Awaits > 0 {
			s += fmt.Sprintf(" (for %d of its subagents)", l.Awaits)
		} else if l.StateReason != "" {
			s += " (" + string(l.StateReason) + ")"
		} else if l.Silent != nil {
			s += " (" + l.Silent.Words() + ")"
		}
		if l.Stale != nil && *l.Stale {
			if l.Update != "" && len(l.Changes) < 2 {
				s += " (restart for " + l.Update + ")"
			} else if len(l.Changes) > 0 {
				s += " stale (spec changed: " + strings.Join(l.Changes, ", ") + ")"
			} else {
				s += " stale (spec changed)"
			}
		}
		if st.Lifecycles[n] == "ephemeral" && l.State == state.Stopped {
			s = "ephemeral: a worker per task"
		}
		if len(l.Held) > 0 {
			s += " (without what its " + config.SpecFileName + " asks for: agentyard approve " + n + ")"
		}
		switch l.State { // other hosts' agents too: the subscription is the account's
		case state.Working, state.Waiting, state.Blocked, state.Starting:
			active++
		}
		task, trace := "-", "-"
		if l.Task != nil {
			task = *l.Task
		}
		if l.Trace != nil {
			trace = *l.Trace
		}
		if kinds {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", n, or(st.Kinds[n], "-"), s, inboxText(l.Inbox), task, trace)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", n, s, inboxText(l.Inbox), task, trace)
		}
	}
	tw.Flush()
	for _, n := range names {
		switch l := st.Live[n]; {
		case l.StateReason == state.ReasonSignIn:
			fmt.Fprintf(w, "\n%s: it's at its sign-in screen: agentyard open %s, and sign in once (that login is for %s alone, no other agent gets it)\n", n, n, n)
		case l.StateReason == state.ReasonAsks:
			fmt.Fprintf(w, "\n%s: it asks something in its window before it starts: agentyard open %s, and answer it\n", n, n)
		case l.StateReason == state.ReasonLoginRefused:
			fmt.Fprintf(w, "\n%s: the login it reuses was refused: sign in again on the machine that has it, then agentyard restart %s\n", n, n)
		case l.LoginEnded != "":
			fmt.Fprintf(w, "\n%s: the login it uses, %s's, has ended: sign in again on %s, and it goes on by itself\n", n, l.LoginEnded, l.LoginEnded)
		case l.SignIn != "":
			fmt.Fprintf(w, "\n%s: it isn't signed in yet: agentyard open %s. %s (That login is for %s alone, no other agent gets it.)\n", n, n, l.SignIn, n)
		case l.OwnLogin:
			fmt.Fprintf(w, "\n%s: it was signed in to in its window, and no other agent gets that login; to keep it for %s alone, set its auth to { mode: login } in mesh.yaml\n", n, n)
		}
		if l := st.Live[n]; l.StartError != "" && l.StateReason == state.ReasonLoginRefused {
			fmt.Fprintf(w, "  %s\n", l.StartError)
		} else if l.StartError != "" {
			fmt.Fprintln(w, "\n"+whyDown(n, l.State, l.StateReason, l.StartError))
		}
	}
	fmt.Fprintf(w, "\nload: %d of %d agents active on the shared subscription\n", active, len(names))
}

// whyDown is why agent n doesn't run, or its last turn failed, and what to do.
func whyDown(n string, st state.State, reason state.Reason, why string) string {
	switch {
	case st == state.Stopped:
		return n + ": its last start failed (agentyard up " + n + " tries again now): " + why
	case st == state.Error && reason == state.ReasonNone:
		return n + ": its last turn failed: " + why + " (agentyard open " + n + ")"
	}
	return n + ": start failed, not retried until that's fixed (agentyard up " + n + " tries now): " + why
}

// writeTasks is status's task table and the active traces.
func writeTasks(w io.Writer, st control.Status) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\nTASK\tFROM → TO\tSTATUS\tTRACE\tMESSAGE")
	open := map[string]int{}
	var traces []string
	for _, t := range st.Tasks {
		status := t.Status
		if t.PeerState != "" {
			status += " · " + t.PeerState
		}
		if t.Error != "" {
			status += ": " + t.Error
		}
		fmt.Fprintf(tw, "%s\t%s → %s\t%s\t%s\t%s\n", t.TaskID, t.From, t.To, status, t.Trace, t.Message)
		if t.Status != wire.TaskCompleted && t.Status != wire.TaskFailed && t.Status != wire.TaskCanceled {
			if open[t.Trace] == 0 {
				traces = append(traces, t.Trace)
			}
			open[t.Trace]++
		}
	}
	tw.Flush()
	if len(traces) > 0 {
		var parts []string
		for _, tr := range traces {
			if len(parts) == 20 {
				parts = append(parts, fmt.Sprintf("and %d more", len(traces)-len(parts)))
				break
			}
			parts = append(parts, fmt.Sprintf("%s (%d open)", tr, open[tr]))
		}
		fmt.Fprintf(w, "\nactive traces: %s\n", strings.Join(parts, ", "))
	}
}

func inboxText(in *registry.Inbox) string {
	if in == nil || in.Total() == 0 {
		return "-"
	}
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{in.AwaitingApproval, "awaiting approval"}, {in.AwaitingAccept, "awaiting accept"}, {in.Queued, "queued"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	return strings.Join(parts, ", ")
}

// deferrer is a daemon connection with agentyard defer.
type deferrer interface {
	Defer(ctx context.Context, task string) error
	SendNow(ctx context.Context, task string) (note string, err error)
}

// runHandOver is `agentyard accept|defer|approve|deny <task>`.
func runHandOver(ctx context.Context, cmd string, args []string, env Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		if cmd == "approve" {
			return usagef("usage: agentyard approve <task>, or <project> for what its %s asks for", config.SpecFileName)
		}
		return usagef("usage: agentyard %s <task>", cmd)
	}
	if cmd == "approve" {
		if m, err := env.loadMesh(); err == nil && m.CheckAgent(args[0]) == nil {
			_, src, err := env.daemon(ctx)
			if err != nil {
				return err
			}
			return env.approveRepo(ctx, src, args[0])
		}
	}
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return err
	}
	c, ok := src.(controller)
	if !ok {
		return fmt.Errorf("%s: this daemon can't do that", cmd)
	}
	if cmd == "approve" {
		if yes, err := env.showTask(ctx, src, args[0]); err != nil || !yes {
			return err
		}
	}
	f := map[string]func(context.Context, string) error{"accept": c.Accept, "approve": c.Approve, "deny": c.Deny}[cmd]
	if cmd == "defer" {
		d, ok := src.(deferrer)
		if !ok {
			return fmt.Errorf("defer: this daemon can't do that (restart it: agentyard down, then agentyard up)")
		}
		f = d.Defer
	}
	if err := f(ctx, args[0]); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: %s\n", cmd, args[0])
	if cmd == "defer" {
		fmt.Fprintf(env.Stdout, "It's typed in by itself once the agent is idle and nobody has been at its pane for a minute; agentyard accept %s hands it over sooner.\n", args[0])
	}
	return nil
}

// writeWorkers is a line for each ephemeral worker with something to say
// (landed, kept and why), after the agents table.
func writeWorkers(w io.Writer, st control.Status) {
	names := make([]string, 0, len(st.Live))
	for n, l := range st.Live {
		if l.Worker != nil && l.Worker.Note != "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(w, "%s: %s\n", n, st.Live[n].Worker.Note)
	}
}

// writeRexServer is the Rex server agents run on, and the agents still on
// another one.
func writeRexServer(w io.Writer, r *rexhome.Info, home string) {
	who := "agentyard's own Rex server"
	if !r.Own {
		who = "the Rex server named (-S or $" + rexhome.EnvServer + ")"
	}
	switch {
	case r.Up:
		var bits []string
		if r.PID > 0 {
			bits = append(bits, fmt.Sprintf("pid %d", r.PID))
		}
		if r.Version != "" {
			bits = append(bits, "Rex "+r.Version)
		}
		bits = append(bits, plural(r.Sessions, "session"))
		if r.Restarts > 0 {
			bits = append(bits, "restarted "+plural(r.Restarts, "time"))
		}
		fmt.Fprintf(w, "rex:    %s, running (%s) at %s\n", who, strings.Join(bits, ", "), r.Addr)
	default:
		msg := r.Error
		if msg == "" {
			msg = "it doesn't answer"
		}
		again := ""
		if r.Own {
			again = "; the daemon starts it again"
		}
		fmt.Fprintf(w, "rex:    %s at %s is down: %s%s\n", who, r.Addr, msg, again)
	}
	if r.StateDir != "" {
		fmt.Fprintf(w, "        state %s, config %s\n", abbrevHome(r.StateDir, home), abbrevHome(r.Config, home))
	}
	if len(r.Elsewhere) > 0 {
		names := slices.Sorted(maps.Keys(r.Elsewhere))
		where := "your default Rex server"
		for _, a := range names {
			if a := r.Elsewhere[a]; a != "" && a != r.DefaultServer {
				where = "another Rex server"
			}
		}
		if len(names) == 1 {
			fmt.Fprintf(w, "rex:    %s still runs on %s, where an older agentyard started it: followed there until it stops; its next start is on %s\n", names[0], where, who)
		} else {
			fmt.Fprintf(w, "rex:    %s still run on %s, where an older agentyard started them: followed there until they stop; each one's next start is on %s\n", strings.Join(names, ", "), where, who)
		}
	}
}

// abbrevHome shows a path under the agentyard home as $AGENTYARD_HOME/….
func abbrevHome(p, home string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join("$AGENTYARD_HOME", rel)
		}
	}
	return p
}
