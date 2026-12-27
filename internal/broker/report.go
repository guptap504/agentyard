package broker

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// Progress (internal/progress): what each spawn step decided and why, for
// `agentyard up`/`open`/`restart`/`events` and the daemon log.

func (b *Broker) sink() progress.Sink {
	if b.cfg.Progress == nil {
		return progress.Discard
	}
	return b.cfg.Progress
}

// reporter is the agent's reporter for its next spawn: the one Up or
// Restart made, or a new one for op. Callers hold mu.
func (b *Broker) reporter(a *agent, op progress.Op) *progress.Reporter {
	if a.rep != nil && a.rep.Op() == op {
		return a.rep
	}
	return progress.NewReporter(b.sink(), a.addr, op, b.clk.Now)
}

// note emits a one-off info event for an agent (recovery decisions).
func (b *Broker) note(addr string, op progress.Op, step, msg string, detail map[string]any) {
	progress.NewReporter(b.sink(), addr, op, b.clk.Now).Info(step, msg, detail)
}

func specMsg(s *spec.Spec, p *spec.Plan) string {
	model := s.Model
	if model == "" {
		model = "the harness's default model"
	} else {
		model = "model " + model
	}
	if p.Isolation == spec.IsolationNone {
		perm := permissionsOf(s, p)
		if perm == config.PermDefault {
			who := s.Harness
			if a, ok := hn.Get(s.Harness); ok {
				who = a.Info().Label
			}
			perm += ": " + who + " asks before each tool use (with no sandbox, skip needs permissions: skip in the spec)"
		}
		return fmt.Sprintf("%s, %s, on this machine without a sandbox, permissions %s", s.Harness, model, perm)
	}
	return fmt.Sprintf("%s, %s, permissions %s, template %s", s.Harness, model, s.Permissions.Mode, p.Template.Hash)
}

func specDetail(s *spec.Spec, p *spec.Plan) map[string]any {
	d := map[string]any{
		"harness": s.Harness, "model": s.Model, "permissions": permissionsOf(s, p),
		"template": p.Template.Hash, "session": s.Session, "lifecycle": s.Lifecycle,
		"spec_file": s.SpecFile,
	}
	if p.Isolation != "" {
		d["isolation"] = p.Isolation
	}
	return d
}

// recreateWhy says why an instance can't be reused: "new" when there is
// none, else which label differs from the plan.
func recreateWhy(m driver.Machine, want map[string]string) (reason, msg string) {
	if !m.Exists {
		return "new", "new"
	}
	have := m.Labels
	switch {
	case have[spec.LabelAgent] != want[spec.LabelAgent]:
		return "agent", fmt.Sprintf("it was made for another agent (%s)", orNone(have[spec.LabelAgent]))
	case have[spec.LabelTemplate] != want[spec.LabelTemplate]:
		return "template", fmt.Sprintf("%s: %s → %s", templateChanged, orNone(have[spec.LabelTemplate]), want[spec.LabelTemplate])
	case have[spec.LabelCreate] != want[spec.LabelCreate]:
		return "create", vmArgsChanged
	}
	return "labels", "its labels differ from the plan"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// mounts lists a create argv's -v mounts as "guest ← host" (read-only
// marked), host paths with ~: short is the first in full and the rest by
// guest path ("/workspace ← ~/code/x, and 2 more (/state, /opt/agentyard)"),
// full is every one.
func mounts(argv []string, home string) (short, full string, detail []map[string]any) {
	var parts, guests []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] != "-v" && argv[i] != "--volume" {
			continue
		}
		host, guest, ro, ok := spec.SplitVolume(argv[i+1])
		if !ok {
			continue
		}
		p := guest + " ← " + config.AbbrevPath(host, home)
		if ro {
			p += " (ro)"
		}
		parts = append(parts, p)
		guests = append(guests, guest)
		detail = append(detail, map[string]any{"host": host, "guest": guest, "ro": ro})
	}
	full = strings.Join(parts, ", ")
	switch len(parts) {
	case 0:
		return "none", "none", nil
	case 1:
		return full, full, detail
	}
	return fmt.Sprintf("%s, and %d more (%s)", parts[0], len(parts)-1, strings.Join(guests[1:], ", ")), full, detail
}

// shortID shortens a Rex id for people: the last 8 hex digits of its UUID,
// so "block:01a28551-a4c8-7d69-a8b6-3fb1d55758d5" is "d55758d5" (UUIDv7s
// made together share their first digits). Ids of another shape are kept;
// progress details always carry the full id.
func shortID(id string) string {
	_, rest, ok := strings.Cut(id, ":")
	if !ok {
		rest = id
	}
	if strings.Count(rest, "-") < 4 || len(rest) < 8 {
		return id
	}
	return rest[len(rest)-8:]
}

// egress lists a create argv's --allow-host entries.
func egress(argv []string) []string {
	var hosts []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--allow-host" {
			hosts = append(hosts, argv[i+1])
		}
	}
	return hosts
}

func egressMsg(hosts []string) string {
	switch {
	case len(hosts) == 0:
		return "egress: none (no network)"
	case len(hosts) <= 4:
		return "egress: " + strings.Join(hosts, ", ")
	}
	return fmt.Sprintf("egress: %s and %d more", strings.Join(hosts[:4], ", "), len(hosts)-4)
}

