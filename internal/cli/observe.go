package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// How agents are watched with the tools: agentyard_inspect, _tasks and
// _activity, for an orchestrator over its own agents and for agentyard mcp
// over all. They only read, and start nothing.

// inspected is agentyard_inspect's answer.
type inspected struct {
	Agent string `json:"agent"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	// Reason says more of the state, and NeedsUser that it waits for them.
	Reason     string     `json:"reason,omitempty"`
	NeedsUser  bool       `json:"needs_user"`
	LastChange *time.Time `json:"last_change,omitempty"` // of its state or its messages
	Error      string     `json:"error,omitempty"`
	Harness    string     `json:"harness"`
	Model      string     `json:"model,omitempty"`
	Path       string     `json:"path,omitempty"`
	// After are the changes its next restart applies.
	After []string `json:"after_restart,omitempty"`
	NewVM string   `json:"new_vm,omitempty"`

	// Awaits is how many of its subagents are at work for it, and Instances are
	// those of a subagent that works on several at once.
	Awaits    int          `json:"awaits,omitempty"`
	Instances []instanceOf `json:"instances,omitempty"`

	// Silent: it's at work, and nothing has come from it for a long time.
	Silent *registry.Silence `json:"silent,omitempty"`
	// Reserved are the files it's changing.
	Reserved []registry.Reserved `json:"reserved,omitempty"`

	Tasks    []wire.Task  `json:"open_tasks"` // to it and from it
	Terminal []string     `json:"terminal,omitempty"`
	Tabs     []wire.Tab   `json:"tabs,omitempty"`
	Ports    []wire.Port  `json:"ports,omitempty"`
	Activity []activityAt `json:"activity"`
	// Missing says what of it couldn't be read, and why.
	Missing []string `json:"missing,omitempty"`
}

type instanceOf struct {
	Agent string `json:"agent"`
	State string `json:"state"`
	Task  string `json:"task,omitempty"`
}

type activityAt struct {
	At    time.Time `json:"at"`
	Agent string    `json:"agent,omitempty"`
	Task  string    `json:"task,omitempty"`
	What  string    `json:"what"`
}

func (o orchAdmin) Inspect(ctx context.Context, agent string) (any, error) {
	if agent == "" {
		return nil, errNoAgent
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	snap := o.b.Snapshot(ctx)
	i := slices.IndexFunc(snap.Cards, func(c registry.Card) bool { return c.Address == agent })
	if i < 0 {
		if snap.Err != nil {
			return nil, snap.Err
		}
		return nil, errors.New("no agent " + agent + ": agentyard_status lists them")
	}
	c := snap.Cards[i]
	out := inspected{Agent: agent, Kind: string(c.Kind), State: string(c.State), Reason: str(c.StateReason), NeedsUser: ui.NeedsYou(c), LastChange: c.UpdatedAt,
		Error: c.StartError, Harness: c.Harness, Model: str(c.Model), Path: str(c.Path), After: c.Changes, NewVM: c.NewVM,
		Tasks: tasksOf(snap.Tasks, []string{agent}, false), Awaits: c.Awaits, Silent: c.Silent, Reserved: c.Reserved}
	if c.Instances > 1 {
		for _, x := range snap.Cards {
			if x.Address == agent || x.InstanceOf == agent {
				out.Instances = append(out.Instances, instanceOf{x.Address, string(x.State), str(x.Task)})
			}
		}
	}
	if c.Update != "" {
		out.After = append(slices.Clone(out.After), c.Harness+" "+c.Update)
	}
	// Each may wait for another machine, so they're asked at once.
	var wg sync.WaitGroup
	var tab wire.TabsResult
	var st wire.TabState
	var tabErr, portErr, logErr error
	if ui.Running(c) {
		wg.Go(func() { tab, tabErr = o.ReadTab(ctx, wire.TabParams{Agent: agent, Lines: 20}) })
		wg.Go(func() { st, portErr = o.b.TabState(ctx, agent) })
	}
	wg.Go(func() { out.Activity, logErr = o.activity(ctx, []string{agent}, 10, "port_opened", "port_closed") })
	wg.Wait()
	out.Terminal, out.Tabs = tab.Lines, tab.Tabs
	// Those of the other windows in its session are theirs: a test run there
	// may open dozens.
	out.Ports = slices.DeleteFunc(slices.Clone(st.Ports), func(p wire.Port) bool { return p.Other })
	for _, m := range []struct {
		what string
		err  error
	}{{"terminal", tabErr}, {"ports", portErr}, {"activity", logErr}} {
		if m.err != nil {
			out.Missing = append(out.Missing, m.what+": "+m.err.Error())
		}
	}
	return out, nil
}

// Tasks are those to or from agents (nil: everybody's), the newest first.
func (o orchAdmin) Tasks(ctx context.Context, agents []string, finished bool) (any, error) {
	snap := o.b.Snapshot(ctx)
	if snap.Daemon == nil {
		if snap.Err != nil {
			return nil, snap.Err
		}
		return nil, errors.New("the daemon isn't running, so there are no tasks to see")
	}
	ts := tasksOf(snap.Tasks, agents, finished)
	const most = 50
	out := map[string]any{"tasks": ts[:min(len(ts), most)]}
	if len(ts) > most {
		out["older"] = len(ts) - most
	}
	return out, nil
}

func tasksOf(in []wire.Task, agents []string, finished bool) []wire.Task {
	out := []wire.Task{}
	has := func(addr string, n int) bool { // web/report has its instances' too; web/report#2 its own alone
		return slices.ContainsFunc(agents, func(a string) bool {
			return a == config.FirstOf(addr) || config.FirstOf(a) == config.FirstOf(addr) && config.Instance(a) == max(n, config.Instance(addr))
		})
	}
	for _, t := range in {
		if (finished || taskOpen(t.Status)) && (agents == nil || has(t.To, t.Instance) || has(t.From, 0)) {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b wire.Task) int { return strings.Compare(b.Created, a.Created) })
	return out
}

// Activity is the log's last entries of agents (nil: everybody's), the
// oldest first.
func (o orchAdmin) Activity(ctx context.Context, agents []string, limit int) (any, error) {
	if limit <= 0 {
		limit = 50
	}
	a, err := o.activity(ctx, agents, min(limit, 500))
	return map[string]any{"activity": a}, err
}

func (o orchAdmin) activity(ctx context.Context, agents []string, limit int, without ...string) ([]activityAt, error) {
	of := 0 // every entry, to find limit of the agents'
	if agents == nil {
		of = limit
	}
	lines, err := o.b.Log(ctx, 0, of)
	out := []activityAt{}
	for _, l := range slices.Backward(lines) {
		if agents != nil && !slices.Contains(agents, l.Agent) && !slices.Contains(agents, config.FirstOf(l.Agent)) {
			continue
		}
		if slices.Contains(without, l.Kind) {
			continue
		}
		if out = append(out, activityAt{At: l.At, Agent: l.Who, Task: l.Task, What: cut(l.What, 300)}); len(out) == limit {
			break
		}
	}
	slices.Reverse(out)
	return out, err
}

// cut is s, or its first n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
