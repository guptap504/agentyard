package creds

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// RefresherFor is the refresher of a harness's host login: its store, and
// its margin (Host.Margin; 0 is the default).
func RefresherFor(a harness.Adapter, src Source, home string) *Refresher {
	return RefresherNamed(a.Info().Name, src, home)
}

// RefresherNamed is RefresherFor by a source's name (OfMachine).
func RefresherNamed(name string, src Source, home string) *Refresher {
	a, ok := AdapterOf(name)
	if !ok {
		return &Refresher{Source: src, Home: home, Store: &Store{Harness: name}}
	}
	st := StoreNamed(home, name)
	r := &Refresher{Source: src, Home: home, Store: &st}
	if h := a.Auth().Host; h != nil {
		r.Margin = h.Margin
		if h.ReadAccount != nil { // one login per account: keep each projected one fresh
			r.Store, r.Accounts, r.AccountsOf = nil, true, &st
		}
	}
	return r
}

// Notice is the user-facing notice for a host login that needs the user
// ("" if it doesn't): its hard end nearing, or nothing refreshing it.
func Notice(a harness.Adapter, st Status) string {
	h := a.Auth().Host
	switch {
	case h == nil:
		return ""
	case st.Stale && st.Via != "":
		return NoticeVia(a, st, time.Now())
	case st.LoginEnding && h.Text.NoticeEnds != "":
		return fmt.Sprintf(h.Text.NoticeEnds, st.LoginEnds.Format("Jan 2 15:04"))
	case st.Stale && h.Text.Notice != "":
		return fmt.Sprintf(h.Text.Notice, st.Expires.Local().Format("15:04"))
	}
	return ""
}

// NoticeVia says that a forwarded login ends, or has, and what agents that
// use it wait for.
func NoticeVia(a harness.Adapter, st Status, now time.Time) string {
	is := "the " + a.Info().Short + " login forwarded by " + st.Via + " " + ExpiryText(st.Expires, now)
	if st.Expires.After(now) {
		return is + ": agents here get the next one once " + st.Via + " is connected and has one"
	}
	return is + ": agents here that use it wait for " + st.Via + ", and go on by themselves once it's connected and signed in there"
}

// HostLoginCheck reports whether a harness's host login is fresh
// (spec.HostLogin): for a harness whose default auth depends on it
// (Host.Fresh), whether its token has more than Host.Fresh left. It
// projects the login as it checks, so the token file exists before the
// VM is created, and reads the source at most once a minute (and only
// when the projected token is near its end).
type HostLoginCheck struct {
	Sources map[string]Source        // by harness
	Source  func(name string) Source // instead of Sources, for ones that change
	Home    string
	Now     func() time.Time

	mu    sync.Mutex
	seen  map[string]checked
	metas map[string]metaAt
}

func sourceOf(f func(string) Source, m map[string]Source, name string) Source {
	if f != nil {
		return f(name)
	}
	return m[name]
}

type checked struct {
	at    time.Time
	fresh bool
}

func (c *HostLoginCheck) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Fresh is the spec.HostLogin func.
func (c *HostLoginCheck) Fresh(name string) bool {
	a, ok := AdapterOf(name)
	if !ok || a.Auth().Host == nil || a.Auth().Host.Fresh == 0 {
		return false
	}
	src := sourceOf(c.Source, c.Sources, name)
	if src == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if last, ok := c.seen[name]; ok && now.Sub(last.at) < time.Minute {
		return last.fresh
	}
	r := RefresherNamed(name, src, c.Home)
	r.Now = c.Now
	st, err := r.Check(context.Background())
	fresh := err == nil && (st.Expires.IsZero() || st.Expires.Sub(now) > a.Auth().Host.Fresh)
	if c.seen == nil {
		c.seen = map[string]checked{}
	}
	c.seen[name] = checked{now, fresh}
	return fresh
}

// Meta is the spec.HostMeta func: the non-secret part of the login the
// host harness would use now (what it is and where it was found), so a
// plan gives the agent the matching kind of placeholder. It projects the
// login as it reads it, at most once a minute per harness; ok is false
// when the host has none.
func (c *HostLoginCheck) Meta(name string) (Meta, bool) {
	a, ok := AdapterOf(name)
	if !ok || a.Auth().Host == nil {
		return Meta{}, false
	}
	src := sourceOf(c.Source, c.Sources, name)
	if src == nil {
		return Meta{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if last, ok := c.metas[name]; ok && now.Sub(last.at) < time.Minute {
		return last.m, last.ok
	}
	r := RefresherNamed(name, src, c.Home)
	r.Now = c.Now
	_, err := r.Check(context.Background())
	m, ok, rerr := ReadMetaAt(StoreNamed(c.Home, name))
	// One forwarded from another computer that's signed out is still what
	// agents here have, until that computer has a new one.
	ok = ok && rerr == nil && (err == nil || m.Via != "")
	if c.metas == nil {
		c.metas = map[string]metaAt{}
	}
	c.metas[name] = metaAt{now, m, ok}
	return m, ok
}

type metaAt struct {
	at time.Time
	m  Meta
	ok bool
}

// ProjectedFresh is HostLogin without the Keychain, for the CLI: whether
// the host login the daemon last projected (its meta, beside the token
// file) has more than Host.Fresh left. `agentyard spec` shows the default
// the daemon would pick from that.
func ProjectedFresh(home string, now time.Time) func(harness string) bool {
	return func(name string) bool {
		a, ok := AdapterOf(name)
		if !ok || a.Auth().Host == nil || a.Auth().Host.Fresh == 0 {
			return false
		}
		m, ok, err := ReadMetaAt(StoreNamed(home, name))
		return err == nil && ok && m.Expires().Sub(now) > a.Auth().Host.Fresh
	}
}

// ProjectedMeta reads, for spec.Env.HostMeta, the non-secret part of the
// host login the daemon last projected for a harness (its meta, beside the
// token file): whose it is and when it ends. ok is false when none has
// been projected.
func ProjectedMeta(home string) func(harness string) (Meta, bool) {
	return func(name string) (Meta, bool) {
		a, ok := AdapterOf(name)
		if !ok || a.Auth().Host == nil {
			return Meta{}, false
		}
		m, ok, err := ReadMetaAt(StoreNamed(home, name))
		return m, ok && err == nil
	}
}

// Forget has the next Fresh and Meta look again: the user signed in.
func (c *HostLoginCheck) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen, c.metas = nil, nil
}
