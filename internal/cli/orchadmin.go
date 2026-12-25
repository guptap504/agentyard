package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// orchAdmin makes the changes an orchestrator asks for (broker.Admin)
// with the app's own backend, from inside the daemon: so an orchestrator
// does exactly what the app's buttons do, and the broker has already
// decided it may.
type orchAdmin struct{ b *uiBackend }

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

func (o orchAdmin) AddProject(ctx context.Context, p wire.AddProjectParams) (string, error) {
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

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (o orchAdmin) RemoveProject(ctx context.Context, agent string, purge bool) error {
	if !purge {
		return o.b.Remove(ctx, agent)
	}
	env := o.b.env
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	p := m.Project(agent)
	if p == nil || p.Host != "" {
		return fmt.Errorf("only this machine's own projects can be purged from here: %s isn't one", agent)
	}
	hash := ""
	if s, err := spec.Resolve(m, agent); err == nil {
		hash = s.TemplateHash()
	}
	if err := env.stopForRemove(ctx, agent); err != nil {
		return err
	}
	if _, err := config.RemoveProject(config.MeshFile(env.dir()), env.UserHome, agent); err != nil {
		return err
	}
	env.stopRemoved(ctx, agent)
	_, err = env.removeLeftovers(ctx, agent, hash, true)
	return err
}

// settingKey is a Settings field as an orchestrator names it, and
// whether it may change it. Logins (auth, api_key) are the user's, and
// so are the folders of theirs an agent gets (mounts).
type settingKey struct {
	field    string
	writable bool
}

var settingKeys = map[string]settingKey{
	"description": {"Description", true}, "harness": {"Harness", true}, "model": {"Model", true},
	"lifecycle": {"Lifecycle", true}, "inbound": {"Inbound", true}, "idle_timeout": {"IdleTimeout", true},
	"approval_required": {"Approval", true}, "cpus": {"CPUs", true}, "memory": {"Memory", true},
	"egress": {"Egress", true}, "init": {"Init", true}, "reads": {"Reads", true}, "ports": {"Ports", true},
	"instructions": {"Instructions", true}, "permissions": {"Permissions", true}, "allow": {"Allow", true},
	"mcp": {"MCP", true}, "isolation": {"Isolation", true}, "python": {"Python", true}, "toolchains": {"Toolchains", true},
	"auth": {"Auth", false}, "layers": {"Layers", false}, "host": {"Host", false}, "mounts": {"Mounts", false},
	"ssh_keys": {"SSHKeys", false}, "ssh_hosts": {"SSHHosts", false},
}

func settingNames(writable bool) []string {
	var out []string
	for k, v := range settingKeys {
		if v.writable == writable {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (o orchAdmin) Settings(ctx context.Context, agent string) (json.RawMessage, error) {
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
	out["read_only"] = settingNames(false)
	return json.Marshal(out)
}

func (o orchAdmin) SetSettings(ctx context.Context, agent string, changes map[string]json.RawMessage) error {
	s, err := o.b.Settings(agent)
	if err != nil {
		return err
	}
	if s.Remote {
		return fmt.Errorf("%s's machine (%s) can't be reached to change its settings", agent, s.Host)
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
			bad = append(bad, fmt.Sprintf("%s isn't a setting (they are: %s)", k, strings.Join(settingNames(true), ", ")))
			continue
		case !key.writable:
			bad = append(bad, k+" is the user's to change")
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
