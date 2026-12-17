package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// statuser is a daemon connection that serves `smolmesh status`.
type statuser interface {
	Status(ctx context.Context) (control.Status, error)
}

// controller is a daemon connection that can hand over held tasks.
type controller interface {
	Accept(ctx context.Context, task string) error
	Approve(ctx context.Context, task string) error
	Deny(ctx context.Context, task string) error
}

// runStatus is `smolmesh status [--json]`: the daemon, each local agent's
// state and inbox, and every task it knows.
func runStatus(ctx context.Context, args []string, env Env) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	asJSON := fs.Bool("json", false, "print the status as one JSON object")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	src, err := env.Dial(ctx, env.dir())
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
	if *asJSON {
		return json.NewEncoder(env.Stdout).Encode(st)
	}
	writeStatus(env.Stdout, st)
	return nil
}

func writeStatus(w io.Writer, st control.Status) {
	if d := st.Daemon; d != nil {
		rex := d.Rex
		if rex == "" {
			rex = "default server"
		}
		fmt.Fprintf(w, "daemon: running (pid %d, up %s, rex %s)\n", d.PID, time.Since(d.Started).Round(time.Second), rex)
		if !d.Login.IsZero() {
			fmt.Fprintf(w, "login:  host Claude token expires %s (in %s)\n", d.Login.Local().Format("Jan 2 15:04"), time.Until(d.Login).Round(time.Minute))
		}
		if d.Notice != "" {
			fmt.Fprintf(w, "notice: %s\n", d.Notice)
		}
		if d.LastError != "" {
			fmt.Fprintf(w, "credentials: %s\n", d.LastError)
		}
	} else {
		fmt.Fprintln(w, "daemon: running")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\nAGENT\tSTATE\tINBOX\tTASK\tTRACE")
	names := make([]string, 0, len(st.Live))
	for n := range st.Live {
		names = append(names, n)
	}
	slices.Sort(names)
	active := 0
	for _, n := range names {
		l := st.Live[n]
		s := string(l.State)
		if l.StateReason != "" {
			s += " (" + string(l.StateReason) + ")"
		}
		if l.Stale != nil && *l.Stale {
			s += " stale (spec changed)"
		}
		switch l.State {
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
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", n, s, inboxText(l.Inbox), task, trace)
	}
	tw.Flush()
	fmt.Fprintf(w, "\nload: %d of %d agents active on the shared subscription\n", active, len(names))
	if len(st.Tasks) == 0 {
		fmt.Fprintln(w, "\nno tasks")
		return
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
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

// runHandOver is `smolmesh accept|approve|deny <task>`.
func runHandOver(ctx context.Context, cmd string, args []string, env Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usagef("usage: smolmesh %s <task>", cmd)
	}
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return err
	}
	c, ok := src.(controller)
	if !ok {
		return fmt.Errorf("%s: this daemon can't do that", cmd)
	}
	f := map[string]func(context.Context, string) error{"accept": c.Accept, "approve": c.Approve, "deny": c.Deny}[cmd]
	if err := f(ctx, args[0]); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s: %s\n", cmd, args[0])
	return nil
}
