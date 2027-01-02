package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// orchAdmin makes the changes an orchestrator asks for (broker.Admin)
// with the app's own backend, from inside the daemon: so an orchestrator
// does exactly what the app's buttons do, and the broker has already
// decided it may.
type orchAdmin struct {
	b *uiBackend
	// user: it's for a program that acts as the user (agentyard mcp), who
	// may change more.
	user bool
}

func newOrchAdmin(env Env) broker.Admin {
	env.StartDaemon = nil // it runs in the daemon: never start another
	return orchAdmin{b: newUIBackend(env)}
}

func (o orchAdmin) Start(ctx context.Context, agent string) (string, error) {
	res, err := o.b.Start(ctx, []string{agent})
	if err != nil {
		return "", err
	}
	for _, v := range res {
		return v, nil
	}
	return "starting", nil
}

func (o orchAdmin) Stop(ctx context.Context, agent string) error    { return o.b.Stop(ctx, agent) }
func (o orchAdmin) Restart(ctx context.Context, agent string) error { return o.b.Restart(ctx, agent) }

func (o orchAdmin) AddAgent(ctx context.Context, p wire.AddAgentParams) (string, error) {
	if err := p.Check(); err != nil {
		return "", err
	}
	if p.Kind != wire.AddProject {
		return p.Name, o.b.AddOrchestrator(ctx, ui.OrchestratorRequest{Scratch: p.Kind == wire.AddScratch, Name: p.Name, Description: p.Description,
			Coordinates: p.Coordinates, Harness: p.Harness, Model: p.Model, Isolation: p.Isolation})
	}
	req := ui.AddRequest{Host: p.Host, Path: p.Path, Name: p.Name, Harness: p.Harness, Model: p.Model, Isolation: p.Isolation, Detect: true}
	if len(p.Toolchains) > 0 {
		req.Toolchains = p.Toolchains
	}
	plan, err := o.b.PlanAdd(ctx, req)
	if err != nil {
		return "", err
	}
	if err := o.b.Add(ctx, plan); err != nil {
		return "", err
	}
	addr := plan.Name
	if p.Host != "" {
		addr += "@" + p.Host
	}
	if p.Description != "" {
		if err := o.SetSettings(ctx, addr, map[string]json.RawMessage{"description": mustJSON(p.Description)}); err != nil {
			return addr, fmt.Errorf("added %s, but its description wasn't saved: %w", addr, err)
		}
	}
	return addr, nil
}

