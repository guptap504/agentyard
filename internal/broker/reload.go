package broker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Reloading mesh.yaml and the repos' specs while the daemon runs (§2
// lifecycle): new projects get agents, removed ones run on until stopped
// but get no new tasks, and a running agent whose spawn plan no longer
// matches its spec is stale until its next start.

// planPrint fingerprints what a spawn would run: the template, the
// instance labels (template and create args), the rendered harness
// config and the harness command line. What continues the last
// conversation (the adapter's Launch.Continue) is left out: it depends on
// whether a conversation exists, not on the spec.
func planPrint(p *spec.Plan) string {
	h := sha256.New()
	put := func(s string) { h.Write([]byte(s)); h.Write([]byte{0}) }
	put(p.Template.Hash)
	for _, k := range slices.Sorted(maps.Keys(p.Instance.Labels)) {
		put(k + "=" + p.Instance.Labels[k])
	}
	for _, f := range p.Render {
		put(f.Path)
		put(f.Content)
	}
	if p.Runs != nil {
		put(p.Runs.Content)
	}
	if p.ShellStart != "" { // not in the others' prints: they stay as they were
		put(p.ShellStart)
	}
	for _, a := range p.Launch.Fresh(p.Rex.NewWindow.Argv) {
		put(a)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// printOf is the fingerprint of s's spawn plan now ("" if it can't be
// planned).
func (b *Broker) printOf(s *spec.Spec) string { return b.wantOf(s).print }

// wanted is what a spec's spawn plan comes to: its fingerprint, and the
// two labels that decide whether its VM can be reused (vmLabels).
type wanted struct {
	print, template, create string
	plan                    *spec.Plan
}

func (b *Broker) wantOf(s *spec.Spec) wanted {
	if s == nil || !s.Local() {
		return wanted{}
	}
	p, err := spec.PlanSpawn(s, b.planEnv())
	if err != nil {
		return wanted{}
	}
	return wantedOf(p)
}

func wantedOf(p *spec.Plan) wanted {
	return wanted{planPrint(p), p.Instance.Labels[spec.LabelTemplate], p.Instance.Labels[spec.LabelCreate], p}
}

// specSummary is what a start's spec says that people care about when it
// changes. It is persisted with the agent, so a restart after a daemon
// restart still says what changed.
type specSummary struct {
	Harness     string   `json:"harness,omitempty"` // "" in one of an older agentyard: how it ran isn't known
	Script      string   `json:"script,omitempty"`  // spec.Spec.Script
	Version     string   `json:"version,omitempty"` // the harness's that ran, not set by summarize: a spec may only say "the newest"
	Isolation   string   `json:"isolation,omitempty"`
	Login       string   `json:"login,omitempty"`
	Model       string   `json:"model,omitempty"`
	Permissions string   `json:"permissions,omitempty"`
	Template    string   `json:"template,omitempty"`
	Egress      []string `json:"egress,omitempty"`
	MCP         []string `json:"mcp,omitempty"`
	CPUs        int      `json:"cpus,omitempty"`
	Memory      int      `json:"memory,omitempty"`
	Session     string   `json:"session,omitempty"`
	Instr       string   `json:"instructions,omitempty"` // a hash
	Start       string   `json:"shell_start,omitempty"`  // a hash
	Reads       []string `json:"reads,omitempty"`
	Mounts      []string `json:"mounts,omitempty"` // "at ← path", with " (writable)"
}

func summarize(s *spec.Spec) *specSummary {
	if s == nil {
		return nil
	}
	sum := &specSummary{
		Harness: s.Harness, Script: s.Script, Isolation: s.Isolation, Login: s.Auth.Mode,
		Model: s.Model, Permissions: string(s.Permissions.Mode), Template: s.TemplateHash(),
		Egress: slices.Clone(s.Egress), CPUs: s.Resources.CPUs, Memory: s.Resources.Memory,
		Session: s.Session, Reads: slices.Clone(s.Reads),
	}
	for _, m := range s.Mounts {
		d := m.At + " ← " + m.Path
		if m.Writable {
			d += " (writable)"
		}
		sum.Mounts = append(sum.Mounts, d)
	}
	for _, m := range s.MCP {
		sum.MCP = append(sum.MCP, m.Name)
	}
	hashed := func(text string) string {
		if text == "" {
			return ""
		}
		h := sha256.Sum256([]byte(text))
		return hex.EncodeToString(h[:6])
	}
	sum.Instr, sum.Start = hashed(s.Instructions), hashed(s.ShellStart)
	return sum
}

// changes says what differs from old to new, for people: "model haiku →
// sonnet", "egress +github.com".
func changes(old, new *specSummary) []string {
	if old == nil || new == nil {
		return nil
	}
	var out []string
	val := func(name, a, b string) {
		if a != b {
			out = append(out, fmt.Sprintf("%s %s → %s", name, orDefault(a), orDefault(b)))
		}
	}
	list := func(name string, a, b []string) {
		var d []string
		for _, x := range b {
			if !slices.Contains(a, x) {
				d = append(d, "+"+x)
			}
		}
		for _, x := range a {
			if !slices.Contains(b, x) {
				d = append(d, "-"+x)
			}
		}
		if len(d) > 0 {
			out = append(out, name+" "+strings.Join(d, " "))
		}
	}
	num := func(name string, a, b int) {
		if a != b {
			val(name, fmt.Sprint(a), fmt.Sprint(b))
		}
	}
	if old.Harness != "" {
		val("harness", old.Harness, new.Harness)
		if old.Harness == new.Harness && old.Version != "" && new.Version != "" {
			val("version", old.Version, new.Version)
		}
		val("isolation", old.Isolation, new.Isolation)
		val("login", old.Login, new.Login)
	}
	val("model", old.Model, new.Model)
	val("permissions", old.Permissions, new.Permissions)
	val("template", old.Template, new.Template)
	list("egress", old.Egress, new.Egress)
	list("mcp", old.MCP, new.MCP)
	list("reads", old.Reads, new.Reads)
	list("folders", old.Mounts, new.Mounts)
	num("cpus", old.CPUs, new.CPUs)
	num("memory", old.Memory, new.Memory)
	val("session", old.Session, new.Session)
	if old.Instr != new.Instr {
		out = append(out, "instructions changed")
	}
	if old.Start != new.Start {
		out = append(out, "start commands changed")
	}
	return out
}

func orDefault(s string) string {
	if s == "" || s == "0" {
		return "(default)"
	}
	return s
}

// MeshChange is what a SetMesh did.
type MeshChange struct {
	Added   []string // new agents (stopped until something starts them)
	Removed []string // agents whose project left the mesh
	Stale   []string // running agents whose spec changed: restart applies it
	Errors  []string // agents whose spec doesn't resolve now (the last good one is kept)
}

// Empty reports whether nothing changed.
func (c MeshChange) Empty() bool {
	return len(c.Added)+len(c.Removed)+len(c.Stale)+len(c.Errors) == 0
}

// Refresh re-resolves every agent's spec on the current mesh, to notice
// edits to the repos' .agentyard.yaml files (stale agents, the policy that
// applies now). It is SetMesh with the same mesh.
func (b *Broker) Refresh() MeshChange { return b.SetMesh(b.mesh()) }

// reload takes up what Admin just changed in mesh.yaml.
func (b *Broker) reload() {
	if b.cfg.Reload != nil {
		b.cfg.Reload()
	}
}

// SetMesh replaces the mesh (a reloaded mesh.yaml). Agents of new projects
// are added, stopped. A removed project's agent keeps running until it's
// stopped, but gets no new tasks: its undelivered ones fail, and once
// stopped it is forgotten. A spec that no longer resolves keeps the last
// good one (the next start reports the error). Nothing is started,
// stopped or restarted (§2: agentyard never does that on its own).
func (b *Broker) SetMesh(m *config.Mesh) MeshChange {
	type resolved struct {
		addr string
		s    *spec.Spec
		err  error
	}
	var all []resolved
	oks := map[string]*repoOK{}
	b.mu.Lock()
	for addr, a := range b.agents {
		oks[addr] = a.okRepo
		if a.okRepo != nil || a.deniedRepo != nil || a.spawned != nil {
			delete(b.preOK, addr) // answered since, or it ran on what it found
		}
	}
	pre := maps.Clone(b.preOK)
	b.mu.Unlock()
	// hold is the spec a start would run: of the repo's, what's approved.
	hold := func(addr string, s *spec.Spec, err error) (*spec.Spec, error) {
		if err != nil {
			return nil, err
		}
		hs, err := b.holdTo(m, s, oks[addr])
		if asks := pre[addr]; err == nil && asks != nil && oks[addr] == nil && hs.Hold != nil && covers(asks, spec.AskIDs(hs.Hold.Changes)) {
			// Approved with an orchestrator's adding it.
			oks[addr] = &repoOK{Layer: hs.Hold.Yes, Dir: s.Path}
			hs, err = b.holdTo(m, s, oks[addr])
		}
		return hs, err
	}
	// add takes an agent and its subagents, whose specs are part of its own.
	add := func(addr string, s *spec.Spec, err error) {
		all = append(all, resolved{addr, s, err})
		if config.HostOf(addr) != "" {
			return
		}
		for _, c := range m.SubagentsOf(addr) {
			for _, name := range c.Names() {
				x := resolved{addr: addr + "/" + name, err: err}
				if s != nil {
					x.s = s.Subagent(name)
				}
				all = append(all, x)
			}
		}
	}
	for _, p := range m.Projects {
		s, err := spec.ResolveAnyway(m, p.Address().String())
		if err == nil && s.RepoErr != "" {
			err = errors.New(s.RepoErr)
		} else {
			s, err = hold(p.Address().String(), s, err)
		}
		add(p.Address().String(), s, err)
	}
	for _, o := range m.Folderless {
		s, err := spec.Resolve(m, o.Name)
		add(o.Name, s, err)
	}
	prints := map[string]wanted{}
	for _, r := range all {
		if r.err == nil && r.s.Local() {
			prints[r.addr] = b.wantOf(r.s)
		}
	}

	var ch MeshChange
	var relogins []func()
	b.mu.Lock()
	old := b.cur.Load()
	b.cur.Store(m)
	var specs []*spec.Spec
	seen := map[string]bool{}
	now := b.clk.Now()
	for _, r := range all {
		seen[r.addr] = true
		a := b.agents[r.addr]
		if r.err != nil {
			if b.specErrs[r.addr] != r.err.Error() && config.SubOf(r.addr) == "" { // say it once
				ch.Errors = append(ch.Errors, r.addr+": "+r.err.Error())
			}
			b.specErrs[r.addr] = r.err.Error()
			if a == nil && r.s != nil && r.s.Local() {
				// Known all the same, so that starting it says what's wrong.
				a = &agent{addr: r.addr, spec: r.s, m: state.New(), tabs: map[string]string{}}
				a.m.Apply(state.ChildExited{At: now})
				b.agents[r.addr] = a
				ch.Added = append(ch.Added, r.addr)
				b.audit(audit.Entry{Kind: "agent_added", Agent: r.addr})
			}
			if a != nil {
				a.specErr = r.err.Error()
				specs = append(specs, a.policy())
			}
			continue
		}
		delete(b.specErrs, r.addr)
		specs = append(specs, r.s)
		if !r.s.Local() {
			continue
		}
		if a == nil {
			a = &agent{addr: r.addr, spec: r.s, m: state.New(), tabs: map[string]string{}}
			a.m.Apply(state.ChildExited{At: now}) // new: nothing runs it yet
			a.okRepo = oks[r.addr]
			delete(b.preOK, r.addr)
			b.agents[r.addr] = a
			ch.Added = append(ch.Added, r.addr)
			b.audit(audit.Entry{Kind: "agent_added", Agent: r.addr})
		}
		if ok := oks[r.addr]; a.okRepo == nil && ok != nil { // its file was broken as it was added
			a.okRepo = ok
			delete(b.preOK, r.addr)
		}
		wasStale, _ := a.stale()
		a.setWant(r.s, prints[r.addr])
		a.specErr = ""
		if a.removed {
			a.removed = false
			b.audit(audit.Entry{Kind: "agent_readded", Agent: r.addr})
		}
		if b.stoppedNow(a, now) {
			a.spec = r.s // what the next start runs; nothing runs the old one
		}
		if stale, known := a.stale(); known && stale && !wasStale && !b.stoppedNow(a, now) {
			ch.Stale = append(ch.Stale, r.addr)
		}
		if f := b.reloginLocked(a); f != nil {
			relogins = append(relogins, f)
		}
	}
	b.specs = specs
	for addr := range b.specErrs {
		if !seen[addr] {
			delete(b.specErrs, addr)
		}
	}
	for _, a := range b.agentList() {
		if seen[a.addr] || a.removed || a.worker != nil { // workers aren't in mesh.yaml
			continue
		}
		a.removed = true
		ch.Removed = append(ch.Removed, a.addr)
		b.audit(audit.Entry{Kind: "agent_removed", Agent: a.addr})
		b.giveBack(a)
		// No new tasks: the ones it hasn't started on fail back.
		for _, t := range b.sortedTasks() {
			if t.To == a.addr && t.open() && t.Status != wire.TaskWorking {
				b.failTask(t, a.addr+" was removed from mesh.yaml")
			}
		}
	}
	news := func(addrs []string) []string { // of agents as you wrote them, not of each instance
		return slices.DeleteFunc(slices.Clone(addrs), func(addr string) bool { return config.FirstOf(addr) != addr })
	}
	for _, addr := range news(ch.Added) {
		b.note(addr, progress.OpState, progress.StepState, "added: it's in mesh.yaml now; stopped until a task, agentyard up or open starts it", map[string]any{"change": "added"})
	}
	for _, addr := range ch.Removed {
		msg := "removed from mesh.yaml: it takes no new tasks"
		if a := b.agents[addr]; a != nil && !b.stoppedNow(a, now) {
			msg += ", and runs until you stop it (agentyard stop " + addr + ")"
		}
		b.note(addr, progress.OpState, progress.StepState, msg, map[string]any{"change": "removed"})
	}
	for _, addr := range ch.Stale {
		msg, a := "stale (spec changed): it runs the spec it started with; agentyard restart "+addr+" applies the new one", b.agents[addr]
		if v := a.update(); v != "" && len(a.changes()) == 1 {
			msg = "there's a newer " + adapterOf(a.want).Info().Label + ": it runs " + a.spawned.Version + "; agentyard restart " + addr + " starts it with " + v
		} else if ls := loginWords(a.loginChanges()); len(ls) > 0 && len(ls) == len(a.changes()) {
			msg = "the logins on this computer changed (" + strings.Join(ls, ", ") + "), and what it runs in was made for those before; agentyard restart " + addr + " starts it with them"
		}
		b.note(addr, progress.OpState, progress.StepState, msg, map[string]any{"change": "stale"})
	}
	if old != m { // after the adds and removals it follows from
		b.auditMeshChange(old, m)
	}
	b.pruneLocked()
	b.persistLocked()
	var cancel []string // removed while they start: they aren't started again
	for _, addr := range ch.Removed {
		if a := b.agents[addr]; a != nil && a.spawnCancel != nil {
			cancel = append(cancel, addr)
		}
	}
	var socks [][2]string
	for _, addr := range ch.Added {
		if a := b.agents[addr]; a != nil {
			socks = append(socks, [2]string{addr, a.spec.Name})
		}
	}
	b.mu.Unlock()
	for _, f := range relogins {
		go f()
	}
	for _, addr := range cancel {
		_ = b.stopIf(addr, "removed", func(a *agent) bool { return a.removed && a.spawnCancel != nil })
	}
	for _, s := range socks {
		if err := b.listenAgent(s[0], s[1], true); err != nil {
			b.mu.Lock()
			b.audit(audit.Entry{Kind: "listen_failed", Agent: s[0], Detail: map[string]any{"error": err.Error()}})
			b.mu.Unlock()
			ch.Errors = append(ch.Errors, err.Error())
		}
	}
	b.publish()
	return ch
}

// stoppedNow reports whether nothing runs the agent. Callers hold mu.
func (b *Broker) stoppedNow(a *agent, now time.Time) bool {
	return !a.spawning && a.block.ID == "" && a.m.State(now) == state.Stopped
}

// pruneLocked forgets removed agents once they've stopped. Callers hold mu.
func (b *Broker) pruneLocked() {
	now := b.clk.Now()
	for addr, a := range b.agents {
		if !a.removed || a.closeAll || !b.stoppedNow(a, now) {
			continue
		}
		for _, t := range b.sortedTasks() {
			if t.To == addr && t.open() {
				b.failTask(t, addr+" was removed from mesh.yaml")
			}
		}
		for _, f := range []func(){a.stopWatch, a.stopVMWatch, a.stopOtherWatch} {
			if f != nil {
				go f() // its session may be there still, with a worker's window in it
			}
		}
		delete(b.agents, addr)
		b.forgetLocked(addr) // nothing of it comes back with a re-add: not its tabs either
		if err := b.connectors.Forget(addr); err != nil {
			b.audit(audit.Entry{Kind: "connectors_kept", Agent: addr, Detail: map[string]any{"error": err.Error()}})
		}
		for _, k := range []string{addr, addr + sshListener} {
			if l := b.listeners[k]; l != nil {
				l.Close() // nothing runs it any more; a re-add opens a new one
				delete(b.listeners, k)
			}
		}
		b.audit(audit.Entry{Kind: "agent_forgotten", Agent: addr})
	}
}

// SpecErrors are the agents whose spec doesn't resolve now (a broken
// .agentyard.yaml), with why. They run on the last good spec.
func (b *Broker) SpecErrors() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.specErrs)
}

// Spec is the agent's current spec (as mesh.yaml and its repo say now)
// and whether its project was removed from the mesh. nil: no such agent.
func (b *Broker) Spec(addr string) (s *spec.Spec, removed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return nil, false
	}
	return a.policy(), a.removed
}

// Has reports whether the broker runs addr: an agent in the mesh, or a
// removed one that hasn't stopped yet.
func (b *Broker) Has(addr string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.agents[addr] != nil
}

// Agents lists the agents the broker runs, sorted, removed ones included
// until they stop.
func (b *Broker) Agents() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, a := range b.agentList() {
		out = append(out, a.addr)
	}
	return out
}
