package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/registry"
)

const gitUsage = `Usage: agentyard git review <project> [--json]  what changed in the project's .git since you last accepted it, values in full
       agentyard git accept <project>          take the .git that review showed as the accepted state

An agent writes its project's .git, so it could set a config key (core.fsmonitor,
a filter, core.hooksPath, …) or add a hook that runs a command the next time
you run git in that folder on this machine. The daemon keeps an accepted snapshot of
those keys and hooks, compares it after every turn and task and every minute,
and warns in agentyard status, the log and agentyard events until you look.
Nothing is blocked: agents may add hooks because you asked them to.
`

// gitGuarder is a daemon connection with the .git watch.
type gitGuarder interface {
	GitReview(ctx context.Context, agent string) (gitguard.Review, error)
	GitAccept(ctx context.Context, agent string) (gitguard.Review, error)
}

// runGit is `agentyard git review|accept <project>`.
func runGit(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(env.Stdout, gitUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	if sub != "review" && sub != "accept" {
		return usagef("unknown git command %q (review or accept)", sub)
	}
	fs := newFlagSet("git "+sub, "git "+sub+" <project>", env)
	asJSON := fs.Bool("json", false, "print the review as JSON")
	pos, err := parseFlags(fs, rest)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard git %s <project>", sub)
	}
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return fmt.Errorf("git %s: the daemon isn't running, and the .git watch runs in it (agentyard up starts it)", sub)
	}
	if err != nil {
		return err
	}
	g, ok := src.(gitGuarder)
	if !ok {
		return fmt.Errorf("git %s: this daemon has no .git watch (restart it: agentyard down, then agentyard up)", sub)
	}
	if sub == "accept" {
		r, err := g.GitAccept(ctx, pos[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(env.Stdout).Encode(r)
		}
		if len(r.Changes) == 0 {
			fmt.Fprintf(env.Stdout, "nothing to accept: %s's .git matches the accepted state (%s)\n", r.Agent, r.Count)
			return nil
		}
		fmt.Fprintf(env.Stdout, "accepted %s's .git as it is now: %s\nThe watch compares with this from now on.\n", r.Agent, gitguard.Summary(r.Changes, 0))
		return nil
	}
	r, err := g.GitReview(ctx, pos[0])
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(env.Stdout).Encode(r)
	}
	writeReview(env.Stdout, r, env.UserHome)
	return nil
}

// writeReview prints a review: each change with its values, the first
// lines of each new or changed hook, and how to undo or accept it.
func writeReview(w io.Writer, r gitguard.Review, home string) {
	path := config.AbbrevPath(r.Path, home)
	since := "the snapshot taken when the agent first started"
	if r.Accepted {
		since = "the state you accepted"
	}
	when := r.Baseline.Local().Format("2006-01-02 15:04")
	if len(r.Changes) == 0 {
		fmt.Fprintf(w, "%s: .git matches %s (%s): %s\n", r.Agent, since, when, r.Count)
		return
	}
	fmt.Fprintf(w, "%s: .git changed since %s (%s)\nfolder: %s\n\n", r.Agent, since, when, path)
	for _, c := range r.Changes {
		head := gitguard.Printable(c.Name) + " " + c.What
		if c.Kind == "config" && c.File != "" {
			head += "  (" + gitguard.Printable(c.File) + ")"
		}
		fmt.Fprintf(w, "  %-7s %s\n", c.Kind, head)
		for _, l := range valueLines(c.Old) {
			fmt.Fprintf(w, "          - %s\n", l)
		}
		for _, l := range valueLines(c.New) {
			fmt.Fprintf(w, "          + %s\n", l)
		}
		if p := r.Previews[c.Name]; p != "" {
			for l := range strings.SplitSeq(strings.TrimSuffix(p, "\n"), "\n") {
				fmt.Fprintf(w, "          | %s\n", l)
			}
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "  note: %s\n", gitguard.Printable(n))
	}
	var undo []string
	for _, c := range r.Changes {
		if u := c.Undo(); u != "" {
			undo = append(undo, u)
		}
	}
	fmt.Fprintln(w, "\nagentyard ran none of this.")
	if len(undo) > 0 {
		fmt.Fprintf(w, "To undo it, in %s:\n", path)
		for _, u := range undo {
			fmt.Fprintf(w, "  %s\n", gitguard.Printable(u))
		}
	}
	fmt.Fprintf(w, "If you asked %s for this, accept it: agentyard git accept %s\n", r.Agent, r.Agent)
}

// valueLines is a value's lines, with control characters escaped so a
// planted value can't write to the terminal.
func valueLines(v string) []string {
	if v == "" {
		return nil
	}
	var out []string
	for l := range strings.SplitSeq(v, "\n") {
		out = append(out, gitguard.Printable(l))
	}
	return out
}

// writeGitGuard is status's .git warnings, near the top: running git in
// that folder could run what the agent planted.
func writeGitGuard(w io.Writer, ws []gitguard.Warning, home string) {
	for _, g := range ws {
		fmt.Fprintf(w, "warning: %s (since %s)\n", g.Text(home), ago(g.Since))
	}
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "now"
	}
	d := time.Since(t).Round(time.Second)
	if d < time.Second {
		return "now"
	}
	return d.String() + " ago"
}
