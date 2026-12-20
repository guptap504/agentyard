package broker

import (
	"fmt"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// auditMeshChange records what a mesh.yaml reload changed besides agents
// coming and going: links made or taken back, and each agent's settings.
// Whatever made the change (the app, the CLI, an editor, an orchestrator),
// it shows in the audit log and Activity. Callers hold mu.
func (b *Broker) auditMeshChange(old, m *config.Mesh) {
	if old == nil {
		return // the first load: nothing changed
	}
	names := func(m *config.Mesh) []string {
		var out []string
		for _, p := range m.Projects {
			out = append(out, p.Address().String())
		}
		for _, o := range m.Orchestrators {
			out = append(out, o.Name)
		}
		return out
	}
	all, before := names(m), names(old)
	for _, n := range before {
		if !slices.Contains(all, n) {
			all = append(all, n)
		}
	}
	for _, a := range all {
		was, now := old.PeersOf(a), m.PeersOf(a)
		isNew := !slices.Contains(before, a) // its "added" note says it all
		for _, p := range now {
			if !slices.Contains(was, p) {
				b.audit(audit.Entry{Kind: "peer_added", Agent: a, Detail: map[string]any{"peer": p}})
				if !isNew {
					b.note(a, progress.OpState, progress.StepState, "may now send tasks to "+p, map[string]any{"change": "peer_added", "peer": p})
				}
			}
		}
		for _, p := range was {
			if !slices.Contains(now, p) && slices.Contains(all, p) {
				b.audit(audit.Entry{Kind: "peer_removed", Agent: a, Detail: map[string]any{"peer": p}})
				b.note(a, progress.OpState, progress.StepState, "may no longer send tasks to "+p, map[string]any{"change": "peer_removed", "peer": p})
			}
		}
	}
	for _, a := range all {
		before, err1 := spec.Resolve(old, a)
		after, err2 := spec.Resolve(m, a)
		if err1 != nil || err2 != nil {
			continue // added, removed or broken: said elsewhere
		}
		if ch := settingsChanges(before, after); len(ch) > 0 {
			b.audit(audit.Entry{Kind: "settings_changed", Agent: a, Detail: map[string]any{"changes": ch}})
			b.note(a, progress.OpState, progress.StepState, "settings changed: "+strings.Join(ch, "; "), map[string]any{"change": "settings", "changes": ch})
		}
	}
}

// settingsChanges is changes() worded for the log, plus the policy keys
// it leaves out (they don't need a restart).
func settingsChanges(old, new *spec.Spec) []string {
	var out []string
	for _, c := range changes(summarize(old), summarize(new)) {
		if strings.HasPrefix(c, "template ") {
			c = "its template (toolchains, image or setup)"
		}
		out = append(out, c)
	}
	val := func(name, a, b string) {
		if a != b {
			out = append(out, fmt.Sprintf("%s %s → %s", name, orDefault(a), orDefault(b)))
		}
	}
	val("lifecycle", old.Lifecycle, new.Lifecycle)
	val("inbound", old.Inbound, new.Inbound)
	val("isolation", old.Isolation, new.Isolation)
	val("harness", old.Harness, new.Harness)
	if old.Approval != new.Approval {
		val("approval_required", fmt.Sprint(old.Approval), fmt.Sprint(new.Approval))
	}
	return out
}
