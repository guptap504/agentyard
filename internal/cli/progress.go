package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// progressFlags are the output flags of the commands that show progress
// (up, open, restart, build, events).
type progressFlags struct {
	json, quiet, verbose bool
	color                string
}

func (pf *progressFlags) register(fs *flag.FlagSet) {
	fs.BoolVar(&pf.json, "json", false, "JSON Lines: one progress event per line")
	fs.BoolVar(&pf.quiet, "q", false, "only each agent's final line")
	fs.BoolVar(&pf.verbose, "v", false, "also the template build's output lines")
	fs.StringVar(&pf.color, "color", "auto", "colour: auto (on a terminal, unless NO_COLOR is set), always or never")
}

// renderer makes the Renderer these flags ask for, on stdout.
func (pf *progressFlags) renderer(env Env, agents []string, withTime bool) (*progress.Renderer, error) {
	color, err := progress.ColorEnabled(pf.color, env.IsTTY, env.Getenv)
	if err != nil {
		return nil, usagef("%v", err)
	}
	var loc *time.Location
	if l, err := time.LoadLocation(env.TZ); err == nil && env.TZ != "" {
		loc = l
	}
	return progress.NewRenderer(env.Stdout, progress.RenderOptions{
		JSON: pf.json, Color: color, Quiet: pf.quiet, Verbose: pf.verbose, Time: withTime, Loc: loc, Agents: agents,
		Live: env.IsTTY && !pf.json, Width: env.Width, // a download's bytes on one line that updates
	}), nil
}

// eventer is a daemon connection that streams progress (control.Client).
type eventer interface {
	Events(ctx context.Context, agents []string) (*control.EventStream, error)
}

// subscribe opens a progress stream for agents (none: all) before the
// caller makes its request, so no event can be missed. A daemon (or a
// test double) that can't stream returns progress.ErrUnsupported: callers
// fall back to polling state.
// replayer is a daemon connection that remembers recent events.
type replayer interface {
	EventsReplay(ctx context.Context, agents []string, since time.Duration, n int) (*control.EventStream, error)
}

func subscribe(ctx context.Context, src registry.Source, agents []string) (*control.EventStream, error) {
	ev, ok := src.(eventer)
	if !ok {
		return nil, progress.ErrUnsupported
	}
	return ev.Events(ctx, agents)
}

// noProgressFor is how long a start may go without any progress event
// before the CLI gives up waiting (the agent keeps starting).
const noProgressFor = 5 * time.Minute

// linkEvery is how often a start on another machine looks at its link.
var linkEvery = time.Second

