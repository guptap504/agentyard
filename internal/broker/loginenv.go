package broker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/spec"
)

// loginEnvNote tells Activity which environment the harness started
// with: what its login shell sets up in its folder (spec.LoginEnvReport),
// or why it started without that. The launch's report is read once and
// removed. Callers hold mu.
func (b *Broker) loginEnvNote(a *agent) {
	if a.spec == nil {
		return
	}
	path := filepath.Join(a.spec.StateDir(b.cfg.Dir), spec.LoginEnvReport)
	raw, err := projectfs.ReadSmall(filepath.Dir(path), filepath.Base(path), 64<<10) // the agent can write there
	if err != nil {
		return // no report: Windows, or a launch from before it had one
	}
	_ = os.Remove(path)
	var r struct { // guest.LoginEnvReport
		Shell   string `json:"shell"`
		Hooks   bool   `json:"hooks"`
		Changed int    `json:"changed"`
		TookMS  int64  `json:"took_ms"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	rep := a.ready
	if rep == nil {
		op := a.op
		if op == "" {
			op = progress.OpRecover
		}
		rep = progress.NewReporter(b.sink(), a.addr, op, b.clk.Now)
	}
	whose, where := "your shell", a.spec.Path
	if a.spec.Isolation != spec.IsolationNone {
		whose, where = "its sandbox's shell", a.spec.Workdir()
	}
	if r.Error != "" {
		rep.Warn(progress.StepEnv, fmt.Sprintf("started without %s's environment: %s; restart it once that's fixed", whose, r.Error),
			map[string]any{"shell": r.Shell, "error": r.Error})
		return
	}
	what := r.Shell + "'s startup files"
	if r.Hooks {
		what += " and prompt hooks"
	}
	rep.Info(progress.StepEnv, fmt.Sprintf("%s's environment: %s in %s (%d variables set or changed, %d ms)", whose, what, where, r.Changed, r.TookMS),
		map[string]any{"shell": r.Shell, "hooks": r.Hooks, "changed": r.Changed, "took_ms": r.TookMS})
}
