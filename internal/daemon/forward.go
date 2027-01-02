package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/spec"
)

// Forwarded logins. An agent on a machine this one dials uses the login its
// harness has here, when that machine has none of its own and
// hosts.<machine>.forward_login says so: that machine asks for it over the
// link (linkLocal.Login), keeps it as it keeps a login of its own for its
// agents, and asks again before it ends, once we're linked again, and now
// and then for one that never does. An API key named for an agent there and
// kept here (its entry in our mesh.yaml) goes the same way. Refresh tokens
// stay here.

// forwarding is this daemon's part in it, on both sides.
type forwarding struct {
	mu sync.Mutex
	// As the dialer: what each host was given last, by a hash, so that the
	// log and the audit have a login once and not at every look.
	given map[string][32]byte
	// As the other one: the computers that forward their logins here, what
	// they said they have of a harness with several, and the refresh loops
	// to wake (by harness).
	from map[string]bool
	// lenders: which of them agents here use the logins of (lender.go).
	lenders *lenders
	lists   map[string]listed
	kicks   map[string]chan struct{}
	// lost are the accounts (creds.StoreFor) whose copy was deleted, by
	// harness: an agent that runs on goes on with one that's forwarded again.
	lost map[string][]string
}

type listed struct {
	at time.Time
	ms []creds.Meta
}

// Forwards: do our logins go to host?
func (l *linkLocal) Forwards(host string) bool {
	l.d.ReloadConfig()
	h := l.d.Broker.Mesh().Host(host)
	return h != nil && h.ForwardLogin
}

// Login answers a host this daemon dialled: our login of a harness, or the
// API key kept here for one of its agents.
func (l *linkLocal) Login(ctx context.Context, host string, p link.LoginParams) (link.LoginResult, error) {
	d := l.d
	d.ReloadConfig()
	self, h := d.Broker.Mesh().SelfName(), d.Broker.Mesh().Host(host)
	a, ok := harness.Get(p.Harness)
	switch {
	case !ok: // each machine has its own, and a script says where a login is
		return link.LoginResult{}, fmt.Errorf("agentyard on %s knows no %s login to forward: add %s to its coding agents too, on %s's page", self, p.Harness, p.Harness, self)
	case a.Auth().Host == nil && p.Agent == "":
		return link.LoginResult{}, fmt.Errorf("agentyard on %s knows no %s login to forward", self, p.Harness)
	case h == nil || !h.ForwardLogin:
		return link.LoginResult{}, fmt.Errorf("%s doesn't forward its logins to %s: turn it on for %s in the app (Machines), or set forward_login: true under hosts.%s in its mesh.yaml", self, host, host, host)
	case p.Agent != "":
		return l.key(ctx, host, a, p)
	}
	name := a.Info().Short
	src := d.ownLogin(p.Harness)
	if src == nil {
		return link.LoginResult{}, fmt.Errorf("this daemon has no %s login source", name)
	}
	if p.List {
		ms, err := creds.AccountsOf(ctx, src)
		if err != nil && !harness.IsMissing(err) { // none is an empty list
			return link.LoginResult{}, fmt.Errorf("no %s login here to forward: %w", name, err)
		}
		r := link.LoginResult{Accounts: []harness.LoginMeta{}}
		for _, m := range ms {
			r.Accounts = append(r.Accounts, creds.ForwardedMeta(m))
		}
		return r, nil
	}
	lg, err := src.Login(creds.WithAccount(ctx, p.Account))
	if err != nil {
		return link.LoginResult{}, fmt.Errorf("no %s login here to forward: %w", name, err)
	}
	if !p.Any && lg.Kind != harness.KindOAuth {
		return link.LoginResult{}, fmt.Errorf("%s's %s login is an %s, which %s's agentyard is too old to take: update it in Machines", self, name, harness.KindText(lg.Kind), host)
	}
	detail := map[string]any{"host": host, "harness": p.Harness, "kind": harness.KindText(lg.Kind)}
	if p.Account != "" {
		detail["account"] = p.Account
	}
	until := "doesn't expire"
	if lg.ExpiresAt != 0 {
		until = creds.ExpiryText(lg.Expires(), time.Now())
		detail["expires"] = lg.Expires().UTC().Format(time.RFC3339)
	}
	if d.newlyGiven(host+"\x00"+p.Harness+"\x00"+p.Account, lg.AccessToken) {
		d.Broker.AuditEntry(audit.Entry{Kind: "login_forwarded", Detail: detail})
		d.log.Info("forwarded the "+name+" login (never its refresh token)", "host", host, "kind", harness.KindText(lg.Kind), "account", p.Account, "until", until)
	}
	m := creds.ForwardedMeta(lg.Meta)
	return link.LoginResult{AccessToken: lg.AccessToken, Meta: &m, ExpiresAt: lg.ExpiresAt, Scopes: lg.Scopes,
		SubscriptionType: lg.SubscriptionType, RateLimitTier: lg.RateLimitTier}, nil
}