// failHint is the next command to run after a start failed at step; vm: in
// a microVM.
func failHint(s *spec.Spec, step, addr string, vm bool, err error) string {
	switch {
	case errors.Is(err, creds.ErrNoLogin):
		return statusText(s, func(t hn.StatusText) string { return t.NoLoginHint }, "log in to its harness on the host once (agentyard reuses that login)") + ", then agentyard up " + addr
	}
	switch step {
	case progress.StepSpec:
		return "agentyard spec " + addr + " shows the resolved spec and where each value comes from"
	case progress.StepTemplate, progress.StepTemplateStep:
		return "agentyard build " + addr + " -v shows the build's output"
	case progress.StepCreds:
		return "check auth in mesh.yaml (agentyard spec " + addr + "); agentyard log --agent " + addr
	case progress.StepVM:
		if vm {
			return "agentyard log --agent " + addr + "; smolvm machine ls shows the VM"
		}
	case progress.StepRex:
		if err != nil && strings.Contains(err.Error(), "limit reached") { // Rex's own words: 64 windows in a session
			return "close some of its tabs: Rex has room for no more windows in its session"
		}
		return "is the Rex server running? agentyard status shows which one the daemon uses"
	}
	return "agentyard log --agent " + addr
}

// readyMsg describes a start's outcome from the agent's state: ok, or a
// failure with a hint, or still pending.
func readyOutcome(addr string, st state.State, why state.Reason, task, first string, limit time.Duration) (done, ok bool, msg, hint string) {
	switch st {
	case state.Idle:
		if first != "" {
			return true, true, "up; " + first + " is its first prompt", ""
		}
		return true, true, "idle and ready", ""
	case state.Working:
		if task != "" {
			return true, true, "working on task " + task, ""
		}
		return true, true, "working", ""
	case state.Waiting:
		return true, true, "waiting on a background task", ""
	case state.Blocked:
		return true, false, "blocked: it's waiting for you (a permission prompt or a question)", "agentyard open " + addr
	case state.Error:
		if why == state.ReasonStartTimeout {
			return true, false, "error (start_timeout): no SessionStart within " + fmt.Sprint(limit) + " of the launch", "agentyard open " + addr + " to see its window; agentyard log --agent " + addr
		}
		m := "error"
		if why != "" {
			m += " (" + string(why) + ")"
		}
		return true, false, m, "agentyard status; agentyard log --agent " + addr
	case state.Stopped:
		return true, false, "the harness exited before it was ready", "agentyard log --agent " + addr + "; agentyard open " + addr + " to see its window"
	}
	return false, false, "", ""
}

// checkReady emits the pending start's ready event once the agent's state
// settles. Callers hold mu.
func (b *Broker) checkReady(a *agent, l stateView) {
	rep := a.ready
	if rep == nil || !a.launched || a.spawning {
		return
	}
	if l.st == state.Starting && !a.lateWarned && a.m.StartLate(b.clk.Now()) && a.block.ID != "" {
		a.lateWarned = true
		now := b.clk.Now()
		if st, since := a.m.Status(); st != "" && b.upByStatus(a, statusOf(a.spec), now) {
			b.startedByStatus(a, string(st), a.m.OSCKind(), since, now)
			b.kick(a) // its state is another now
			return
		}
		b.launchLate(a, rep) // a warning: it may still come up
		return
	}
	done, ok, msg, hint := readyOutcome(a.addr, l.st, l.why, l.task, a.readyFirst, a.m.StartLimit())
	if !done {
		return
	}
	if ok && a.lateWarned {
		msg += " (its start was late)"
	}
	if t := statusOf(a.spec).Text; !ok && l.st == state.Blocked && (l.why == state.ReasonSignIn || l.why == state.ReasonLoginRefused || a.m.OSCKind() == "auth") {
		// It's at its sign-in screen: as its start said (Config.AtSignIn),
		// or its own status does (agy's, P9).
		msg, hint = "blocked: it's at its sign-in screen", "agentyard open "+a.addr+" and sign in once"
		if t.AuthBlocked != "" {
			msg, hint = t.AuthBlocked, fmt.Sprintf(t.AuthBlockedHint, a.addr)
		}
	}
	a.ready = nil
	detail := map[string]any{progress.DetailState: string(l.st)}
	if l.why != "" {
		detail["reason"] = string(l.why)
	}
	if ok {
		rep.Done(progress.StepReady, msg, detail, rep.Total())
		return
	}
	if l.st == state.Error && l.why == state.ReasonStartTimeout && a.block.ID != "" {
		b.launchTimedOut(a, rep, msg, hint, detail) // reads the window, then fails it
		return
	}
	rep.FinalFail(progress.StepReady, msg, hint, detail)
}

// stateView is what checkReady needs of an agent's live state.
type stateView struct {
	st   state.State
	why  state.Reason
	task string
}

// permissionsOf is the permission mode the plan runs with: an unisolated
// agent asks unless its spec says skip (spec.HostPermissions).
func permissionsOf(s *spec.Spec, p *spec.Plan) string {
	if p.Isolation == spec.IsolationNone {
		return spec.HostPermissions(s)
	}
	return s.Permissions.Mode
}

// startWithin is how long s's harness may take from launch to SessionStart
// before its start is late (Status.StartTimeout, else state.StartTimeout).
func startWithin(s *spec.Spec) time.Duration {
	if d := statusOf(s).StartTimeout; d > 0 {
		return d
	}
	return state.StartTimeout
}
