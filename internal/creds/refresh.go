package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

// HostRunner runs a host command (sys.CommandContext: no window on Windows). Its error says
// only how the command exited; stderr isn't included.
func HostRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return sys.CommandContext(ctx, name, args...).Output()
}

// Status is what one refresh check found.
type Status struct {
	Expires   time.Time // the projected token's expiry
	LoginEnds time.Time // the host login's hard end (refreshTokenExpiresAt)
	Refreshed bool      // the token file was rewritten from a newer host login
	Via       string    // the machine that forwarded it ("": this one's own)
	// Stale: the projected token is close to expiring and the host login
	// holds nothing newer, because nobody has used the host harness since
	// its last refresh. agentyard asks the user to run it once (§11
	// decision 6); it never refreshes the host login itself.
	Stale bool
	// LoginEnding: the host login itself ends within LoginWarn.
	LoginEnding bool
	// Kind and From are what the projected login is and where on the
	// host it was found (Meta.Kind, Meta.From).
	Kind, From string
	item       bool // it's in a Keychain item (Meta.Item)
	keys       bool // several accounts' (checkAccounts), and one doesn't expire
	// Account is the account this status is of, for a harness with one
	// host login per account ("": its one login, or several accounts'
	// combined: the earliest expiry, stale if any is).
	Account string
}

// Refresher keeps the token file ahead of the token's expiry (§6 "8-hour
// expiry"): near the end it re-reads the host login and, if the host
// harness has refreshed it, rewrites the file. Running agents pick that up
// on their next request.
type Refresher struct {
	Source Source
	Home   string
	// Store is the login's files; nil is the default harness's.
	Store *Store
	// Accounts: with Store nil, check every account of the harness's
	// host logins projected now (AccountsOf: StoreOf's, Store's base),
	// each read with WithAccount, instead of one store.
	Accounts   bool
	AccountsOf *Store
	// Spare says that no agent's model needs an account's login: it's kept
	// fresh, but that nothing renews it isn't the user's to know. nil: each
	// is needed.
	Spare func(account string) bool
	// Margin is how long before expiry to look for a newer token; default
	// 30 min.
	Margin time.Duration
	// Reread has Check read the Source even while the projected token
	// lasts: an agent's start gets the login the host has now, not one the
	// user has since replaced (another account, a new sign-in after the
	// old one was revoked). When the host can't be read, the projected one
	// goes on.
	Reread bool
	// LoginWarn is how long before the login's hard end to warn; default
	// 24 h.
	LoginWarn time.Duration
	Now       func() time.Time
	// Notify is called with every Stale or LoginEnding status (the badge
	// or notification asking the user to run the host harness).
	Notify func(Status)
}

func (r *Refresher) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Refresher) store() Store {
	if r.Store != nil {
		return *r.Store
	}
	return StoreOf(r.Home, harness.Default())
}

func (r *Refresher) margin() time.Duration {
	if r.Margin > 0 {
		return r.Margin
	}
	return 30 * time.Minute
}

// signedInAgain reports whether the file the projected login m came from
// was written since it was projected, or is gone: the host harness
// refreshed it, or the user signed in again, maybe to another account, or
// out (which ends the old token whatever its expiry says).
func signedInAgain(ctx context.Context, st Store, m Meta) bool {
	if m.Via == "" && m.Item != "" {
		at, there, err := itemWritten(ctx, m.Item)
		ours, oerr := os.Stat(st.Token)
		// Its time has whole seconds.
		return err == nil && oerr == nil && (!there || !at.Before(ours.ModTime().Truncate(time.Second)))
	}
	if m.Via != "" || !filepath.IsAbs(m.From) {
		return false // another machine's, or not a file: looking may ask the user
	}
	from, err := os.Stat(m.From)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	ours, oerr := os.Stat(st.Token)
	return err == nil && oerr == nil && !from.ModTime().Before(ours.ModTime())
}

// fileLoginEvery is how often a login that is a file is looked at.
const fileLoginEvery = time.Minute

// Next is when to check again after st: shortly before the token's
// expiry, every 5 minutes while it's stale or err is a failed check's,
// and every minute at most for a login that is a file, for a new sign-in.
func (r *Refresher) Next(st Status, err error) time.Duration {
	if err == nil && st.Stale && st.Via != "" {
		return time.Minute // its user may have signed in again there
	}
	if err != nil || st.Stale || st.Expires.IsZero() {
		return 5 * time.Minute
	}
	wait := max(st.Expires.Sub(r.now())-r.margin(), time.Minute)
	if st.Via == "" && (filepath.IsAbs(st.From) || st.item) {
		wait = min(wait, fileLoginEvery)
	}
	if st.keys { // it may be another one now
		wait = min(wait, 5*time.Minute)
	}
	return wait
}