// key is the API key our mesh.yaml names for an agent on host.
func (l *linkLocal) key(ctx context.Context, host string, a harness.Adapter, p link.LoginParams) (link.LoginResult, error) {
	d, m := l.d, l.d.Broker.Mesh()
	pr, name := m.ProjectAt(config.Address{Name: p.Agent, Host: host}), a.Info().Name
	if pr == nil {
		return link.LoginResult{}, fmt.Errorf("%s lists no agent %s on %s", m.SelfName(), p.Agent, host)
	}
	ref := pr.Overrides.Auth.V[name].APIKey
	if ref.Scheme == "" || ref.OnMachine() != "" {
		return link.LoginResult{}, fmt.Errorf("%s keeps no %s API key for %s: choose one in its settings, under Login", m.SelfName(), a.Info().Short, p.Agent)
	}
	key, err := (&creds.Projector{Run: d.o.Run, Getenv: d.o.Getenv}).Resolve(ctx, ref)
	defer clear(key)
	if err != nil {
		return link.LoginResult{}, fmt.Errorf("%s's API key on %s (%s): %w", p.Agent, m.SelfName(), ref, err)
	}
	if d.newlyGiven(host+"\x00agent\x00"+p.Agent+"\x00"+name, string(key)) {
		d.Broker.AuditEntry(audit.Entry{Kind: "login_forwarded", Detail: map[string]any{"host": host, "harness": name, "kind": "API key", "agent": p.Agent, "ref": ref.String()}})
		d.log.Info("forwarded the API key kept here for "+p.Agent, "host", host, "ref", ref.String())
	}
	return link.LoginResult{AccessToken: string(key), Meta: &harness.LoginMeta{Kind: harness.KindAPIKey}}, nil
}

func (d *Daemon) newlyGiven(to, secret string) bool {
	d.fwd.mu.Lock()
	defer d.fwd.mu.Unlock()
	h := sha256.Sum256([]byte(secret))
	if was, ok := d.fwd.given[to]; ok && was == h {
		return false
	}
	if d.fwd.given == nil {
		d.fwd.given = map[string][32]byte{}
	}
	d.fwd.given[to] = h
	return true
}

// forwarded is the source of a harness's login on the computers that dial
// this one.
func (d *Daemon) forwarded(a harness.Adapter) creds.Forwarded {
	return creds.Forwarded{Home: d.o.Dir, Adapter: a, Withdrawn: d.lendsNoMore, Ask: func(ctx context.Context, account string, list bool) (creds.Login, []creds.Meta, error) {
		name := a.Info().Name
		if list { // each plan of an agent asks
			d.fwd.mu.Lock()
			l, ok := d.fwd.lists[name]
			d.fwd.mu.Unlock()
			if ok && time.Since(l.at) < time.Minute {
				return creds.Login{}, l.ms, nil
			}
		}
		r, from, err := d.borrow(ctx, link.LoginParams{Harness: name, Account: account, List: list})
		if err != nil {
			return creds.Login{}, nil, err
		}
		if list {
			for i := range r.Accounts {
				r.Accounts[i].Via = from
			}
			d.fwd.mu.Lock()
			if d.fwd.lists == nil {
				d.fwd.lists = map[string]listed{}
			}
			d.fwd.lists[name] = listed{time.Now(), r.Accounts}
			d.fwd.mu.Unlock()
			return creds.Login{}, r.Accounts, nil
		}
		l := creds.Login{AccessToken: r.AccessToken}
		if r.Meta != nil {
			l.Meta = creds.ForwardedMeta(*r.Meta)
		} else { // an older one's: a sign-in
			l.Meta = creds.Meta{ExpiresAt: r.ExpiresAt, Scopes: r.Scopes, SubscriptionType: r.SubscriptionType, RateLimitTier: r.RateLimitTier}
		}
		l.Via = from
		// Its loop has it renewed, or here again once it's gone: also one
		// that never ends, of a harness that looks at its own only at a start.
		go d.ensureRefreshFor(name, true)
		// Turned off while this was on its way, or its last agent gone, it
		// would be kept only now: a look once it has landed, whenever that
		// is, and not at the next one in five minutes.
		time.AfterFunc(lateLogin, func() {
			d.dropForwarded(d.notAllowed())
			d.dropNotLent()
			d.lookAtUnused()
		})
		return l, nil, nil
	}}
}

