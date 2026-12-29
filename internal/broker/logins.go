package broker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// The host logins of an agent that runs. A harness that holds several at
// once (harness.HostLogin.Relogin) is given them as they are now whenever
// they change on the host: one added, removed, renewed, or another kind or
// account in its place. What its sandbox wasn't made for (a VM's credential
// bindings, a sandbox's network) needs a restart, which is the user's: until
// then the agent shows as changed since it started, and what changed.

// madeFor is what the instance an agent runs in can be given, as its start
// made it. It's kept with the agent.
type madeFor struct {
	Logins []hostLogin `json:"logins,omitempty"`
	// Reaches are the hosts the relay of its sandbox lets it reach (a dev
	// container's, gVisor's): there the swap proxy on this machine takes any
	// login for them. nil for the others.
	Reaches []string `json:"reaches,omitempty"`
}

// hostLogin is one host login of a plan, without anything of its secret.
type hostLogin struct {
	Account string   `json:"account"`
	Login   string   `json:"login,omitempty"` // "OpenRouter API key"
	Env     string   `json:"env,omitempty"`
	Binding string   `json:"binding,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`
}

// reloginRetry is how long after it couldn't be given all its logins an
// agent is given them again.
const reloginRetry = time.Minute

// hostLogins are p's credentials that are host logins of a harness that
// takes them up as it runs.
func hostLogins(s *spec.Spec, p *spec.Plan) []spec.Credential {
	if a := adapterOf(s); a == nil || a.Auth().Host == nil || a.Auth().Host.Relogin == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(p.Credentials), func(c spec.Credential) bool { return !c.HostLogin })
}

// madeForPlan is what an instance started from p can be given (nil: its
// harness gets its logins only as it starts).
func madeForPlan(s *spec.Spec, p *spec.Plan) *madeFor {
	if a := adapterOf(s); a == nil || a.Auth().Host == nil || a.Auth().Host.Relogin == nil || s.Auth.Mode != spec.AuthReuse {
		return nil
	}
	m := &madeFor{}
	for _, c := range hostLogins(s, p) {
		m.Logins = append(m.Logins, hostLogin{Account: c.Account, Login: c.Login, Env: c.Env, Binding: c.Binding, Hosts: c.Hosts})
	}
	if p.Container != nil {
		m.Reaches = p.Container.Relay.Allow
	}
	return m
}

// take is c as the instance can be given it.
func (m *madeFor) take(isolation string, c spec.Credential) (spec.Credential, bool) {
	within := func(hosts []string) bool {
		return !slices.ContainsFunc(c.Hosts, func(h string) bool { return !slices.Contains(hosts, h) })
	}
	switch {
	case isolation == spec.IsolationNone:
		// It goes through the swap proxy if it had any login at its start.
		return c, len(m.Logins) > 0
	case len(m.Reaches) > 0:
		return c, within(m.Reaches)
	}
	i := slices.IndexFunc(m.Logins, func(l hostLogin) bool { return l.Account == c.Account && within(l.Hosts) })
	if i < 0 {
		return c, false
	}
	c.Env, c.Binding = m.Logins[i].Env, m.Logins[i].Binding
	return c, true
}

// loginChanges are the logins that a's next start has and what it runs in
// can't be given, and those it was made for that are gone. Callers hold mu.
func (a *agent) loginChanges() (added, gone []string) {
	if a.made == nil || a.wantVM.plan == nil || a.want == nil {
		return nil, nil
	}
	want := hostLogins(a.want, a.wantVM.plan)
	for _, c := range want {
		if _, ok := a.made.take(a.ranIn, c); !ok {
			added = append(added, c.Login)
		}
	}
	if a.ranIn == spec.IsolationNone && len(want) > 0 {
		return added, nil // what's gone is taken from it as it runs
	}
	for _, l := range a.made.Logins {
		i := slices.IndexFunc(want, func(c spec.Credential) bool { return c.Account == l.Account })
		if i < 0 || slices.Contains(added, want[i].Login) {
			gone = append(gone, l.Login)
		}
	}
	return added, gone
}

