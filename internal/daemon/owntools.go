package daemon

import (
	"context"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
)

const (
	ownToolsEvery = 5 * time.Minute
	ownToolsAgain = time.Hour // after one couldn't be had
)

// keepOwnTools has smolvm and Rex be agentyard's own copies: a home that was
// set up with the user's (Homebrew's, Rex.app's) moves off them, as does one
// that went on with theirs while agentyard's couldn't be downloaded, and a
// link to one that was removed is put right. Nothing that runs is stopped.
func (d *Daemon) keepOwnTools(ctx context.Context) {
	t := time.NewTicker(ownToolsEvery)
	defer t.Stop()
	var next time.Time
	for {
		if now := time.Now(); !now.Before(next) && !d.ownTools(ctx) {
			next = now.Add(ownToolsAgain)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ownTools is one round of keepOwnTools; ok is false when one still isn't
// agentyard's own.
func (d *Daemon) ownTools(ctx context.Context) (ok bool) {
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { progress.LogEvent(d.log, e) }), "setup", progress.OpSetup, nil)
	for _, name := range setup.Astray(d.o.Dir) {
		switch {
		case name == setup.Smolvm && d.vmTool != nil:
			if _, err := d.vmTool(ctx, rep); err != nil && ctx.Err() == nil {
				d.log.Warn("smolvm isn't ready here", "error", err.Error())
			}
		case name == setup.Rex:
			// Downloaded first: useRex keeps what else needs rex waiting.
			if _, err := setup.InstallRex(ctx, d.rexSetup(), rep, setup.RexInUse()); err == nil {
				_, _ = d.useRex(ctx, setup.RexInUse()) // it logs why not
			} else if ctx.Err() == nil {
				d.log.Warn("agentyard's own Rex isn't ready here", "error", err.Error())
			}
		}
	}
	return len(setup.Astray(d.o.Dir)) == 0
}