// askKey asks machine for the API key it keeps for an agent here.
func (d *Daemon) askKey(ctx context.Context, machine, agent, harness string) ([]byte, error) {
	r, _, err := d.askLogin(ctx, machine, link.LoginParams{Harness: harness, Agent: agent})
	if err == nil {
		// It may stop lending them before this one lands, after what was
		// here was deleted.
		time.AfterFunc(lateLogin, func() { d.dropKeysOf(machine) })
	}
	return []byte(r.AccessToken), err
}

// lendsNoMore reports whether machine said that it doesn't forward its
// logins here.
func (d *Daemon) lendsNoMore(machine string) bool {
	d.fwd.mu.Lock()
	defer d.fwd.mu.Unlock()
	on, said := d.fwd.from[machine]
	return said && !on
}

// dropKeysOf deletes the API keys that machine keeps for agents here, if it
// doesn't lend them any more.
func (d *Daemon) dropKeysOf(machine string) {
	if d.ctx.Err() != nil || !d.lendsNoMore(machine) {
		return
	}
	gone, err := creds.DropKeyCopies(d.o.Dir, creds.KeyFiles(d.local()), func(c creds.KeyCopy) bool {
		s, _ := d.Broker.Spec(c.Agent)
		return s != nil && s.Auth.APIKey != nil && s.Auth.APIKey.OnMachine() == machine && creds.OwnKeyCopy(c, s)
	})
	if err != nil { // a file in use, on Windows
		time.AfterFunc(lateLogin, func() { d.dropKeysOf(machine) })
	}
	if len(gone) > 0 || err != nil {
		d.log.Info(machine+" no longer forwards its logins here: deleted the API keys from it", "keys", len(gone), "error", fmt.Sprint(err))
	}
}

