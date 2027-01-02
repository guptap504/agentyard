// Package registry builds agent cards (PLAN.md §4.1, §8.1) from config, the
// resolved specs, and live state from the daemon when one is reachable.
//
// The registry is config, not liveness: every agent in mesh.yaml has a card
// whether or not it's running. Live state is layered on top through a
// Source, which the daemon implements in a later slice. With no daemon,
// every agent's state is unknown.
package registry

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// Card is one agent's record: `agentyard list --json` prints one per line.
// It's a superset of the A2A-shaped agent card. Fields are only ever added;
// absent values are null, never omitted (§8.1).
type Card struct {
	Address          string      `json:"address"`
	Name             string      `json:"name"`
	Host             *string     `json:"host"` // null = local
	Kind             spec.Kind   `json:"kind"`
	State            state.State `json:"state"`
	Stale            *bool       `json:"stale"` // running on an older spec or template; null if unknown
	Harness          string      `json:"harness"`
	Model            *string     `json:"model"`
	Lifecycle        string      `json:"lifecycle"`
	Inbound          string      `json:"inbound"`
	ApprovalRequired bool        `json:"approval_required"`
	Inbox            *Inbox      `json:"inbox"`
	Task             *string     `json:"task"`
	Trace            *string     `json:"trace"`
	Path             *string     `json:"path"` // ~-abbreviated; null for those without a folder
	RexSession       string      `json:"rex_session"`
	Description      *string     `json:"description"`
	UpdatedAt        *time.Time  `json:"updated_at"`
	// StateReason says why: broker_restart, signals_disagree, link_down or
	// not_shared for unknown; start_timeout, start_failed, no_folder or no_disk_space
	// for error; ended for stopped, when nobody stopped it.
	// Null otherwise, and when there's no daemon.
	StateReason *string `json:"state_reason"`
	// StartError is why its last start failed, in words, while it waits
	// for that to be fixed or for the next try ("" otherwise).
	StartError string `json:"start_error,omitempty"`
	// Changes are what its spec changed since it started, while it's
	// stale ("model haiku → sonnet", "egress +github.com"). NewVM says
	// why applying them takes a new VM; empty: a restart keeps its VM and
	// only restarts the harness.
	Changes []string `json:"changes,omitempty"`
	NewVM   string   `json:"new_vm,omitempty"`
	// Held is what its repo spec asks for that it starts (or runs) without
	// until the user allows it, in short words: "egress +evil.example".
	Held []string `json:"held,omitempty"`
	// Update is the version of its harness that its next start has, when
	// the one running is another.
	Update string `json:"update,omitempty"`
	// OwnLogin, SignIn and LoginEnded: see Live.
	OwnLogin   bool   `json:"own_login,omitempty"`
	SignIn     string `json:"sign_in,omitempty"`
	LoginEnded string `json:"login_ended,omitempty"`
	// Allows is which links of an agent on another machine that machine
	// allows, by its own mesh.yaml: a task between two needs both sides'
	// leave. Null: not known (its link is down, or its agentyard is older),
	// and for this machine's own.
	Allows *Allows `json:"allows,omitempty"`
	// Parent is the address of the agent it's a subagent of: it shares that
	// one's folder, sandbox and logins. "" for every other agent.
	Parent string `json:"parent,omitempty"`
	// Awaits is how many of its subagents are at work for it while it waits for
	// them (state waiting, reason subagents).
	Awaits int `json:"awaits,omitempty"`
	// Silent: it's at work, and nothing has come from it for a long time.
	Silent *Silence `json:"silent,omitempty"`
	// Reserved are the files it's changing, where it isn't alone in its folder.
	Reserved []Reserved `json:"reserved,omitempty"`
	// Instances is how many tasks a subagent works on at once, if more than
	// one, and InstancesWorking how many of those instances are at work. Each
	// but the first has a card of its own while it runs, with the first's
	// address in InstanceOf: that one is written to.
	Instances        int    `json:"instances,omitempty"`
	InstancesWorking int    `json:"instances_working,omitempty"`
	InstanceOf       string `json:"instance_of,omitempty"`
}

