package creds

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// Accounts: a harness whose host keeps several logins (OpenCode: one per
// model provider, each an API key or a sign-in) names the one an agent
// reuses in its Credential.Account. Each account is projected into a
// token file of its own, <Token>.<account> with its Meta beside it, so
// agents on one machine may reuse different ones at once, and the
// harness's refresh loop keeps every projected account fresh.

// StoreFor is the store of one account of a harness's host logins
// (HostLogin.Accounts): <Token>.<account>. An empty account is StoreOf's.
func StoreFor(home string, a harness.Adapter, account string) Store {
	st := StoreOf(home, a)
	if account == "" || st.Token == "" {
		return st
	}
	st.Account = account
	st.Token += "." + account
	st.Meta = st.Token + ".meta.json"
	return st
}

// ValidAccount reports whether an account name can name a token file:
// letters, digits, '-', '_' and inner dots, and none of the names the
// store's own files end with.
func ValidAccount(account string) bool {
	if account == "" || len(account) > 64 || strings.HasPrefix(account, ".") || strings.HasSuffix(account, ".") {
		return false
	}
	for _, r := range account {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return !strings.HasSuffix(account, ".meta.json") && !strings.HasSuffix(account, ".header") && account != "meta.json"
}

// accountStores are the account stores of base (StoreOf's) that hold a
// projected token now.
func accountStores(base Store) []Store {
	if base.Token == "" {
		return nil
	}
	m, _ := filepath.Glob(globEscape(base.Token) + ".*")
	var out []Store
	for _, f := range m {
		acct := strings.TrimPrefix(f, base.Token+".")
		if !ValidAccount(acct) {
			continue
		}
		if fi, err := os.Stat(f); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		st := base
		st.Account, st.Token, st.Meta = acct, f, f+".meta.json"
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b Store) int { return strings.Compare(a.Account, b.Account) })
	return out
}

func globEscape(p string) string {
	return strings.NewReplacer("*", `\*`, "?", `\?`, "[", `\[`).Replace(p)
}

// HoldsLogin reports whether one of ids (swap proxy bindings, named
// after their files) holds a's projected host login, of any account.
func HoldsLogin(ids []string, home string, a harness.Adapter) bool {
	return holds(ids, filepath.Base(StoreOf(home, a).Token))
}

// HoldsNamed is HoldsLogin by a source's name (OfMachine).
func HoldsNamed(ids []string, home, name string) bool {
	return holds(ids, filepath.Base(StoreNamed(home, name).Token))
}

func holds(ids []string, base string) bool {
	for _, id := range ids {
		if id == base || strings.HasPrefix(id, base+".") && ValidAccount(strings.TrimPrefix(id, base+".")) {
			return true
		}
	}
	return false
}

type accountKey struct{}

// WithAccount asks the Source a Login reads for one account of the
// harness's host logins (Credential.Account).
func WithAccount(ctx context.Context, account string) context.Context {
	if account == "" {
		return ctx
	}
	return context.WithValue(ctx, accountKey{}, account)
}

// AccountOf is the account WithAccount asked for ("" for none).
func AccountOf(ctx context.Context) string {
	s, _ := ctx.Value(accountKey{}).(string)
	return s
}

// Lister is a Source that lists the accounts its host logins hold.
type Lister interface {
	Accounts(ctx context.Context) ([]Meta, error)
}

// ErrNoAccounts means a source has no list of accounts (its harness keeps
// one login).
var ErrNoAccounts = errors.New("this login source keeps one login, not one per account")

// AccountsOf lists the accounts src holds. Through a Fallback it's those of
// every source that lists them, in turn: an account that several have is
// there several times, the first one's first.
func AccountsOf(ctx context.Context, src Source) ([]Meta, error) {
	all, listed, errs := listAccounts(ctx, src)
	switch {
	case listed:
		return all, nil
	case len(errs) == 0:
		return nil, ErrNoAccounts
	}
	return nil, errors.Join(errs...)
}

// listAccounts is AccountsOf, with what went wrong in each source that has
// such a list. listed: one could be read.
func listAccounts(ctx context.Context, src Source) (all []Meta, listed bool, errs []error) {
	switch s := src.(type) {
	case Lister:
		ms, err := s.Accounts(ctx)
		switch {
		case err == nil:
			return ms, true, nil
		case errors.Is(err, ErrNoAccounts):
			return nil, false, nil
		}
		return nil, false, []error{err}
	case Fallback:
		for _, sub := range s {
			ms, l, es := listAccounts(ctx, sub)
			all, listed, errs = append(all, ms...), listed || l, append(errs, es...)
		}
	}
	return all, listed, errs
}

// HostLoginsOf is spec.Env.HostLogins from each harness's source: the
// accounts of a harness that keeps one login per account, read on the
// host (non-secret fields only).
func HostLoginsOf(srcs map[string]Source) func(harness string) ([]Meta, error) {
	return func(name string) ([]Meta, error) {
		src := srcs[name]
		if src == nil {
			return nil, fmt.Errorf("%w: no login source for %s", ErrNoLogin, name)
		}
		return AccountsOf(context.Background(), src)
	}
}

// KnownLogins is HostLoginsOf for a daemon, which plans all the time: while
// a source can't be read (another program locked the store), the accounts it
// had are still there, as it last said, or as they're projected in home. An
// agent's plan must not change for that.
func KnownLogins(home string, srcs map[string]Source) func(harness string) ([]Meta, error) {
	return KnownLoginsFrom(home, func(name string) Source { return srcs[name] })
}

