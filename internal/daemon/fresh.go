package daemon

import (
	"cmp"
	"context"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/versions"
)

// When keepFresh first looks, after the agents' own start is over, and how
// often after that.
const (
	freshFirst = 5 * time.Minute
	freshEvery = time.Hour
)

// keepFresh looks up the newest toolchains for new projects daily, and
// builds the agents' templates anew once they're a month old. builders are
// what makes each kind of sandbox's (spec.Plan.Isolation).
func (d *Daemon) keepFresh(ctx context.Context, builders map[string]*template.Builder) {
	for wait := freshFirst; ; wait = freshEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err := versions.LookToolchains(ctx, d.o.Dir, versions.Fetch, time.Now()); err != nil && ctx.Err() == nil {
			d.log.Info("couldn't look up every newest toolchain for new projects; trying again in an hour", "error", err.Error())
		}
		template.Refresh(ctx, d.templatesInUse(builders), time.Now(), d.log)
	}
}

// templatesInUse are the templates of this machine's agents.
func (d *Daemon) templatesInUse(builders map[string]*template.Builder) []template.InUse {
	var used []template.InUse
	for _, s := range d.local() {
		p, err := d.Broker.PlanOf(s)
		if err != nil {
			continue // its card says why it can't start
		}
		if by := builders[cmp.Or(p.Isolation, spec.IsolationVM)]; by != nil {
			used = append(used, template.InUse{Plan: p.Template, By: by})
		}
	}
	return used
}
