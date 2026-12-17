package broker

import (
	"errors"
	"fmt"
	"strings"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/creds"
	"github.com/smolmesh/smolmesh/internal/driver"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/state"
)

// Progress (internal/progress): what each spawn step decided and why, for
// `smolmesh up`/`open`/`restart`/`events` and the daemon log.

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
	return fmt.Sprintf("%s, %s, permissions %s, template %s", s.Harness, model, s.Permissions.Mode, p.Template.Hash)
}

func specDetail(s *spec.Spec, p *spec.Plan) map[string]any {
	return map[string]any{
		"harness": s.Harness, "model": s.Model, "permissions": s.Permissions.Mode,
		"template": p.Template.Hash, "session": s.Session, "lifecycle": s.Lifecycle,
		"spec_file": s.SpecFile,
	}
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
		return "template", fmt.Sprintf("the template changed (%s → %s)", orNone(have[spec.LabelTemplate]), want[spec.LabelTemplate])
	case have[spec.LabelCreate] != want[spec.LabelCreate]:
		return "create", "its create args changed (mounts, egress, ports or resources)"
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
// marked), host paths with ~.
func mounts(argv []string, home string) (msg string, detail []map[string]any) {
	var parts []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] != "-v" && argv[i] != "--volume" {
			continue
		}
		v := argv[i+1]
		ro := strings.HasSuffix(v, ":ro")
		v = strings.TrimSuffix(v, ":ro")
		host, guest, ok := strings.Cut(v, ":")
		if !ok {
			continue
		}
		p := guest + " ← " + config.AbbrevPath(host, home)
		if ro {
			p += " (ro)"
		}
		parts = append(parts, p)
		detail = append(detail, map[string]any{"host": host, "guest": guest, "ro": ro})
	}
	return strings.Join(parts, ", "), detail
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

// failHint is the next command to run after a start failed at step.
func failHint(step, addr string, err error) string {
	switch {
	case errors.Is(err, creds.ErrNoLogin):
		return "log in to claude on the host once (smolmesh reuses that login; it never logs in itself), then smolmesh up " + addr
	}
	switch step {
	case progress.StepSpec:
		return "smolmesh spec " + addr + " shows the resolved spec and where each value comes from"
	case progress.StepTemplate, progress.StepTemplateStep:
		return "smolmesh build " + addr + " -v shows the build's output"
	case progress.StepCreds:
		return "check auth in mesh.yaml (smolmesh spec " + addr + "); smolmesh log --agent " + addr
	case progress.StepVM:
		return "smolmesh log --agent " + addr + "; smolvm machine ls shows the VM"
	case progress.StepRex:
		return "is the Rex server running? smolmesh status shows which one the daemon uses"
	}
	return "smolmesh log --agent " + addr
}

// readyMsg describes a start's outcome from the agent's state: ok, or a
// failure with a hint, or still pending.
func readyOutcome(addr string, st state.State, why state.Reason, task, first string) (done, ok bool, msg, hint string) {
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
		switch why {
		case state.ReasonStartDialog, state.ReasonNoInputBox:
			return true, false, "blocked (" + string(why) + "): a dialog is up in its window instead of the input box", "smolmesh open " + addr + " and answer it"
		}
		return true, false, "blocked: it's waiting for you (a permission prompt or a question)", "smolmesh open " + addr
	case state.Error:
		if why == state.ReasonStartTimeout {
			return true, false, "error (start_timeout): no SessionStart within 10 s of the launch", "smolmesh open " + addr + " to see its window; smolmesh log --agent " + addr
		}
		m := "error"
		if why != "" {
			m += " (" + string(why) + ")"
		}
		return true, false, m, "smolmesh status; smolmesh log --agent " + addr
	case state.Stopped:
		return true, false, "the harness exited before it was ready", "smolmesh log --agent " + addr + "; smolmesh open " + addr + " to see its window"
	}
	return false, false, "", ""
}

// checkReady emits the pending start's ready event once the agent's state
// settles. Callers hold mu.
func (b *Broker) checkReady(a *agent, l stateView) {
	rep := a.ready
	if rep == nil || !a.launched || a.spawning || (l.st == state.Idle && a.m.StartCheckPending()) {
		return
	}
	done, ok, msg, hint := readyOutcome(a.addr, l.st, l.why, l.task, a.readyFirst)
	if !done {
		return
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
	rep.FinalFail(progress.StepReady, msg, hint, detail)
}

// stateView is what checkReady needs of an agent's live state.
type stateView struct {
	st   state.State
	why  state.Reason
	task string
}
