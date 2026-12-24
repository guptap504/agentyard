package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// repoAsker is a daemon connection that says what an agent's repo spec asks
// for and takes your answer (control.Client).
type repoAsker interface {
	RepoSpec(ctx context.Context, agent string) (spec.RepoReview, error)
	RepoAnswer(ctx context.Context, p control.RepoAnswerParams) (spec.RepoReview, error)
}

var errOlderRepo = errors.New("the running daemon is older than this agentyard: a start through it would approve whatever the project's " + config.SpecFileName + " asks for, unseen. Restart it first: agentyard daemon restart (agents keep running)")

// repoReview is what agent's repo spec asks for beyond what you approved.
// A daemon from before this question approves all of it at a start of
// yours: with one, it's errOlderRepo if there's anything it could approve,
// which there always is for a restart: the agent runs, and may write the
// file at any moment.
func (env Env) repoReview(ctx context.Context, src registry.Source, agent string, restart bool) (spec.RepoReview, error) {
	if ra, ok := src.(repoAsker); ok {
		r, err := ra.RepoSpec(ctx, agent)
		if err == nil || !strings.Contains(err.Error(), "unknown method") {
			return r, err
		}
	}
	m, err := env.loadMesh()
	if err != nil {
		return spec.RepoReview{}, err
	}
	s, err := spec.ResolveHeld(m, agent, nil)
	if err != nil || s.Kind == spec.KindProject && (restart || !s.Local() || len(s.Held) > 0) { // another machine's file can't be read from here
		return spec.RepoReview{}, errOlderRepo
	}
	return spec.RepoReview{Agent: agent, Older: true}, nil
}

// checkOlder refuses a start through a daemon that would approve a repo
// spec with it. Asking a newer one costs nothing more than its answer.
func (env Env) checkOlder(ctx context.Context, src registry.Source, restart bool, agents ...string) error {
	for _, a := range agents {
		if !restart && running(ctx, src, a) {
			continue // nothing starts
		}
		if _, err := env.repoReview(ctx, src, a, restart); errors.Is(err, errOlderRepo) {
			return err
		}
	}
	return nil
}

func running(ctx context.Context, src registry.Source, agent string) bool {
	live, err := src.Live(ctx)
	st := live[agent].State
	return err == nil && st != "" && st != state.Stopped && st != state.Unknown
}

// residents are the agents that up starts when none is named.
func (env Env) residents() ([]string, error) {
	m, err := env.loadMesh()
	if err != nil {
		return nil, err
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range specs {
		if s.Local() && s.Lifecycle == "resident" {
			out = append(out, s.Address())
		}
	}
	return out, nil
}

// asks reports whether there's a person at a terminal to ask.
func (env Env) asks() bool {
	if !env.IsTTY || env.Stdin == nil {
		return false
	}
	f, ok := env.Stdin.(*os.File)
	return !ok || term.IsTerminal(int(f.Fd()))
}

// askRepo comes before a start (or restart) of agent: what its repo spec
// asks for that you haven't approved is shown, and on a terminal you say
// whether to allow it. It returns whether to start; whatever the answer,
// the daemon applies only what you allowed.
func (env Env) askRepo(ctx context.Context, src registry.Source, agent string, restart bool) (start bool, err error) {
	r, err := env.repoReview(ctx, src, agent, restart)
	switch {
	case errors.Is(err, errOlderRepo) && (restart || !running(ctx, src, agent)):
		return false, err
	case err != nil:
		return true, nil // nothing is approved: the start itself says what's wrong
	}
	asks := r.Asks()
	if len(asks) == 0 || r.Running && !restart {
		return true, nil
	}
	if r.TooMuch != "" || r.Refused || !env.asks() {
		why := "which you haven't allowed"
		if r.Refused {
			why = "which you said no to"
		}
		if r.TooMuch != "" {
			why = "which can't be allowed: " + r.TooMuch
		}
		fmt.Fprintf(env.Stderr, "agentyard: %s starts without what its %s asks for, %s:\n", agent, plaintext.Visible(r.File), why)
		for i, c := range asks {
			if i == 20 {
				fmt.Fprintf(env.Stderr, "  and %d more\n", len(asks)-i)
				break
			}
			fmt.Fprintf(env.Stderr, "  %s\n", plaintext.Visible(c.Short()))
		}
		if r.TooMuch == "" {
			fmt.Fprintf(env.Stderr, "To see all of it and allow it: agentyard approve %s\n", agent)
		}
		return true, nil
	}
	verb := "start"
	if restart {
		verb = "restart"
	}
	return env.askRepoNow(ctx, src.(repoAsker), r, verb)
}

// askRepoNow shows r in full and takes your answer to it, again if the file
// changed under it. verb is what follows ("" for nothing).
func (env Env) askRepoNow(ctx context.Context, ra repoAsker, r spec.RepoReview, verb string) (goOn bool, err error) {
	w := env.Stdout
	for {
		asks := r.Asks()
		if len(asks) == 0 {
			return true, nil
		}
		if r.TooMuch != "" {
			return false, fmt.Errorf("%s: %s", r.Agent, r.TooMuch)
		}
		agent := r.Agent
		fmt.Fprintf(w, "\n%s's %s asks for what you haven't allowed. %s can write that file itself, so read it:\n\n%s\n\n", agent, plaintext.Visible(r.File), agent, spec.AskText(asks, plaintext.Visible))
		n := fmt.Sprintf("All %d things it asks for are above.", len(asks))
		if len(asks) == 1 {
			n = "That's the one thing it asks for."
		}
		for answered := false; !answered; {
			if verb == "" {
				fmt.Fprintf(w, "%s Allow it? [yes/no] ", n)
			} else {
				fmt.Fprintf(w, "%s Allow it and %s, %s without it, or cancel? [allow/without/cancel] ", n, verb, verb)
			}
			line, rerr := readLine(env.Stdin)
			a, allow := strings.ToLower(strings.TrimSpace(line)), false
			switch {
			case verb != "" && (a == "a" || a == "allow"), verb == "" && (a == "y" || a == "yes"):
				allow = true
			case verb != "" && (a == "w" || a == "without"), verb == "" && (a == "n" || a == "no"):
			case a == "c" || a == "cancel" || rerr != nil:
				fmt.Fprintf(w, "\nNothing was allowed.\n")
				return false, nil
			default:
				continue // ask again: a bare Enter is no answer
			}
			next, err := ra.RepoAnswer(ctx, control.RepoAnswerParams{Agent: agent, Allow: allow, Shown: spec.AskIDs(asks)})
			if err != nil {
				return false, err
			}
			if !next.Changed {
				return true, nil
			}
			fmt.Fprintf(w, "\nThe file changed while you read it, so nothing was allowed. This is what it asks for now:\n")
			r, answered = next, true
		}
	}
}

// readLine reads a line and nothing after it: what follows (an attach, the
// next question) reads the terminal too.
func readLine(r io.Reader) (string, error) {
	var out []byte
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n > 0 {
			if b[0] == '\n' {
				return string(out), nil
			}
			if len(out) < 100 {
				out = append(out, b[0])
			}
		}
		if err != nil {
			return "", err
		}
	}
}

