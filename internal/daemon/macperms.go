package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/rexhome"
)

// macPerms is who macOS judges agents by, and what it grants them: the
// Rex server their terminals are in, which Rex makes responsible for
// itself and every program in it (the server says which program that is),
// asked by a program of the server's own. With no answer from the server,
// it's this daemon's app, as before.
func (d *Daemon) macPerms(ctx context.Context) macperm.Status {
	rd, ok := d.rex.(*rex.Driver)
	if !ok {
		return macperm.Check(ctx, d.macApp)
	}
	p, err := rd.Privacy(ctx)
	if err != nil || p.Responsible == "" {
		return macperm.Check(ctx, d.macApp)
	}
	st := macperm.About(ctx, macperm.ServerBundle(p.Responsible))
	st.Rex = true
	lines, err := rd.RunCheck(ctx, rexhome.CheckSession, macperm.CheckArgv(), 15*time.Second)
	if err != nil {
		st.Error = "couldn't ask macOS from the Rex server: " + err.Error()
		if s := p.Services["screen_recording"]; s != "" {
			st.ScreenRecording = s == "granted"
		}
		return st
	}
	macperm.ParseCheck(&st, strings.Join(lines, "\n"))
	return st
}