func (d *Daemon) askLogin(ctx context.Context, only string, p link.LoginParams) (link.LoginResult, string, error) {
	mgr := d.links.Load()
	if mgr == nil {
		return link.LoginResult{}, "", creds.ErrAway
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, from, err := mgr.Login(ctx, only, p)
	if errors.Is(err, link.ErrAway) {
		err = fmt.Errorf("%w: %w", creds.ErrAway, err)
	}
	return r, from, err
}

// Forwarding is what a computer that dials this one says of its logins, at
// each link and when it changes. With no, those of it that are here go, and
// its agents' API keys; with yes, what waits for them looks again.
func (l *linkLocal) Forwarding(host string, on bool) {
	d := l.d
	d.fwd.mu.Lock()
	if d.fwd.from == nil {
		d.fwd.from = map[string]bool{}
	}
	d.fwd.from[host] = on
	d.fwd.mu.Unlock()
	if !on {
		d.dropForwarded(func(c creds.ForwardedCopy) bool { return c.Via == host })
		d.dropKeysOf(host)
		// A start that had read a copy just before writes it back.
		time.AfterFunc(lateLogin, func() {
			if d.ctx.Err() == nil {
				d.dropForwarded(d.notAllowed())
			}
		})
	}
	go func() { // it may ask over this very link
		d.lookAtForwarded()
		if on {
			d.retryWaiting(d.ctx)
		}
	}()
}

// forwards reports whether a computer that dials this one forwards its
// logins here.
func (d *Daemon) forwards() bool {
	d.fwd.mu.Lock()
	defer d.fwd.mu.Unlock()
	for _, on := range d.fwd.from {
		if on {
			return true
		}
	}
	return false
}

// lookAtForwarded has every look at a login look again, and the refresh
// loops ask for the forwarded ones now.
func (d *Daemon) lookAtForwarded() {
	d.fwd.mu.Lock()
	d.fwd.lists = nil
	for _, k := range d.fwd.kicks {
		select {
		case k <- struct{}{}:
		default:
		}
	}
	d.fwd.mu.Unlock()
	d.loginChanged()
	go d.refillKeys(d.ctx)
}

// kick is what wakes the refresh loop of a harness's login.
func (d *Daemon) kick(name string) <-chan struct{} {
	d.fwd.mu.Lock()
	defer d.fwd.mu.Unlock()
	if d.fwd.kicks == nil {
		d.fwd.kicks = map[string]chan struct{}{}
	}
	if d.fwd.kicks[name] == nil {
		d.fwd.kicks[name] = make(chan struct{}, 1)
	}
	return d.fwd.kicks[name]
}

// hasForwarded: a login of a harness that's here is a forwarded one.
func (d *Daemon) hasForwarded(name string) bool {
	return slices.ContainsFunc(creds.ForwardedCopies(d.o.Dir), func(c creds.ForwardedCopy) bool { return c.Harness == name })
}

// regain asks again for the accounts of a harness whose copies were deleted.
func (d *Daemon) regain(ctx context.Context, a harness.Adapter, src creds.Source) {
	name := a.Info().Name
	d.fwd.mu.Lock()
	lost := d.fwd.lost[name]
	delete(d.fwd.lost, name)
	d.fwd.mu.Unlock()
	for _, acct := range lost {
		if _, err := creds.ProjectTo(creds.WithAccount(ctx, acct), src, creds.StoreFor(d.o.Dir, a, acct)); err != nil {
			d.log.Info("a login that was forwarded isn't there now", "harness", name, "account", acct)
		}
	}
}

// usesForwarded: the login a harness's agents here get is another
// computer's, as this machine has none.
func (d *Daemon) usesForwarded(name string) bool {
	if d.loginCheck == nil || !d.forwards() && !d.hasForwarded(name) {
		return false
	}
	m, ok := d.loginCheck.Meta(name)
	return ok && m.Via != ""
}

// refillKeys asks again for the API keys that agents here use and another
// computer keeps: one may have changed.
func (d *Daemon) refillKeys(ctx context.Context) {
	d.refill.Lock()
	defer d.refill.Unlock()
	specs := d.local()
	copies, err := creds.KeyCopies(d.o.Dir, creds.KeyFiles(specs))
	if err != nil {
		return
	}
	pr := &creds.Projector{Home: d.o.Dir, Ask: d.askKey}
	for _, s := range specs {
		if s.Auth.APIKey == nil || s.Auth.APIKey.OnMachine() == "" {
			continue
		}
		a, ok := harness.Get(s.Harness)
		i := slices.IndexFunc(copies, func(c creds.KeyCopy) bool { return creds.OwnKeyCopy(c, s) && !strings.HasSuffix(c.File, ".header") })
		if !ok || i < 0 {
			continue // its start asks
		}
		if err := pr.FillKey(ctx, s, copies[i].File); err != nil && !errors.Is(err, creds.ErrAway) {
			d.log.Warn("asking for an agent's API key", "agent", s.Name, "harness", a.Info().Name, "error", err.Error())
		}
	}
}

// lateLogin is how long after a login was handed over (forwarded's Ask, or
// askKey) it has landed here for certain: what was asked for only writes it
// to a file.
const lateLogin = 3 * time.Second

// keepForwarded refills the keys now and then, and deletes the logins from
// another computer that no agent here uses any more.
func (d *Daemon) keepForwarded(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.refillKeys(ctx)
			d.unusedForwarded()
		case <-d.unused:
			// Also lateLogin after every login handed over: one asked for
			// while its agent was still here lands after the look that
			// the agent's going brought.
			d.unusedForwarded()
		}
	}
}

