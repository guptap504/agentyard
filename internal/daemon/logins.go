package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
)

// loginCache keeps what hostLogins found for a minute, so the forms can
// ask on every open without reading every login (and asking a service
// about one) each time.
type loginCache struct {
	mu   sync.Mutex
	at   time.Time
	list []control.HarnessLogin
}

// hostLogins says, for every harness whose host login agents reuse,
// whether this machine has one: what the start would reuse, never a
// secret. A harness that keeps a login per provider (OpenCode) lists the
// ones it has.
func (d *Daemon) hostLogins(ctx context.Context) []control.HarnessLogin {
	d.hostLogin.mu.Lock()
	defer d.hostLogin.mu.Unlock()
	if d.hostLogin.list != nil && time.Since(d.hostLogin.at) < time.Minute {
		return d.hostLogin.list
	}
	out := []control.HarnessLogin{}
	for _, a := range harness.All() {
		h, src := a.Auth().Host, d.own[a.Info().Name]
		if h == nil || src == nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out = append(out, loginOf(cctx, a, h, src))
		cancel()
	}
	d.hostLogin.at, d.hostLogin.list = time.Now(), out
	return out
}

func loginOf(ctx context.Context, a harness.Adapter, h *harness.HostLogin, src creds.Source) control.HarnessLogin {
	l := control.HarnessLogin{Harness: a.Info().Name}
	describe := func(m creds.Meta) string {
		s := h.Text.Reusing
		if h.Describe != nil {
			s = h.Describe(m)
		}
		if m.From != "" {
			s += " (" + m.From + ")"
		}
		return strings.TrimPrefix(s, "reusing the host ")
	}
	if h.Accounts != nil {
		ms, err := creds.AccountsOf(ctx, src)
		switch {
		case err == nil && len(ms) > 0:
			var each []string
			for _, m := range ms {
				if d := describe(m); !slices.Contains(each, d) {
					each = append(each, d)
				}
			}
			l.Here, l.Detail = true, "reused: "+strings.Join(each, "; ")
			return l
		case err == nil, errors.Is(err, creds.ErrNoLogin):
			l.Detail = noLogin(a, err)
			return l
		case !errors.Is(err, creds.ErrNoAccounts):
			l.Detail = err.Error()
			return l
		}
	}
	lg, err := src.Login(ctx)
	if err != nil {
		l.Detail = noLogin(a, err)
		return l
	}
	l.Here, l.Detail = true, "reused: "+describe(lg.Meta)
	return l
}

// noLogin says there's no login to reuse, and how the agent gets one.
func noLogin(a harness.Adapter, err error) string {
	s := "no " + a.Info().Short + " login to reuse yet"
	if err != nil && !errors.Is(err, creds.ErrNoLogin) {
		return s + ": " + err.Error()
	}
	if err != nil && err.Error() != creds.ErrNoLogin.Error() {
		s += " (" + strings.TrimPrefix(err.Error(), creds.ErrNoLogin.Error()+": ") + ")"
	}
	return s + ": sign in with " + a.Info().Binary + " on that machine, or the agent signs in once in its window"
}
