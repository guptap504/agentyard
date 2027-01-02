package daemon

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/signin"
)

// loginCache keeps the logins that hostLogins found for a minute, so the
// forms can ask on every open without reading every login (and asking a
// service about one) each time. That there's none is kept only a moment: who
// reads that in a form signs in there and opens it again.
type loginCache struct {
	mu   sync.Mutex
	seen map[string]seenLogin // by harness
}

type seenLogin struct {
	at time.Time
	l  control.HarnessLogin
}

const foundFor, missingFor = time.Minute, 3 * time.Second

func (s seenLogin) old(now time.Time) bool {
	if s.l.Here {
		return now.Sub(s.at) >= foundFor
	}
	return now.Sub(s.at) >= missingFor
}

// hostLogins says, for every harness whose host login agents reuse,
// whether this machine has one: what the start would reuse, never a
// secret. A harness that keeps a login per provider lists the
// ones it has. more are others to say it for: those that another machine has
// and this one doesn't, whose agents there may use a login of here.
func (d *Daemon) hostLogins(ctx context.Context, more ...harness.Offer) []control.HarnessLogin {
	d.hostLogin.mu.Lock()
	defer d.hostLogin.mu.Unlock()
	if d.hostLogin.seen == nil {
		d.hostLogin.seen = map[string]seenLogin{}
	}
	out, all := []control.HarnessLogin{}, harness.All()
	for _, o := range more {
		if a, ok := harness.Get(o.Name); ok && harness.Shelved(o.Name) {
			all = append(all, a)
		}
	}
	for _, a := range all {
		h, src := a.Auth().Host, d.ownLogin(a.Info().Name)
		if h == nil || src == nil {
			continue
		}
		s, ok := d.hostLogin.seen[a.Info().Name]
		if !ok || s.old(time.Now()) {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			s = seenLogin{at: time.Now()}
			if d.space() {
				// Its owner's: whether there's one, and no more.
				s.l = control.HarnessLogin{Harness: a.Info().Name, Optional: h.Optional, Detail: "none on this machine"}
				if _, err := d.here(a).Login(cctx); err == nil {
					s.l.Here, s.l.Detail = true, "its owner's: used only by an agent whose settings say so"
				}
			} else {
				s.l = loginOf(cctx, a, h, src)
			}
			cancel()
			d.hostLogin.seen[a.Info().Name] = s
		}
		out = append(out, s.l)
	}
	return out
}

func loginOf(ctx context.Context, a harness.Adapter, h *harness.HostLogin, src creds.Source) control.HarnessLogin {
	l := control.HarnessLogin{Harness: a.Info().Name, Optional: h.Optional}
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
			var each, not, why []string
			for _, m := range ms {
				if d, w := describe(m), m.Unusable(); w != "" {
					not, why = append(not, d), append(why, d+" ("+w+")")
				} else if !slices.Contains(each, d) {
					each = append(each, d)
				}
			}
			const most = 5
			if n := len(not) - most; n > 0 {
				rest := fmt.Sprintf("%d more", n)
				not, why = append(not[:most], rest), append(why[:most], rest)
			}
			if len(why) > 0 {
				l.More = "not reused: " + strings.Join(why, "; ")
			}
			if len(each) == 0 {
				l.Detail = "its " + a.Info().Short + " logins can't be reused by agents"
				return l
			}
			l.Here, l.Detail = true, "reused: "+strings.Join(each, "; ")
			if len(not) > 0 {
				l.Detail += "; not reused: " + strings.Join(not, ", ")
			}
			return l
		case err == nil, errors.Is(err, creds.ErrNoLogin):
			l.Detail, l.More = noLogin(a, err)
			return l
		case !errors.Is(err, creds.ErrNoAccounts):
			l.Detail, l.More = noLogin(a, err)
			return l
		}
	}
	lg, err := src.Login(ctx)
	if err != nil {
		l.Detail, l.More = noLogin(a, err)
		return l
	}
	l.Here, l.Detail = true, "reused: "+describe(lg.Meta)
	return l
}

// noLogin says there's no login to reuse and, apart from it, where it was
// looked for.
func noLogin(a harness.Adapter, err error) (detail, more string) {
	if err != nil && err.Error() != creds.ErrNoLogin.Error() {
		more = strings.TrimPrefix(err.Error(), creds.ErrNoLogin.Error()+": ")
	}
	if ps := harness.PlacesOf(err); len(ps) > 0 {
		more = "looked in: " + strings.Join(signin.Group(ps, "", runtime.GOOS), "; ")
	}
	switch {
	case errors.Is(err, harness.ErrNotReusable):
		return "its " + a.Info().Short + " login can't be reused by agents", more
	case err != nil && !errors.Is(err, creds.ErrNoLogin): // it may be there
		return "its " + a.Info().Short + " login couldn't be read", more
	}
	detail = "no " + a.Info().Short + " login to reuse yet"
	if t := a.Auth().Host.Text.Optional; t != "" {
		detail += ": " + t
	}
	return detail, more
}
