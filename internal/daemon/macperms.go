package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/rexhome"
)

// macPerms is who macOS judges agents by, and what it grants them. Every
// agent runs in a terminal of agentyard's Rex server, which answers to
// the app that started the daemon that started it (it keeps doing so
// after that daemon is gone), so that's the app, and the check runs as a
// program of the server: its answer is an agent's. Without the server it's
// this daemon's own answer, with its app.
func (d *Daemon) macPerms(ctx context.Context) macperm.Status {
	rd, ok := d.rex.(*rex.Driver)
	if !ok || d.rexSup == nil || !d.rexSup.Supervised() {
		return macperm.Check(ctx, d.macApp)
	}
	in := d.rexSup.Info()
	if !in.Up {
		return macperm.Check(ctx, d.macApp)
	}
	st := macperm.About(ctx, in.App)
	st.Rex = true
	lines, err := rd.RunCheck(ctx, rexhome.CheckSession, macperm.CheckArgv(), 15*time.Second)
	if err != nil {
		st.Error = "couldn't ask macOS from agentyard's Rex server: " + err.Error()
		return st
	}
	macperm.ParseCheck(&st, strings.Join(lines, "\n"))
	return st
}
