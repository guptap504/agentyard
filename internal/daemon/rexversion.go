package daemon

import (
	"context"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
)

// keepRex has this home's Rex server start as the version in use, and fall
// back when it can't. The server holds every agent, so one that runs is never
// stopped for a newer version, unless there's nothing in it: before the
// daemon's own clients connect is when the server can tell.
func (d *Daemon) keepRex(ctx context.Context, sup *rex.Own) {
	sup.Other = d.otherRex
	sup.Ran = func(v string) { d.versions.Started(setup.Rex, v) }
	sup.Program = func(v string) string { return setup.RexProgram(d.o.Dir, v) }
	uctx, cancel := context.WithTimeout(ctx, 20*time.Second) // a download may take longer: the next start's
	defer cancel()
	want := setup.RexInUse()
	if setup.LinkedRex(uctx, d.rexSetup()) == want { // the user's own copy too, until keepOwnTools has ours
		sup.Renew(ctx, want)
	} else if v, err := d.useRex(uctx, want); err == nil {
		sup.Renew(ctx, v)
	}
}

// useRex has the rex that this daemon and its agents run be version, or what
// there is if it can't be had, and returns which.
func (d *Daemon) useRex(ctx context.Context, version string) (string, error) {
	d.rexMu.Lock()
	defer d.rexMu.Unlock()
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { progress.LogEvent(d.log, e) }), "setup", progress.OpSetup, nil)
	t, err := setup.EnsureRex(ctx, d.rexSetup(), rep, version)
	if err != nil {
		d.log.Warn("Rex "+version+" isn't ready here", "error", err.Error())
		return "", err
	}
	setup.UsePath(d.o.Dir)
	return t.Version, nil
}

func (d *Daemon) rexSetup() setup.Options {
	return setup.Options{Home: d.o.Dir, User: d.o.UserHome}
}

// otherRex is for a server that can't be started, or reached, with the rex
// there is (rex.Own.Other): a damaged one is replaced, and any other gives
// way to the last version that worked here. One that did work before is only
// left until the daemon next starts.
func (d *Daemon) otherRex(ctx context.Context, why error) bool {
	if disk.IsNoSpace(why) {
		return false
	}
	have, want := setup.LinkedRex(ctx, d.rexSetup()), setup.RexInUse()
	last := d.versions.Last(setup.Rex)
	if have == want {
		if to := d.versions.StartFailed(setup.Rex, have, why.Error()); to != "" {
			last = to
		}
		want = last
	}
	if want == "" || want == have {
		return false
	}
	v, err := d.useRex(ctx, want)
	if v != want && last != "" && last != want {
		v, err = d.useRex(ctx, last)
	}
	if err != nil || v == have {
		return false
	}
	d.log.Warn("agentyard goes on with Rex "+v, "error", why.Error())
	return true
}