// Allows is what the machine of a card's agent lets it exchange with this
// one's agents, named as this machine names them.
type Allows struct {
	From []string `json:"from"` // these may send it tasks
	To   []string `json:"to"`   // it may send these tasks
	// All: To also has its own machine's agents. Without it, this machine
	// is told only of what concerns its own.
	All bool `json:"all,omitempty"`
	// ToUnknown: that machine doesn't share this agent, so whom it may send
	// tasks to isn't known, only that nobody here may send it any.
	ToUnknown bool `json:"to_unknown,omitempty"`
}

// Inbox counts messages waiting for an agent.
type Inbox struct {
	Queued           int `json:"queued"`
	AwaitingAccept   int `json:"awaiting_accept"`
	AwaitingApproval int `json:"awaiting_approval"`
}

// Total is the inbox column of `list`.
func (i Inbox) Total() int { return i.Queued + i.AwaitingAccept + i.AwaitingApproval }

// HostName is the host column: "local" or the host's name.
func (c *Card) HostName() string {
	if c.Host == nil {
		return config.LocalHost
	}
	return *c.Host
}

// Silence is since when an agent at work has said nothing. It may be stuck,
// or in something that takes long: Tool, as its coding agent calls it, if
// that's known.
type Silence struct {
	Since time.Time `json:"since"`
	Tool  string    `json:"tool,omitempty"`
}

// Words says it in a sentence, with the time here.
func (s Silence) Words() string {
	at := s.Since.Local().Format("15:04")
	if s.Tool != "" {
		return "nothing from it since it began " + s.Tool + " at " + at
	}
	return "nothing from it since " + at
}

// Reserved is a file or folder an agent is changing, which the others in its
// folder leave alone: a path in the project's folder, or a full one.
type Reserved struct {
	Path  string    `json:"path"`
	Why   string    `json:"why,omitempty"`
	Since time.Time `json:"since"`
}

// Live is what the daemon knows about an agent.
type Live struct {
	State       state.State  `json:"state"`
	StateReason state.Reason `json:"state_reason,omitempty"`
	Stale       *bool        `json:"stale,omitempty"`
	Inbox       *Inbox       `json:"inbox,omitempty"`
	Task        *string      `json:"task,omitempty"` // the inbound task it's working on
	Trace       *string      `json:"trace,omitempty"`
	UpdatedAt   *time.Time   `json:"updated_at,omitempty"`
	// StartError is why the last start failed, while the agent waits for
	// that to be fixed (state error, reason start_failed or no_disk_space) or
	// for the next try (state stopped);
	// or, for one that's up (state error, no reason), what its harness said
	// went wrong in its last turn, such as a limit reached.
	StartError string `json:"start_error,omitempty"`
	// OwnLogin: it's set to reuse its machine's login, and somebody signed
	// in inside its window, so it holds one of its own.
	OwnLogin bool `json:"own_login,omitempty"`
	// SignIn: it runs with a login of its own to make, and none made yet:
	// how, in its harness's words. Some show no sign-in screen of theirs.
	SignIn string `json:"sign_in,omitempty"`
	// LoginEnded is the computer whose login it uses, once that has ended:
	// it goes on by itself when that computer is there and signed in again.
	LoginEnded string `json:"login_ended,omitempty"`
	// Changes, NewVM and Held: see Card.
	Changes []string `json:"changes,omitempty"`
	NewVM   string   `json:"new_vm,omitempty"`
	Held    []string `json:"held,omitempty"`
	// Update is the version of its harness that a restart would bring, if
	// it runs another.
	Update string `json:"update,omitempty"`
	// Awaits, Silent and Reserved: see Card.
	Awaits   int        `json:"awaits,omitempty"`
	Silent   *Silence   `json:"silent,omitempty"`
	Reserved []Reserved `json:"reserved,omitempty"`
	// As is set with Held: what it starts (or runs) as without that, which
	// a reader of its repo spec can't tell.
	As *RunsAs `json:"as,omitempty"`
	// Remote is what an agent's own host says about it, for an agent on
	// another host: its host resolves its spec, so it knows best.
	Remote *RemoteInfo `json:"remote,omitempty"`
	// Allows is the card's.
	Allows *Allows `json:"allows,omitempty"`
	// Worker is set for an ephemeral project's worker (project#task),
	// which has no spec of its own: Build lists it after the mesh's agents.
	Worker *WorkerInfo `json:"worker,omitempty"`
}