// lookAtUnused has keepForwarded look for logins nobody uses.
func (d *Daemon) lookAtUnused() {
	select {
	case d.unused <- struct{}{}:
	default:
	}
}

// unusedForwarded deletes the forwarded logins of harnesses (and accounts)
// no agent here has.
func (d *Daemon) unusedForwarded() {
	if len(d.Broker.SpecErrors()) > 0 || d.meshError() != "" {
		return // who uses what isn't known now
	}
	off := d.notAllowed()
	d.dropForwarded(func(c creds.ForwardedCopy) bool { return off(c) || !d.usesLogin(c.Harness) })
	d.dropMachine()
}

// dropMachine deletes the copies of this machine's own logins that no agent
// in this space uses any more.
func (d *Daemon) dropMachine() {
	if !d.space() {
		return
	}
	live, _ := d.Live(d.ctx)
	for _, a := range harness.All() {
		name := a.Info().Name
		if !slices.ContainsFunc(d.local(), func(s *spec.Spec) bool {
			return s.LoginName() == creds.OfMachine(name) || keyCopyInUse(live[s.Address()], false)
		}) {
			if err := creds.DropMachine(d.o.Dir, name); err != nil {
				d.log.Warn("deleting a copy of this machine's own login", "harness", name, "error", err.Error())
			}
		}
	}
}

// notAllowed is which copies are of a computer that says it doesn't forward
// its logins here.
func (d *Daemon) notAllowed() func(creds.ForwardedCopy) bool {
	d.fwd.mu.Lock()
	from := maps.Clone(d.fwd.from)
	d.fwd.mu.Unlock()
	return func(c creds.ForwardedCopy) bool {
		on, said := from[c.Via]
		return said && !on
	}
}

// usesLogin reports whether an agent here has a use for a login of harness:
// its settings do, or what runs now was started before they changed.
func (d *Daemon) usesLogin(name string) bool {
	live, _ := d.Live(d.ctx)
	return slices.ContainsFunc(d.local(), func(s *spec.Spec) bool {
		return s.LoginName() == name && s.Auth.Mode != spec.AuthAPIKey || keyCopyInUse(live[s.Address()], false)
	})
}

func (d *Daemon) dropForwarded(drop func(creds.ForwardedCopy) bool) int {
	gone, err := creds.DropForwarded(d.o.Dir, drop)
	d.fwd.mu.Lock()
	for _, c := range gone {
		if c.Account != "" {
			if d.fwd.lost == nil {
				d.fwd.lost = map[string][]string{}
			}
			d.fwd.lost[c.Harness] = append(d.fwd.lost[c.Harness], c.Account)
		}
	}
	d.fwd.mu.Unlock()
	for _, c := range gone {
		d.log.Info("deleted a forwarded login", "harness", c.Harness, "account", c.Account, "from", c.Via)
	}
	if err != nil {
		d.log.Warn("deleting forwarded logins", "error", err.Error())
	}
	if len(gone) > 0 {
		go d.loginChanged()
	}
	return len(gone)
}

// withForwarded adds, to the models a harness has with its own login on a
// machine we dial, those it has with ours when we forward it there.
func (d *Daemon) withForwarded(ctx context.Context, p control.ModelsParams, r control.ModelsResult, err error) (control.ModelsResult, error) {
	h := d.Broker.Mesh().Host(p.Host)
	if h == nil || !h.ForwardLogin {
		return r, err
	}
	mine := func(ls []control.HarnessLogin) bool {
		return slices.ContainsFunc(ls, func(l control.HarnessLogin) bool { return l.Harness == p.Harness && l.Here })
	}
	var mi control.MachineInfo
	if !mine(d.hostLogins(ctx)) || d.control(ctx, p.Host, "machine", control.MachineParams{}, &mi) != nil || mine(mi.Logins) && h.RemoteSpaceID() == "" {
		return r, err
	}
	ours, oerr := d.Models(ctx, control.ModelsParams{Harness: p.Harness})
	if oerr != nil {
		return r, err
	}
	for _, m := range r.Models {
		if !slices.ContainsFunc(ours.Models, func(o control.ModelInfo) bool { return o.ID == m.ID }) {
			ours.Models = append(ours.Models, m)
		}
	}
	return ours, nil
}