// KnownLoginsFrom is KnownLogins of sources that change.
func KnownLoginsFrom(home string, of func(name string) Source) func(harness string) ([]Meta, error) {
	var mu sync.Mutex
	last := map[string][]Meta{}
	return func(name string) ([]Meta, error) {
		src := of(name)
		if src == nil {
			return nil, fmt.Errorf("%w: no login source for %s", ErrNoLogin, name)
		}
		all, listed, errs := listAccounts(context.Background(), src)
		mu.Lock()
		defer mu.Unlock()
		if !slices.ContainsFunc(errs, func(err error) bool { return !IsMissing(err) }) {
			delete(last, name)
			if listed {
				last[name] = slices.Clone(all)
				return all, nil
			}
			if len(errs) == 0 {
				return nil, ErrNoAccounts
			}
			return nil, errors.Join(errs...)
		}
		was, ok := last[name]
		if !ok {
			for _, st := range accountStores(StoreNamed(home, name)) {
				if m, ok, err := ReadMetaAt(st); err == nil && ok && m.AuthMethod == st.Account {
					was = append(was, m)
				}
			}
		}
		for _, m := range was {
			if !slices.ContainsFunc(all, func(o Meta) bool { return o.AuthMethod == m.AuthMethod && o.Via == m.Via }) {
				all = append(all, m)
			}
		}
		if len(all) == 0 {
			return nil, errors.Join(errs...)
		}
		slices.SortStableFunc(all, func(a, b Meta) int { return cmp.Compare(min(len(a.Via), 1), min(len(b.Via), 1)) }) // own first
		return all, nil
	}
}

// accounts lists h's accounts at path, saying when there's no store.
func accounts(h *harness.HostLogin, path string) ([]Meta, error) {
	if h.Accounts == nil {
		return nil, ErrNoAccounts
	}
	return h.Accounts(path) // it says when there's no store: it may look elsewhere ($XDG_DATA_HOME)
}

// readAccount reads the account ctx asks for from h's store at path.
func readAccount(ctx context.Context, h *harness.HostLogin, path string) (Login, bool, error) {
	acct := AccountOf(ctx)
	if h.ReadAccount == nil {
		return Login{}, false, nil
	}
	if acct == "" {
		return Login{}, true, fmt.Errorf("%w: the host keeps one %s login per account, and none was named", ErrNoLogin, h.Token)
	}
	l, err := h.ReadAccount(path, acct)
	return Login{AccessToken: l.AccessToken, Meta: l.LoginMeta}, true, err
}

// Accounts lists the accounts the harness's login file holds.
func (f HostFile) Accounts(context.Context) ([]Meta, error) { return accounts(f.Host, f.Path) }

// Accounts lists the accounts the dev login file holds.
func (f File) Accounts(context.Context) ([]Meta, error) { return accounts(f.Host, f.Path) }

func (s lookedUp) Accounts(ctx context.Context) ([]Meta, error) { return AccountsOf(ctx, s.src) }

// OwnLogins is HostLoginsOf for this account's own logins (Own), read on
// demand: for `agentyard spec`, which has no daemon's sources.
func OwnLogins(getenv func(string) string, goos, userHome string) func(harness string) ([]Meta, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	return func(name string) ([]Meta, error) {
		a, ok := harness.Get(name)
		if !ok || a.Auth().Host == nil || a.Auth().Host.Accounts == nil {
			return nil, ErrNoAccounts
		}
		return AccountsOf(context.Background(), Own(a.Auth().Host, getenv, HostRunner, goos, userHome))
	}
}

// ViaText is a "reusing the host …" text for a login that another machine
// forwards.
func ViaText(text, via string) string {
	return "using " + via + "'s " + strings.TrimPrefix(text, "reusing the host ") + ", forwarded (never a refresh token)"
}

// Reused says which of a's host logins are projected now, one line each:
// which login it is (HostLogin.Describe: provider and kind; else its kind
// and where on the host it was found, never a secret) and when its token
// expires. A harness without Describe whose login says nothing of its
// kind or place has no line (its one login is the status's own line).
func Reused(home string, a harness.Adapter, now time.Time) []string {
	h := a.Auth().Host
	if h == nil {
		return nil
	}
	describe := h.Describe
	if describe == nil {
		describe = func(m Meta) string {
			if m.Kind == harness.KindOAuth && m.From == "" && m.Via == "" {
				return ""
			}
			line := "reusing the host " + a.Info().Label + "'s " + harness.KindText(m.Kind)
			if m.From != "" {
				line += " (" + m.From + ")"
			}
			return line
		}
	}
	stores := []Store{StoreOf(home, a), StoreNamed(home, OfMachine(a.Info().Name))}
	if h.ReadAccount != nil {
		stores = append(accountStores(stores[0]), accountStores(stores[1])...)
	}
	var out []string
	for _, st := range stores {
		m, ok, err := ReadMetaAt(st)
		if err != nil || !ok {
			continue
		}
		line := describe(m)
		if line == "" {
			continue
		}
		if m.Via != "" {
			line = ViaText(line, m.Via)
		}
		if !m.Expires().IsZero() {
			line += ", token " + ExpiryText(m.Expires(), now)
		}
		out = append(out, line)
	}
	return out
}