// WorkerInfo is what a worker's card needs beyond its live state.
type WorkerInfo struct {
	Project string `json:"project"`
	Task    string `json:"task"`
	From    string `json:"from,omitempty"` // who sent the task
	Path    string `json:"path,omitempty"` // its workspace, ~-abbreviated
	// Note is where the worker is in its life: "landing", "landed
	// agentyard/t-1 at 3f2a9c1", "done · touched: close its window to
	// discard", "kept (keep_failed): agentyard discard …".
	Note string `json:"note,omitempty"`
}

// RemoteInfo is a remote agent's card fields as its host shares them.
type RemoteInfo struct {
	Description      string `json:"description,omitempty"`
	Harness          string `json:"harness,omitempty"`
	Model            string `json:"model,omitempty"`
	Lifecycle        string `json:"lifecycle,omitempty"`
	Inbound          string `json:"inbound,omitempty"`
	ApprovalRequired bool   `json:"approval_required"`
	Path             string `json:"path,omitempty"` // as its host shows it (~/…)
	RexSession       string `json:"rex_session,omitempty"`
	Instances        int    `json:"instances,omitempty"`
}

// Source supplies live state, keyed by agent address. An agent it doesn't
// mention is unknown (for example a remote agent whose link is down).
type Source interface {
	Live(ctx context.Context) (map[string]Live, error)
}

// Watcher is a Source that can also stream changes (`list --watch`).
// It calls fn with each agent's card whenever its live state changes, until
// ctx ends.
type Watcher interface {
	Source
	Watch(ctx context.Context, cards []Card, fn func(Card) error) error
}

// ErrNoDaemon means no agentyard daemon is reachable.
var ErrNoDaemon = errors.New("the agentyard daemon isn't running")

// Offline is the Source used when there's no daemon: nothing is known.
type Offline struct{}

func (Offline) Live(context.Context) (map[string]Live, error) { return map[string]Live{}, nil }

// Build makes one card per spec, applies live state, and sorts them: local
// agents first, then by address (§8.1), so the order is stable.
func Build(specs []*spec.Spec, live map[string]Live, home string) []Card {
	cards := make([]Card, 0, len(specs))
	working := map[string]int{} // by the first instance's address
	for _, s := range WithSubs(specs, live) {
		first := config.FirstOf(s.Address())
		l := live[s.Address()]
		if atWork(l.State) {
			working[first]++
		}
		if first != s.Address() && !l.up() {
			continue // an instance that nothing needs now
		}
		c := Card{
			Address:          s.Address(),
			Parent:           parentOf(s),
			Name:             s.Name,
			Kind:             s.Kind,
			State:            state.Unknown,
			Harness:          s.Harness,
			Model:            ptr(s.Model),
			Lifecycle:        s.Lifecycle,
			Inbound:          s.Inbound,
			ApprovalRequired: s.Approval,
			RexSession:       s.RexSession(),
			Description:      ptr(strings.TrimSpace(s.Description)),
			Instances:        s.Instances,
		}
		if first != s.Address() {
			c.InstanceOf = first
		}
		if s.Sub != "" {
			c.Name = s.Sub
		}
		if s.Host != "" {
			c.Host = &s.Host
		}
		if s.Path != "" {
			c.Path = ptr(config.AbbrevPath(s.Path, home))
		}
		if l, ok := live[c.Address]; ok {
			c = c.WithLive(l)
		}
		cards = append(cards, c)
	}
	for i := range cards {
		if cards[i].Instances > 1 {
			cards[i].InstancesWorking = working[cards[i].Address]
		}
	}
	sort.SliceStable(cards, func(i, j int) bool {
		li, lj := cards[i].Host == nil, cards[j].Host == nil
		if li != lj {
			return li
		}
		// A subagent comes right after its agent.
		x, y := cards[i].Address, cards[j].Address
		return cmp.Or(cmp.Compare(config.MainOf(x), config.MainOf(y)), cmp.Compare(config.FirstOf(x), config.FirstOf(y))*subsLast(cards[i], cards[j]), config.Instance(x)-config.Instance(y)) < 0
	})
	return append(cards, workerCards(specs, live)...)
}