// Check projects the login if nothing is projected, the projected token
// expires within Margin, or the file it came from has changed. It reads
// the Source only then, since a Keychain read can ask the user.
func (r *Refresher) Check(ctx context.Context) (Status, error) {
	if r.Accounts && r.Store == nil && r.AccountsOf != nil {
		return r.checkAccounts(ctx)
	}
	now := r.now()
	cur, ok, err := ReadMetaAt(r.store())
	if err != nil {
		return Status{}, err
	}
	st := statusOf(cur)
	due := !ok || cur.ExpiresAt == 0 || cur.Expires().Sub(now) < r.margin()
	again := ok && signedInAgain(ctx, r.store(), cur)
	if due || again || r.Reread {
		l, err := r.Source.Login(ctx)
		if err != nil && !due && !errors.Is(err, ErrNoLogin) {
			return st, nil // half written: the next look reads it
		}
		if err != nil && (due || again) {
			if !ok { // one may have landed while this asked, as at an agent's start
				if cur, ok, _ := ReadMetaAt(r.store()); ok {
					st = statusOf(cur)
				}
			}
			return st, err
		}
		replaced := err == nil && !due && l.Expires().Sub(now) >= r.margin() && !r.projected(l)
		// A static key (no expiry) is re-read every time: the host's
		// current one is what's swapped in, and the place it's found may
		// change (a key exported now, a sign-in made since).
		if err == nil && (!ok || again || l.ExpiresAt == 0 || l.ExpiresAt > cur.ExpiresAt || l.Kind != cur.Kind || l.From != cur.From || replaced || r.Reread && !sameFields(l.Meta, cur)) {
			m, err := ProjectTo(ctx, staticSource{l}, r.store())
			if err != nil {
				return st, err
			}
			st = statusOf(m)
			st.Refreshed = true
		}
		st.Stale = !st.Expires.IsZero() && st.Expires.Sub(now) < r.margin()
	}
	warn := r.LoginWarn
	if warn == 0 {
		warn = 24 * time.Hour
	}
	st.LoginEnding = !st.LoginEnds.IsZero() && st.LoginEnds.Sub(now) < warn
	if (st.Stale || st.LoginEnding) && r.Notify != nil {
		r.Notify(st)
	}
	return st, nil
}

// statusOf is what a projected login's meta says of it.
func statusOf(m Meta) Status {
	return Status{Expires: m.Expires(), LoginEnds: m.LoginEnds(), Via: m.Via, Kind: m.Kind, From: m.From, item: m.Item != ""}
}

// sameFields reports whether two logins have the same fields of their
// harness's own: another account, or the same one in another organization,
// hasn't.
func sameFields(a, b Meta) bool {
	x, err := json.Marshal(a.Fields)
	y, err2 := json.Marshal(b.Fields)
	return err == nil && err2 == nil && string(x) == string(y)
}

// projected reports whether l's token is the one projected now.
func (r *Refresher) projected(l Login) bool {
	b, err := sys.ReadAtomic(r.store().Token)
	defer clear(b)
	return err == nil && string(b) == l.AccessToken
}

// Run checks until ctx ends: at the start, then as Next says.
// onErr, if set, gets each failed check.
func (r *Refresher) Run(ctx context.Context, onErr func(error)) {
	for {
		st, err := r.Check(ctx)
		if err != nil && onErr != nil {
			onErr(err)
		}
		t := time.NewTimer(r.Next(st, err))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// checkAccounts checks each projected account (accountStores), and says
// of them all: the earliest expiry, refreshed, stale or ending if any is.
// A failed account doesn't stop the others; the errors are joined. The copy
// of one that the user removed from the host's harness is deleted.
func (r *Refresher) checkAccounts(ctx context.Context) (Status, error) {
	var all Status
	var errs []error
	for _, st := range accountStores(*r.AccountsOf) {
		sub := *r
		sub.Accounts, sub.Store = false, &st
		spare := r.Spare != nil && r.Spare(st.Account)
		if spare {
			sub.Notify = nil
		}
		s, err := sub.Check(WithAccount(ctx, st.Account))
		if errors.Is(err, ErrNoLogin) && r.removed(ctx, st) {
			if err := st.drop(); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if spare {
			all.keys, all.Refreshed = true, all.Refreshed || s.Refreshed
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", st.Account, err))
			continue
		}
		if !s.Expires.IsZero() && (all.Expires.IsZero() || s.Expires.Before(all.Expires)) {
			all.Expires, all.Account = s.Expires, st.Account
		}
		if !s.LoginEnds.IsZero() && (all.LoginEnds.IsZero() || s.LoginEnds.Before(all.LoginEnds)) {
			all.LoginEnds = s.LoginEnds
		}
		all.keys = all.keys || s.Expires.IsZero()
		if s.Stale && (!all.Stale || all.Account == st.Account) {
			all.Via = s.Via
		}
		all.Refreshed = all.Refreshed || s.Refreshed
		all.Stale = all.Stale || s.Stale
		all.LoginEnding = all.LoginEnding || s.LoginEnding
	}
	return all, errors.Join(errs...)
}

// removed reports whether the account st holds a copy of is one the host's
// harness has no login of any more, as its whole list says.
func (r *Refresher) removed(ctx context.Context, st Store) bool {
	m, ok, err := ReadMetaAt(st)
	if err != nil || !ok {
		return false
	}
	src := r.Source
	if fb, ok := src.(Fallback); ok && len(fb) > 0 && m.Via == "" {
		src = fb[0] // this machine's own
	}
	ms, listed, errs := listAccounts(ctx, src)
	return listed && !slices.ContainsFunc(errs, func(err error) bool { return !IsMissing(err) }) &&
		!slices.ContainsFunc(ms, func(m Meta) bool { return m.AuthMethod == st.Account && m.Unusable() == "" })
}

type staticSource struct{ l Login }

func (s staticSource) Login(context.Context) (Login, error) { return s.l, nil }