func (o orchAdmin) AddSubagent(ctx context.Context, p wire.AddSubagentParams) (string, error) {
	addr := config.SubAddress(p.Agent, p.Name)
	return addr, o.b.SaveSubagent(addr, config.SubagentFields{Harness: p.Harness, Model: p.Model, Description: p.Description, Instructions: p.Instructions, Session: p.Session, Instances: p.Instances}, true)
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (o orchAdmin) RemoveAgent(ctx context.Context, agent string, purge bool) error {
	if purge {
		m, err := o.b.env.loadMesh()
		if err != nil {
			return err
		}
		if a, err := config.ParseAddress(agent); err == nil && m.Subagent(a) == nil && m.Project(agent) == nil && m.WithoutFolder(agent) == nil {
			return fmt.Errorf("only this machine's own agents can be purged from here: %s isn't one", agent)
		}
	}
	return o.b.Remove(ctx, agent, purge)
}

func (o orchAdmin) Terminals(ctx context.Context, agent string) (wire.Terminals, error) {
	r, err := o.b.Removal(ctx, agent)
	return r.Terminals, err
}

// settingKey is a Settings field as the tools name it, and who may change
// it with them: an orchestrator too (what widens an agent waits for the
// user's yes), only a program that acts as the user, or none. Logins
// (auth) are chosen in the app.
type settingKey struct {
	field string
	by    settingBy
}

type settingBy int

const (
	byNone settingBy = iota
	byUser
	byAgents
)

var settingKeys = map[string]settingKey{
	"description": {"Description", byAgents}, "harness": {"Harness", byAgents}, "model": {"Model", byAgents},
	"lifecycle": {"Lifecycle", byAgents}, "inbound": {"Inbound", byAgents}, "idle_timeout": {"IdleTimeout", byAgents},
	"subagent_idle_timeout": {"SubagentIdle", byAgents}, "max_running_subagents": {"SubagentsUp", byAgents},
	"approval_required": {"Approval", byAgents}, "cpus": {"CPUs", byAgents}, "memory": {"Memory", byAgents},
	"egress": {"Egress", byAgents}, "init": {"Init", byAgents}, "reads": {"Reads", byAgents}, "ports": {"Ports", byAgents},
	"instructions": {"Instructions", byAgents}, "permissions": {"Permissions", byAgents}, "allow": {"Allow", byAgents},
	"mcp": {"MCP", byAgents}, "isolation": {"Isolation", byAgents}, "python": {"Python", byAgents}, "toolchains": {"Toolchains", byAgents},
	"check": {"Check", byAgents}, "shell_start": {"ShellStart", byAgents},
	"mounts": {"Mounts", byUser}, "ssh_keys": {"SSHKeys", byUser}, "ssh_hosts": {"SSHHosts", byUser}, "coordinates": {"Coordinates", byUser},
	"auth": {"Auth", byNone}, "layers": {"Layers", byNone}, "host": {"Host", byNone}, "scratch": {"Scratch", byNone}, "warnings": {"Warnings", byNone},
}

// may says whether these tools change k.
func (o orchAdmin) may(k settingKey) bool { return k.by == byAgents || k.by == byUser && o.user }

func (o orchAdmin) settingNames(writable bool) []string {
	var out []string
	for k, v := range settingKeys {
		if o.may(v) == writable {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (o orchAdmin) Settings(ctx context.Context, agent string) (json.RawMessage, error) {
	if config.SubOf(agent) != "" {
		agent = config.FirstOf(agent)
		f, err := o.b.Subagent(agent)
		if err != nil {
			return nil, err
		}
		out := map[string]any{}
		_ = json.Unmarshal(mustJSON(f), &out)
		out["read_only"] = []string{"name"}
		out["note"] = "The rest is as its main agent, " + config.MainOf(agent) + ", has it."
		return json.Marshal(out)
	}
	s, err := o.b.Settings(agent)
	if err != nil {
		return nil, err
	}
	if s.Remote {
		return nil, fmt.Errorf("%s's machine (%s) can't be reached to read its settings", agent, s.Host)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var byField map[string]json.RawMessage
	if err := json.Unmarshal(raw, &byField); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range settingKeys {
		if k == "approval_required" {
			out[k] = map[string]any{"true": true, "false": false}[s.Approval] // null: the default
			continue
		}
		out[k] = byField[v.field]
	}
	out["read_only"] = o.settingNames(false)
	return json.Marshal(out)
}

func (o orchAdmin) SetSettings(ctx context.Context, agent string, changes map[string]json.RawMessage) error {
	if config.SubOf(agent) != "" {
		agent = config.FirstOf(agent)
		f, err := o.b.Subagent(agent)
		if err != nil {
			return err
		}
		if v, ok := changes["instances"]; ok { // a number, or as a text as the other settings are
			changes = maps.Clone(changes)
			if t := strings.Trim(string(v), `"`); t == "" || t == "null" {
				changes["instances"] = mustJSON(1)
			} else {
				changes["instances"] = json.RawMessage(t)
			}
		}
		if _, ok := changes["name"]; ok {
			return errors.New("a subagent's name stays: add another, and remove this one")
		}
		d := json.NewDecoder(bytes.NewReader(mustJSON(changes)))
		d.DisallowUnknownFields()
		if err := d.Decode(&f); err != nil {
			return fmt.Errorf("a subagent has description, harness, model, instructions and session, all texts, and instances, a number; the rest is as %s has it (%v)", config.MainOf(agent), err)
		}
		return o.b.SaveSubagent(agent, f, false)
	}
	s, err := o.b.Settings(agent)
	if err != nil {
		return err
	}
	if s.Remote {
		return fmt.Errorf("%s's machine (%s) can't be reached to change its settings", agent, s.Host)
	}
	if s.Coordinates != nil && !o.user {
		return fmt.Errorf("%s is an orchestrator: only the user changes its settings, in the app or mesh.yaml", agent)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	var byField map[string]json.RawMessage
	if err := json.Unmarshal(raw, &byField); err != nil {
		return err
	}
	var bad []string
	for k, v := range changes {
		key, ok := settingKeys[k]
		switch {
		case !ok:
			bad = append(bad, fmt.Sprintf("%s isn't a setting (they are: %s)", k, strings.Join(o.settingNames(true), ", ")))
			continue
		case !o.may(key):
			bad = append(bad, k+" is the user's to change, in the app")
			continue
		}
		if k == "approval_required" {
			var on *bool
			if err := json.Unmarshal(v, &on); err != nil {
				bad = append(bad, "approval_required is true, false or null")
				continue
			}
			v = mustJSON("")
			if on != nil {
				v = mustJSON(fmt.Sprint(*on))
			}
		}
		if n := json.Number(""); json.Unmarshal(v, &n) == nil && n != "" && v[0] != '"' {
			v = mustJSON(n.String()) // cpus, memory and the like are texts here
		}
		if k == "coordinates" {
			if s.Coordinates == nil && !s.Scratch {
				bad = append(bad, "coordinates is for an orchestrator, or for a scratch agent that's to be one")
				continue
			}
			byField["Scratch"] = mustJSON(string(v) == "null") // null makes it a scratch agent
		}
		byField[key.field] = v
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return errors.New(strings.Join(bad, "; "))
	}
	merged, err := json.Marshal(byField)
	if err != nil {
		return err
	}
	var next ui.Settings
	if err := json.Unmarshal(merged, &next); err != nil {
		return fmt.Errorf("a value has the wrong type: %v", err)
	}
	next.Was = &s // only what it asked for
	return o.b.SaveSettings(agent, next)
}

// machineInfo is agentyard_machine's answer.
type machineInfo struct {
	Host             string           `json:"host,omitempty"`
	Platform         string           `json:"platform"`
	DefaultIsolation string           `json:"default_isolation"`
	Isolations       []machineSandbox `json:"isolations"`
	DefaultHarness   string           `json:"default_harness"`
	Harnesses        []machineHarness `json:"harnesses"`
	Programs         []machineProgram `json:"programs"`
	Models           []machineModel   `json:"models,omitempty"`
}

// machineProgram is a coding agent or tool: Program is its name for
// agentyard_set_version, and State says how it is in a line.
type machineProgram struct {
	Program   string   `json:"program"`
	Label     string   `json:"label"`
	Version   string   `json:"version,omitempty"`
	State     string   `json:"state"`
	Newest    string   `json:"newest,omitempty"`
	Kept      bool     `json:"kept,omitempty"` // the user stays at Version
	Choices   []string `json:"choices,omitempty"`
	Removable bool     `json:"removable,omitempty"`
}

type machineSandbox struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
	Why       string `json:"why,omitempty"`
	Warning   string `json:"warning,omitempty"`
}

type machineHarness struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Available  bool     `json:"available"`
	Why        string   `json:"why,omitempty"`
	Isolations []string `json:"isolations,omitempty"`
	// Login: it has a login there that agents reuse, or this computer's is
	// lent to it. Null: not known.
	Login *bool `json:"login"`
}

type machineModel struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Detail string `json:"detail,omitempty"`
}

func (o orchAdmin) Machine(ctx context.Context, p wire.MachineParams) (any, error) {
	m, err := o.b.Machine(ctx, p.Host)
	if err != nil {
		return nil, err
	}
	out := machineInfo{Host: p.Host, Platform: m.Platform, DefaultIsolation: m.Default, DefaultHarness: m.DefaultHarness, Programs: []machineProgram{}}
	for _, v := range append(slices.Clone(m.Versions), m.Available...) {
		out.Programs = append(out.Programs, machineProgram{Program: v.Harness, Label: v.Label, Version: v.Version, State: v.Text(), Newest: v.Newest, Kept: v.Kept, Choices: v.Choices, Removable: v.Removable})
	}
	for _, s := range m.Sandboxes {
		out.Isolations = append(out.Isolations, machineSandbox{ID: s.ID, Label: s.Label, Available: s.Available, Why: s.Why, Warning: s.Warning})
	}
	for _, h := range m.Harnesses {
		mh := machineHarness{ID: h.ID, Label: h.Label, Available: h.Available, Why: h.Why, Isolations: m.Runs[h.ID]}
		for _, l := range m.Logins {
			if has := l.Here || l.Forwarding; l.Harness == h.ID && (l.Known || has) {
				mh.Login = &has
			}
		}
		out.Harnesses = append(out.Harnesses, mh)
	}
	if p.Models != "" {
		ms, err := o.b.Models(ctx, p.Host, p.Models)
		if err != nil {
			return nil, fmt.Errorf("its models: %w", err)
		}
		for _, c := range ms {
			out.Models = append(out.Models, machineModel{ID: c.ID, Label: c.Label, Detail: c.Detail})
		}
	}
	return out, nil
}

func (o orchAdmin) SetVersion(ctx context.Context, p wire.VersionParams) error {
	if err := p.Check(); err != nil {
		return err
	}
	_, agent := harness.Get(p.Program)
	m, err := o.b.Machine(ctx, p.Host)
	if err != nil {
		return err
	}
	// That machine may have one of its own.
	agent = agent || slices.ContainsFunc(m.Harnesses, func(h ui.Choice) bool { return h.ID == p.Program })
	switch {
	case agent && p.Remove:
		return errors.New("the user adds and removes coding agents, in the app on the machine's page")
	case agent:
		return o.b.UseVersion(ctx, p.Host, p.Program, p.Version)
	case p.Remove:
		return o.b.RemoveVersion(ctx, p.Host, p.Program)
	}
	named := func(s versions.Status) bool { return s.Harness == p.Program }
	switch {
	case slices.ContainsFunc(m.Versions, named): // its agents have it
		return o.b.UseVersion(ctx, p.Host, p.Program, p.Version)
	case slices.ContainsFunc(m.Available, named):
		return o.b.InstallVersion(ctx, p.Host, p.Program, p.Version)
	}
	var names []string
	for _, s := range append(slices.Clone(m.Versions), m.Available...) {
		names = append(names, s.Harness)
	}
	return fmt.Errorf("%s isn't one of its programs: %s", p.Program, cmp.Or(strings.Join(names, ", "), "none are known, since the daemon there can't be asked"))
}

func (o orchAdmin) Link(from, to string, oneWay bool) error   { return o.b.Peer(from, to, oneWay) }
func (o orchAdmin) Unlink(from, to string, oneWay bool) error { return o.b.Unpeer(from, to, oneWay) }

// tabber is a daemon that serves the tab tools (control.Tabber).
type tabber interface {
	Tabs(ctx context.Context, p control.TabsParams, out any) error
}

// tabs runs a tab action through the daemon, which asks the agent's host
// for one on another machine.
func (o orchAdmin) tabs(ctx context.Context, action string, p wire.TabParams, out any) error {
	src, err := o.b.src(ctx)
	if err != nil {
		return err
	}
	t, ok := src.(tabber)
	if !ok {
		return errors.New("this daemon can't reach tabs: restart it (agentyard down, then agentyard up)")
	}
	err = t.Tabs(ctx, control.TabsParams{Action: action, TabParams: p}, out)
	if err != nil && strings.Contains(err.Error(), "unknown method tabs") {
		return errors.New("the daemon is older than this agentyard: restart it (agentyard down, then agentyard up)")
	}
	return err
}

func (o orchAdmin) ReadTab(ctx context.Context, p wire.TabParams) (wire.TabsResult, error) {
	var r wire.TabsResult
	return r, o.tabs(ctx, control.TabRead, p, &r)
}

func (o orchAdmin) OpenTab(ctx context.Context, p wire.TabParams) (wire.Tab, error) {
	var t wire.Tab
	return t, o.tabs(ctx, control.TabOpen, p, &t)
}

func (o orchAdmin) CloseTab(ctx context.Context, p wire.TabParams) (wire.Tab, error) {
	var t wire.Tab
	return t, o.tabs(ctx, control.TabClose, p, &t)
}