// loginWords says which logins came and went.
func loginWords(added, gone []string) []string {
	var out []string
	if len(added) > 0 {
		out = append(out, "login added: "+strings.Join(added, ", "))
	}
	if len(gone) > 0 {
		out = append(out, "login gone: "+strings.Join(gone, ", "))
	}
	return out
}

// minus is what a has that b hasn't.
func minus(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(x string) bool { return slices.Contains(b, x) })
}

// givenOf fingerprints the logins an agent has.
func givenOf(cs []spec.Credential) string {
	var out [][3]string
	for _, c := range cs {
		absent := ""
		if c.Absent {
			absent = "absent"
		}
		out = append(out, [3]string{c.Account, c.Rev, absent})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// namesOf are the logins in cs that an agent has.
func namesOf(cs []spec.Credential) []string {
	var out []string
	for _, c := range cs {
		if !c.Absent {
			out = append(out, c.Login)
		}
	}
	return out
}

// reloginLocked is what gives a, which runs, the host logins as they are
// now: nil when it has them. Callers hold mu.
func (b *Broker) reloginLocked(a *agent) func() {
	now, p, s := b.clk.Now(), a.wantVM.plan, a.want
	if a.made == nil || p == nil || s == nil || a.block.ID == "" || a.spawning || a.relogging || a.removed || b.closed ||
		s.Auth.Mode != spec.AuthReuse || a.spec == nil || a.spec.Harness != s.Harness || cmp.Or(p.Isolation, spec.IsolationVM) != a.ranIn {
		return nil // or its next start gets them
	}
	h, ok := b.harnessOf(p).(driver.Relogger)
	if !ok {
		return nil
	}
	next := *p
	next.Credentials = nil
	for _, c := range hostLogins(s, p) {
		if c, ok := a.made.take(a.ranIn, c); ok {
			c.Extra = true // it runs: it goes on without one it can't have
			next.Credentials = append(next.Credentials, c)
		}
	}
	want := givenOf(next.Credentials)
	if want == a.given || want == a.reloginFor && now.Before(a.reloginAfter) {
		return nil
	}
	a.relogging = true
	block := a.block
	return func() {
		ctx, cancel := context.WithTimeout(b.ctx, time.Minute)
		defer cancel()
		err := h.Relogin(ctx, s, &next)
		b.mu.Lock()
		a.relogging = false
		a.reloginFor, a.reloginAfter = want, b.clk.Now().Add(reloginRetry)
		if a.block != block || a.spawning { // it was started again meanwhile
			b.mu.Unlock()
			return
		}
		// After a daemon's start what it has isn't known: it's given all.
		told, was, has := a.given != "", a.has, namesOf(next.Credentials)
		if err == nil {
			a.given, a.has = givenOf(next.Credentials), has
		}
		b.mu.Unlock()
		switch {
		case errors.Is(err, context.Canceled):
		case err != nil:
			b.note(a.addr, progress.OpState, progress.StepCreds, "couldn't give it this computer's logins as they are now: "+err.Error()+"; tried again in a minute, and at its next start", nil)
		default:
			if ls := loginWords(minus(has, was), minus(was, has)); told && len(ls) > 0 {
				b.note(a.addr, progress.OpState, progress.StepCreds, "the logins on this computer changed, and it has them now, with no restart: "+strings.Join(ls, ", "), map[string]any{"logins": has})
			}
		}
	}
}

// Needs reports whether an agent here needs account's login of a harness
// (by spec.LoginName) for its model: it isn't only one more that it has.
func (b *Broker) Needs(login, account string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agents {
		if a.want == nil || a.wantVM.plan == nil || a.want.LoginName() != login {
			continue
		}
		if slices.ContainsFunc(a.wantVM.plan.Credentials, func(c spec.Credential) bool { return c.HostLogin && !c.Extra && c.Account == account }) {
			return true
		}
	}
	return false
}