// atWork: it has something to do.
func atWork(s state.State) bool {
	return s == state.Working || s == state.Waiting || s == state.Blocked || s == state.Starting
}

// up says whether there's something to see of an instance: it runs, or a task
// it has can't be started.
func (l Live) up() bool {
	return l.State != "" && l.State != state.Stopped && l.State != state.Unknown || l.StartError != "" || l.Inbox != nil && l.Inbox.Total() > 0
}

// subsLast is -1 where the order of two addresses of one agent would have its
// subagent first (web/review@orb, web@orb), else 1.
func subsLast(a, b Card) int {
	if (a.Parent == "") != (b.Parent == "") && (a.Parent == "") != (a.Address < b.Address) {
		return -1
	}
	return 1
}

// WithSubs are specs with the subagents that other machines told of, in live:
// they're in the mesh.yaml there, not in this one.
func WithSubs(specs []*spec.Spec, live map[string]Live) []*spec.Spec {
	have := map[string]*spec.Spec{}
	for _, s := range specs {
		have[s.Address()] = s
	}
	out := slices.Clone(specs)
	for _, addr := range slices.Sorted(maps.Keys(live)) {
		a, err := config.ParseAddress(addr)
		if err != nil || a.Host == "" || a.Sub == "" || have[addr] != nil {
			continue
		}
		main := have[a.Main().String()]
		if main == nil {
			continue
		}
		out = append(out, main.Told(a.Sub))
	}
	return out
}

// parentOf is a subagent's main agent ("" for any other).
func parentOf(s *spec.Spec) string {
	if s.Sub == "" {
		return ""
	}
	return config.MainOf(s.Address())
}