// askRepos asks about each of agents before a start; it returns those to
// start.
func (env Env) askRepos(ctx context.Context, src registry.Source, agents []string) ([]string, error) {
	var out []string
	for _, a := range agents {
		start, err := env.askRepo(ctx, src, a, false)
		if err != nil {
			return nil, err
		}
		if start {
			out = append(out, a)
		}
	}
	return out, nil
}

func cancelled(agent, verb string) error {
	return fmt.Errorf("cancelled: %s wasn't %s", agent, verb)
}

// approveRepo is `agentyard approve <project>`: shows what its repo spec
// asks for, and takes your answer.
func (env Env) approveRepo(ctx context.Context, src registry.Source, agent string) error {
	ra, ok := src.(repoAsker)
	if !ok {
		return errOlderRepo
	}
	r, err := ra.RepoSpec(ctx, agent)
	switch {
	case err != nil && strings.Contains(err.Error(), "unknown method"):
		return errOlderRepo
	case err != nil:
		return err
	case r.Older:
		return fmt.Errorf("%s's machine runs an older agentyard, which can't say what its %s asks for: update it in Machines, or with agentyard host add", agent, config.SpecFileName)
	case len(r.Asks()) == 0:
		fmt.Fprintf(env.Stdout, "%s asks for nothing you haven't allowed\n", agent)
		return nil
	case !env.asks():
		return errors.New("approving what a project asks for needs a terminal: it's shown to you first")
	}
	before := spec.AskIDs(r.Changes)
	if _, err := env.askRepoNow(ctx, ra, r, ""); err != nil {
		return err
	}
	if r, err = ra.RepoSpec(ctx, agent); err != nil {
		return err
	}
	if len(before) > 0 && len(r.Asks()) == 0 {
		fmt.Fprintf(env.Stdout, "%s: allowed; it applies from its next start: agentyard restart %s\n", agent, agent)
	}
	return nil
}

// showTask shows a task that would approve something of a repo spec, which
// needs your yes to what's shown; any other is approved as it was.
func (env Env) showTask(ctx context.Context, src registry.Source, id string) (yes bool, err error) {
	ms, ok := src.(messenger)
	if !ok {
		return true, nil
	}
	t, err := ms.Task(ctx, id)
	if err != nil || !t.RepoAsks || t.Status != wire.TaskAwaitingApproval {
		return true, nil // approving it says what's wrong
	}
	if !env.asks() {
		return false, fmt.Errorf("%s approves what a project's %s asks for, which needs a terminal: it's shown to you first", id, config.SpecFileName)
	}
	fmt.Fprintf(env.Stdout, "%s, from %s:\n\n    %s\n\n", id, t.From, strings.ReplaceAll(plaintext.Visible(t.Message), "\n", "\n    "))
	for {
		fmt.Fprint(env.Stdout, "That's all of it. Approve it? [yes/no] ")
		line, err := readLine(env.Stdin)
		switch a := strings.ToLower(strings.TrimSpace(line)); {
		case a == "y" || a == "yes":
			return true, nil
		case a == "n" || a == "no" || err != nil:
			fmt.Fprintf(env.Stdout, "\nNot approved; it still waits. agentyard deny %s refuses it.\n", id)
			return false, nil
		}
	}
}

// approvedSpecs are the mesh's specs as a start would run them now: each
// repo spec held to what the daemon says you approved (none of it with no
// daemon to say).
func (env Env) approvedSpecs(ctx context.Context, m *config.Mesh, names []string) ([]*spec.Spec, error) {
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return nil, err
	}
	src, _ := env.Dial(ctx, env.dir())
	ra, _ := src.(repoAsker)
	for i, s := range specs {
		if !s.Local() || !slices.Contains(names, s.Address()) || s.Repo == nil {
			continue
		}
		var ok *config.Layer
		if ra != nil {
			if r, err := ra.RepoSpec(ctx, s.Address()); err == nil {
				ok = r.Applies
			}
		}
		if specs[i], err = spec.Hold(m, s, ok, s.Isolation == config.IsolationNone || unisolated(env)); err != nil {
			return nil, err
		}
	}
	return specs, nil
}