// waitEvents renders the agents' events until each has a final one
// (ready, or a failure). It fails if any start failed or ended blocked or
// in error, like waitUp.
func waitEvents(ctx context.Context, src registry.Source, st *control.EventStream, r *progress.Renderer, agents []string) error {
	pending := map[string]bool{}
	for _, a := range agents {
		pending[a] = true
	}
	var failed []string
	idle := time.NewTimer(noProgressFor)
	defer idle.Stop()
	links := linkWatch{down: map[string]bool{}, back: map[string]int{}}
	var tick <-chan time.Time
	if slices.ContainsFunc(agents, func(a string) bool { return strings.Contains(a, "@") }) {
		t := time.NewTicker(linkEvery)
		defer t.Stop()
		tick = t.C
	}
	for len(pending) > 0 {
		select {
		case <-tick:
			live, err := src.Live(ctx)
			if err != nil {
				continue // the stream says it, if the daemon is gone
			}
			for _, a := range slices.Sorted(maps.Keys(pending)) {
				e, ok := links.look(live, a)
				if !ok {
					continue
				}
				r.Event(e)
				if e.Final() {
					delete(pending, a)
					if e.Status == progress.Fail {
						failed = append(failed, a)
					}
				}
			}
		case e, ok := <-st.C:
			if !ok {
				if err := st.Err(); err != nil {
					return err
				}
				return ctx.Err()
			}
			if !pending[e.Agent] {
				continue
			}
			r.Event(e)
			idle.Reset(noProgressFor)
			if e.Final() {
				delete(pending, e.Agent)
				if e.Status == progress.Fail {
					failed = append(failed, e.Agent)
				}
			}
		case <-idle.C:
			for _, a := range slices.Sorted(maps.Keys(pending)) {
				r.Event(progress.Event{Time: time.Now(), Agent: a, Step: progress.StepReady, Status: progress.Fail,
					Msg:    fmt.Sprintf("no progress for %s; it may still be starting", progress.Dur(noProgressFor)),
					Detail: map[string]any{progress.DetailHint: "agentyard status; agentyard events " + a}})
				failed = append(failed, a)
			}
			pending = nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return notUp(failed)
	}
	return nil
}

func notUp(failed []string) error {
	return fmt.Errorf("%s didn't come up cleanly: see agentyard status and %s", strings.Join(failed, ", "), broker.LogOf(failed[0]))
}

// linkWatch follows agents that start on other machines while the link to
// theirs is down: what they said meanwhile never comes, so once it's back
// their state says how the start went.
type linkWatch struct {
	down map[string]bool
	back map[string]int // looks since it's back: the first may be at what was heard before
}

// look is what there is to say of agent, if anything.
func (w *linkWatch) look(live map[string]registry.Live, agent string) (e progress.Event, ok bool) {
	_, host, far := strings.Cut(agent, "@")
	l := live[agent]
	if !far {
		return e, false
	}
	e = progress.Event{Time: time.Now(), Agent: agent, Op: progress.OpUp, Step: progress.StepReady}
	if l.StateReason == state.ReasonLinkDown {
		first := !w.down[agent]
		w.down[agent], w.back[agent] = true, 0
		e.Status, e.Msg = progress.Warn, "the link to "+host+" is down: whether it starts there shows once it's back"
		return e, first
	}
	if w.back[agent]++; !w.down[agent] || w.back[agent] < 3 {
		return e, false
	}
	e.Msg = string(l.State)
	switch {
	case l.State == state.Idle, l.State == state.Working, l.State == state.Waiting:
		e.Status = progress.OK
	case l.StartError != "":
		e.Status, e.Msg = progress.Fail, "start failed: "+l.StartError
	case l.State == state.Error, l.State == state.Blocked:
		if l.StateReason != "" {
			e.Msg += " (" + string(l.StateReason) + ")"
		}
		e.Status, e.Detail = progress.Fail, map[string]any{progress.DetailHint: "agentyard open " + agent}
	default:
		return e, false
	}
	return e, true
}

// runEvents is `agentyard events [--json] [agents…]`: the daemon's live
// progress (spawns started by messages as well as by commands), until
// interrupted.
func runEvents(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("events", "events [--since DUR] [--last N] [--json] [-q] [-v] [--color auto|always|never] [agents…]", env)
	var pf progressFlags
	pf.register(fs)
	since := fs.Duration("since", 0, "first replay what the daemon remembers from this long ago (e.g. 10m)")
	last := fs.Int("last", 0, "first replay the last N remembered events")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if err := env.checkAgents(pos...); err != nil {
		return err
	}
	r, err := pf.renderer(env, pos, true)
	if err != nil {
		return err
	}
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return err
	}
	var st *control.EventStream
	if rp, ok := src.(replayer); ok && (*since > 0 || *last > 0) {
		st, err = rp.EventsReplay(ctx, pos, *since, *last)
	} else {
		st, err = subscribe(ctx, src, pos)
	}
	if errors.Is(err, progress.ErrUnsupported) {
		return errors.New("the running daemon is older than this agentyard and doesn't stream progress; restart it to use events")
	}
	if err != nil {
		return err
	}
	defer st.Close()
	if !pf.json && env.IsTTY {
		fmt.Fprintln(env.Stderr, "agentyard: streaming progress; Ctrl-C to stop")
	}
	for e := range st.C {
		r.Event(e)
	}
	if ctx.Err() != nil {
		return nil
	}
	return st.Err()
}
