package daemon

import (
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
)

// ownLogin is this machine's own login of a harness (nil: none is known of).
func (d *Daemon) ownLogin(name string) creds.Source { return d.login(d.own, name) }

// source is a login that agents here get, by its name (creds.SourcesIn).
func (d *Daemon) source(name string) creds.Source { return d.login(d.srcs, name) }

// login is the source of name in one of the daemon's maps, made anew when the
// harness's plugin has changed since: how a login is found and read is its.
func (d *Daemon) login(in map[string]creds.Source, name string) creds.Source {
	d.srcMu.Lock()
	defer d.srcMu.Unlock()
	a, ok := creds.AdapterOf(name)
	if !ok || d.makeLogins == nil {
		return in[name]
	}
	h := a.Info().Name
	if d.madeOf[h] == a {
		return in[name]
	}
	if d.madeOf == nil {
		d.madeOf = map[string]harness.Adapter{}
	}
	d.madeOf[h] = a
	delete(d.own, h)
	delete(d.srcs, h)
	delete(d.srcs, creds.OfMachine(h))
	if host := a.Auth().Host; host != nil {
		own, srcs := d.makeLogins(h, host)
		d.own[h] = own
		for n, s := range srcs {
			d.srcs[n] = s
		}
	}
	return in[name]
}

// pluginsChanged has what runs for all agents, and was made from the
// harnesses, know of a plugin that's in use now: the swap proxy's hosts and
// answers, and the logins that are kept fresh.
func (d *Daemon) pluginsChanged() {
	d.mu.Lock()
	p := d.swap
	d.mu.Unlock()
	if p != nil {
		err := p.Allow(spec.SwapHosts(), spec.UnopenedHosts())
		if err == nil {
			err = ServeAnswers(p, d.o.Dir, nil)
		}
		if err != nil {
			d.log.Warn("the swap proxy doesn't know a coding agent's newer plugin yet: restart agentyard's daemon", "error", err.Error())
		}
	}
	d.ensureLogins(d.local())
}