// workerCards are the cards of the workers in live (project#task), after
// every other card so the mesh's lines keep their order. A worker shows
// its project's harness and model, and its workspace as its path.
func workerCards(specs []*spec.Spec, live map[string]Live) []Card {
	var out []Card
	for addr, l := range live {
		w := l.Worker
		if w == nil {
			continue
		}
		c := Card{Address: addr, Name: w.Project, Kind: spec.KindWorker, State: state.Unknown, Lifecycle: "ephemeral", RexSession: w.Project}
		for _, s := range specs {
			if s.Address() == w.Project {
				c.Harness, c.Model, c.Inbound, c.RexSession = s.Harness, ptr(s.Model), s.Inbound, s.RexSession()
			}
		}
		if as := live[w.Project].As; as != nil {
			c.Harness, c.Model = as.Harness, ptr(as.Model)
		}
		desc := "worker for task " + w.Task
		if w.From != "" {
			desc += " from " + w.From
		}
		if w.Note != "" {
			desc += " · " + w.Note
		}
		c.Description, c.Path = &desc, ptr(w.Path)
		out = append(out, c.WithLive(l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// AgentCard is what an agent sees of a peer through a2a_list_peers (§4.1):
// shaped like an A2A Agent Card, so it can be served over HTTP later.
type AgentCard struct {
	Name             string      `json:"name"`
	Address          string      `json:"address"`
	Host             string      `json:"host"`
	Description      string      `json:"description"`
	Harness          string      `json:"harness"`
	State            state.State `json:"state"`
	Accepts          string      `json:"accepts"` // the inbound policy
	ApprovalRequired bool        `json:"approval_required"`
	// SubagentOf is the agent it's a subagent of: it works in that one's
	// folder and sandbox, with a conversation of its own.
	SubagentOf string `json:"subagent_of,omitempty"`
	// Instances is how many tasks it works on at once, each in a conversation
	// of its own, and InstancesWorking how many of those are at work.
	Instances        int `json:"instances,omitempty"`
	InstancesWorking int `json:"instances_working,omitempty"`
}

// Agent returns the card's agent-facing subset.
func (c Card) Agent() AgentCard {
	desc := ""
	if c.Description != nil {
		desc = *c.Description
	}
	return AgentCard{
		Name: c.Name, Address: c.Address, Host: c.HostName(), Description: desc, Harness: c.Harness,
		State: c.State, Accepts: c.Inbound, ApprovalRequired: c.ApprovalRequired, SubagentOf: c.Parent,
		Instances: c.Instances, InstancesWorking: c.InstancesWorking,
	}
}

// RunsAs is an agent's harness and model ("" its harness's own default).
type RunsAs struct {
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
}

// WithLive returns the card with the daemon's live state applied.
func (c Card) WithLive(l Live) Card {
	if l.State != "" {
		c.State = l.State
	}
	c.Stale, c.Inbox, c.Task, c.Trace, c.UpdatedAt = l.Stale, l.Inbox, l.Task, l.Trace, l.UpdatedAt
	c.StateReason = ptr(string(l.StateReason))
	c.StartError, c.Allows, c.Awaits, c.Silent, c.Reserved = l.StartError, l.Allows, l.Awaits, l.Silent, l.Reserved
	c.Changes, c.NewVM, c.Held, c.OwnLogin, c.SignIn, c.LoginEnded, c.Update = l.Changes, l.NewVM, l.Held, l.OwnLogin, l.SignIn, l.LoginEnded, l.Update
	if l.As != nil {
		c.Harness, c.Model = l.As.Harness, ptr(l.As.Model)
	}
	if r := l.Remote; r != nil {
		if r.Description != "" {
			c.Description = ptr(r.Description)
		}
		if r.Harness != "" {
			c.Harness = r.Harness
		}
		if r.Model != "" {
			c.Model = ptr(r.Model)
		}
		if r.Lifecycle != "" {
			c.Lifecycle = r.Lifecycle
		}
		if r.Inbound != "" {
			c.Inbound = r.Inbound
		}
		if r.Path != "" {
			c.Path = ptr(r.Path)
		}
		if r.RexSession != "" {
			c.RexSession = r.RexSession
		}
		c.ApprovalRequired = r.ApprovalRequired
		if r.Instances > 1 && c.InstanceOf == "" {
			c.Instances = r.Instances
		}
	}
	return c
}

// Filter selects cards for `list --state/--host/--kind`. Zero values match
// everything.
type Filter struct {
	States []state.State
	Host   string // "local" or a host name
	Kind   spec.Kind
}

// Match reports whether c passes the filter.
func (f Filter) Match(c Card) bool {
	if len(f.States) > 0 && !containsState(f.States, c.State) {
		return false
	}
	if f.Host != "" && f.Host != c.HostName() {
		return false
	}
	if f.Kind != "" && f.Kind != c.Kind {
		return false
	}
	return true
}

// Apply returns the cards that match, in order.
func (f Filter) Apply(cards []Card) []Card {
	out := []Card{}
	for _, c := range cards {
		if f.Match(c) {
			out = append(out, c)
		}
	}
	return out
}

// Visible returns the cards of peers, those an agent may discover through
// a2a_list_peers (§4.1). The host user's `list` doesn't filter.
func Visible(peers []string, cards []Card) []Card {
	out := []Card{}
	for _, c := range cards {
		for _, p := range peers {
			if c.Address == p {
				out = append(out, c)
			}
		}
	}
	return out
}

func containsState(list []state.State, s state.State) bool {
	return slices.Contains(list, s)
}

func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
