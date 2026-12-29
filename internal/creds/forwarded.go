package creds

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

// A machine with no login of its own for a harness uses the one of the
// computer that dials it, when the user allows that there
// (hosts.<this>.forward_login). It's a copy of the access token or the key,
// kept as this machine's own projected login is, for the proxy that swaps it
// in. The refresh token stays where the login is: two machines renewing one
// login would sign the user out. A copy that ends is asked for again before
// it does.

// ErrAway: the computer whose login it is isn't linked now.
var ErrAway = errors.New("the computer whose login this is isn't connected")

// Forwarded is the login of a harness on the computer that dials this one.
// While that's away it's the copy projected here, as it is.
type Forwarded struct {
	Home    string
	Adapter harness.Adapter
	// Ask asks for the login (of account, for a harness with several), or
	// with list for the list of accounts. Its error is ErrAway when nobody
	// was there to answer.
	Ask func(ctx context.Context, account string, list bool) (Login, []Meta, error)
	// Withdrawn reports whether computer said that it lends its logins no
	// more: a copy of one that's still here, about to be deleted, isn't used.
	Withdrawn func(computer string) bool
}

func (f Forwarded) usable(m Meta) bool {
	return m.Via != "" && (f.Withdrawn == nil || !f.Withdrawn(m.Via))
}

func (f Forwarded) Login(ctx context.Context) (Login, error) {
	acct := AccountOf(ctx)
	l, _, err := f.Ask(ctx, acct, false)
	if err == nil {
		return l, nil
	}
	if errors.Is(err, ErrAway) {
		if l, ok := f.copy(StoreFor(f.Home, f.Adapter, acct)); ok {
			return l, nil
		}
	}
	return Login{}, fmt.Errorf("%w: none forwarded either (%w)", ErrNoLogin, err)
}

// copy is the forwarded login that's here.
func (f Forwarded) copy(st Store) (Login, bool) {
	m, ok, err := ReadMetaAt(st)
	if err != nil || !ok || !f.usable(m) {
		return Login{}, false
	}
	b, err := sys.ReadAtomic(st.Token)
	defer clear(b)
	return Login{AccessToken: string(b), Meta: m}, err == nil && len(b) > 0
}

// Accounts lists the accounts that computer has a login of.
func (f Forwarded) Accounts(ctx context.Context) ([]Meta, error) {
	if h := f.Adapter.Auth().Host; h == nil || h.Accounts == nil {
		return nil, ErrNoAccounts
	}
	_, ms, err := f.Ask(ctx, "", true)
	if err == nil {
		return ms, nil
	}
	// It's away, or can't say now (its store is locked): those here go on. One
	// that has none any more says so, with an empty list.
	if !errors.Is(err, context.Canceled) {
		for _, st := range accountStores(StoreOf(f.Home, f.Adapter)) {
			if m, ok, err := ReadMetaAt(st); err == nil && ok && f.usable(m) {
				ms = append(ms, m)
			}
		}
		if len(ms) > 0 {
			return ms, nil
		}
	}
	return nil, fmt.Errorf("%w: none forwarded either (%w)", ErrNoLogin, err)
}

// ForwardedMeta is m, a login's non-secret fields here, as another machine
// gets them: without where on this one it was found.
func ForwardedMeta(m Meta) Meta {
	m.From, m.Env, m.Item, m.Via = "", "", "", ""
	return m
}

// ForwardedCopy is a forwarded login projected here.
type ForwardedCopy struct {
	Harness, Account string
	Via              string // the computer it's from
	Expires          time.Time
	store            Store
}

// ForwardedCopies are the forwarded logins projected here.
func ForwardedCopies(home string) []ForwardedCopy {
	var out []ForwardedCopy
	for _, a := range harness.All() {
		if a.Auth().Host == nil {
			continue
		}
		base := StoreOf(home, a)
		for _, st := range append([]Store{base}, accountStores(base)...) {
			if m, ok, err := ReadMetaAt(st); err == nil && ok && m.Via != "" {
				out = append(out, ForwardedCopy{Harness: a.Info().Name, Account: st.Account, Via: m.Via, Expires: m.Expires(), store: st})
			}
		}
	}
	return out
}

// DropForwarded deletes the forwarded logins here that drop says, and
// returns them.
func DropForwarded(home string, drop func(ForwardedCopy) bool) ([]ForwardedCopy, error) {
	var gone []ForwardedCopy
	var errs []error
	for _, c := range ForwardedCopies(home) {
		if !drop(c) {
			continue
		}
		if err := c.store.drop(); err != nil {
			errs = append(errs, err)
		} else {
			gone = append(gone, c)
		}
	}
	return gone, errors.Join(errs...)
}

// drop deletes the login projected in st.
func (st Store) drop() error {
	errs := []error{emptyHeader(st.Token)}
	for _, p := range []string{st.Token, st.Meta} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// noSecret stands in a header file for a secret that was deleted, so that the
// next one goes to the same place: the VM that has the file runs on, and only
// an agent's start knows its format (writeHeader).
const noSecret = "agentyard-has-none-now"

// emptyHeader takes the secret in file out of the header file beside it.
func emptyHeader(file string) error {
	head, err := os.ReadFile(file + headerSuffix)
	defer clear(head)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	old, oerr := os.ReadFile(file)
	defer clear(old)
	secret := strings.TrimSpace(string(old))
	if strings.Contains(string(head), noSecret) {
		return nil
	}
	if err != nil || oerr != nil || secret == "" || !strings.Contains(string(head), secret) {
		return os.Remove(file + headerSuffix)
	}
	return sys.WriteAtomic(file+headerSuffix, []byte(strings.Replace(string(head), secret, noSecret, 1)), 0o600)
}

// rewriteHeader has the header file beside a secret's (writeHeader) hold the
// new one, which is about to replace what's in file.
func rewriteHeader(file, secret string) error {
	old, _ := os.ReadFile(file)
	defer clear(old)
	was := strings.TrimSpace(string(old))
	if was == "" {
		was = noSecret // it was deleted (emptyHeader)
	}
	head, err := os.ReadFile(file + headerSuffix)
	defer clear(head)
	if err != nil || was == strings.TrimSpace(secret) || !strings.Contains(string(head), was) {
		return nil
	}
	return sys.WriteAtomic(file+headerSuffix, []byte(strings.Replace(string(head), was, strings.TrimSpace(secret), 1)), 0o600)
}
