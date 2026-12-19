package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/registry"
)

// emergency is a daemon connection with agentyard pause, resume and kill.
type emergency interface {
	Pause(ctx context.Context, trace string) ([]string, error)
	Resume(ctx context.Context, trace string) ([]string, error)
	Kill(ctx context.Context, trace string) ([]string, error)
}

// runEmergency is `agentyard pause|resume|kill [trace]` (PLAN §8 CLI,
// emergency stops). They need a running daemon: with none, nothing is
// being delivered.
func runEmergency(ctx context.Context, cmd string, args []string, env Env) error {
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Fprint(env.Stderr, emergencyHelp[cmd])
			return nil
		}
		return usagef("usage: agentyard %s [trace]", cmd)
	}
	trace := ""
	if len(args) == 1 {
		trace = args[0]
		if !strings.HasPrefix(trace, "tr-") {
			return usagef("%s takes a trace id like tr-3 (agentyard status lists the active traces), not %q", cmd, trace)
		}
	}
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return fmt.Errorf("no daemon is running, so nothing is being delivered (agentyard status)")
	}
	if err != nil {
		return err
	}
	e, ok := src.(emergency)
	if !ok {
		return fmt.Errorf("%s: this daemon can't do that (restart it: agentyard down, then agentyard up)", cmd)
	}
	w := env.Stdout
	switch cmd {
	case "pause":
		ids, err := e.Pause(ctx, trace)
		if err != nil {
			return err
		}
		if trace == "" {
			fmt.Fprintln(w, "paused: agentyard types nothing more into any agent and starts none for a message. New tasks still queue, and their senders see \"paused by you\". Agents keep running.")
		} else {
			fmt.Fprintf(w, "paused %s: nothing more of it is typed into an agent or started. Agents keep running.\n", trace)
		}
		if len(ids) > 0 {
			fmt.Fprintf(w, "held: %s\n", strings.Join(ids, ", "))
		}
		fmt.Fprintf(w, "agentyard resume%s lets it go; agentyard kill%s cancels it.\n", sp(trace), sp(trace))
	case "resume":
		ids, err := e.Resume(ctx, trace)
		if err != nil {
			return err
		}
		what := "delivery"
		if trace != "" {
			what = trace
		}
		fmt.Fprintf(w, "resumed %s: queued messages are typed in again as each agent is ready.\n", what)
		if len(ids) > 0 {
			fmt.Fprintf(w, "moving again: %s\n", strings.Join(ids, ", "))
		}
	case "kill":
		ids, err := e.Kill(ctx, trace)
		if err != nil {
			return err
		}
		what := "every trace"
		if trace != "" {
			what = trace
		}
		if len(ids) == 0 {
			fmt.Fprintf(w, "killed %s: no open tasks to cancel.\n", what)
			return nil
		}
		fmt.Fprintf(w, "killed %s: cancelled %s.\n", what, strings.Join(ids, ", "))
		fmt.Fprintln(w, "Their waiting calls returned as cancelled, and nothing more is typed for them. The agents keep running (agentyard stop <agent> stops one); a2a_check_inbox still shows what was killed.")
	}
	return nil
}

func sp(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

var emergencyHelp = map[string]string{
	"pause":  "Usage: agentyard pause [trace]\n  Hold all delivery (or one trace's): nothing more is typed into an agent or started for a message. New tasks queue.\n",
	"resume": "Usage: agentyard resume [trace]\n  Let paused delivery go again: everything, or one trace.\n",
	"kill":   "Usage: agentyard kill [trace]\n  Cancel every open task in the trace (or every open task): waiting calls return cancelled, nothing more is typed for them. Agents keep running.\n",
}
