package creds

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// Projector writes the host-only files a spawn plan binds with
// --secret-file, before the harness makes its first request.
type Projector struct {
	Home string
	// Sources are the host logins, by harness, for auth reuse.
	Sources map[string]Source
	Source  func(name string) Source // instead of Sources, for ones that change
	Run     Runner                   // for keychain: API key refs
	// Ask asks machine, a computer that dials this one, for the key it
	// keeps for an agent's harness (machine: refs); ErrAway when it isn't
	// connected.
	Ask    func(ctx context.Context, machine, agent, harness string) ([]byte, error)
	Getenv func(string) string
	Now    func() time.Time // default time.Now
}

func (pr *Projector) now() time.Time {
	if pr.Now != nil {
		return pr.Now()
	}
	return time.Now()
}

// ExpiryText says when a token expires, relative to now and on the clock:
// "expires in 34 min (00:49)", "expires in 9 h 5 min (Dec 19 00:49)" when
// it isn't today, "expired 3 min ago (00:12)".
func ExpiryText(expires, now time.Time) string {
	at := expires.Local()
	clock := at.Format("15:04")
	if y, m, d := at.Date(); y != now.Local().Year() || m != now.Local().Month() || d != now.Local().Day() {
		clock = at.Format("Jan 2 15:04")
	}
	left := expires.Sub(now)
	if left < 0 {
		return "expired " + span(-left) + " ago (" + clock + ")"
	}
	return "expires in " + span(left) + " (" + clock + ")"
}

// span is a rough duration: "under a minute", "34 min", "9 h 5 min", "3 days".
func span(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		h, m := int(d.Hours()), int(d.Minutes())%60
		if m == 0 {
			return fmt.Sprintf("%d h", h)
		}
		return fmt.Sprintf("%d h %d min", h, m)
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

// Ensure writes every credential file p binds: the reused host login's
// access token (projected afresh if missing or near expiry), or the API
// key mesh.yaml names. An Extra login it can't have now is marked Absent
// instead: the agent goes on without it.
//
// It reports to progress.From(ctx) which kind of credential the agent gets
// and when it expires: never a token, a key or any part of one.
func (pr *Projector) Ensure(ctx context.Context, s *spec.Spec, p *spec.Plan) error {
	rep := progress.From(ctx)
	rep.Begin(progress.StepCreds)
	if len(p.Credentials) == 0 {
		if t := loginText(s.Harness); t != "" && p.AuthMode == spec.AuthLogin {
			msg := t
			if p.AuthNote != "" {
				msg += " (" + p.AuthNote + ")"
			}
			rep.Skip(progress.StepCreds, msg, map[string]any{"kind": "login"})
		} else {
			rep.Skip(progress.StepCreds, "no credentials to project", nil)
		}
	}
	var got []reusedLogin
	for i, c := range p.Credentials {
		hosts := strings.Join(c.Hosts, ", ")
		switch {
		case s.Auth.Mode == spec.AuthAPIKey && s.Auth.APIKey != nil:
			at := s.Auth.APIKey.OnMachine()
			from := "from config (" + s.Auth.APIKey.String() + ")"
			switch err := pr.FillKey(ctx, s, c.File); {
			case at != "" && errors.Is(err, ErrAway) && isCopy(pr.Home, c.File):
				from = "kept on " + at + " (the copy from before: it isn't connected now)"
			case at != "" && errors.Is(err, ErrAway):
				return fmt.Errorf("this agent's API key is kept on %s, which isn't connected now: start it once %s is back", at, at)
			case err != nil:
				return fmt.Errorf("auth %s: %w", s.Auth.APIKey, err)
			case at != "":
				from = "kept on " + at
			}
			rep.OK(progress.StepCreds, fmt.Sprintf("API key %s, swapped in on egress to %s", from, hosts),
				map[string]any{"kind": "api_key", "ref": s.Auth.APIKey.String(), "hosts": c.Hosts})
		case pr.hostLogin(c) != "":
			l, err := pr.reuse(ctx, pr.hostLogin(c), c)
			if c.Extra && err == nil && !l.st.Expires.IsZero() && !l.st.Expires.After(pr.now()) {
				err = errors.New("it " + ExpiryText(l.st.Expires, pr.now()) + ", and nothing has renewed it since")
			}
			if c.Extra && err != nil {
				p.Credentials[i].Absent = true
				rep.Info(progress.StepCreds, "going on without the "+cmp.Or(c.Login, c.Account)+": "+err.Error(), map[string]any{"kind": "host_login", "account": c.Account})
				continue
			}
			if err != nil {
				return err
			}
			got = append(got, l)
		default:
			return fmt.Errorf("don't know how to fill credential %s (%s)", c.Env, c.File)
		}
		if err := writeHeader(c); err != nil {
			return err
		}
		if c.Warn != "" {
			rep.Warn(progress.StepCreds, c.Warn, map[string]any{"kind": "paths", "hosts": c.Hosts})
		}
	}
	pr.told(rep, got)
	if len(got) > 0 && p.AuthNote != "" && config.SpaceID(pr.Home) == "" {
		rep.Info(progress.StepCreds, p.AuthNote, nil)
	}
	return nil
}

// FillKey writes the API key of s's agent to file, for the proxy that swaps
// it in.
func (pr *Projector) FillKey(ctx context.Context, s *spec.Spec, file string) error {
	ref := *s.Auth.APIKey
	var key []byte
	var err error
	if at := ref.OnMachine(); at != "" {
		if pr.Ask == nil {
			return errors.New("only the daemon can ask " + at + " for it")
		}
		key, err = pr.Ask(ctx, at, s.Name, s.Harness)
	} else {
		key, err = pr.Resolve(ctx, ref)
	}
	defer clear(key)
	if err != nil {
		return err
	}
	return aloneWithKeys(pr.Home, func() error {
		if err := noteKeyCopy(pr.Home, file, ref); err != nil {
			return err
		}
		if err := rewriteHeader(file, string(key)); err != nil {
			return err
		}
		return sys.WriteAtomic(file, key, 0o600)
	})
}

// writeHeader writes a Header credential's header value (its secret as
// HeaderFormat says) beside the secret, for smolvm to set as is.
func writeHeader(c spec.Credential) error {
	if c.Header == "" {
		return nil
	}
	secret, err := os.ReadFile(c.File)
	if err != nil {
		return err
	}
	defer clear(secret)
	f := c.HeaderFormat
	if f == "" {
		f = "%s"
	}
	v := []byte(fmt.Sprintf(f, strings.TrimSpace(string(secret))))
	defer clear(v)
	return sys.WriteAtomic(c.HeaderFile(), v, 0o600)
}

// loginText is what a harness's login mode says ("" for the generic
// message).
func loginText(name string) string {
	if a, ok := harness.Get(name); ok && a.Auth().Host != nil {
		return a.Auth().Host.Text.Login
	}
	return ""
}

// hostLogin is the source (by its name in Sources) whose projected login
// file c binds (its account's, for a harness with one per account; "": none).
func (pr *Projector) hostLogin(c spec.Credential) string {
	if c.Account != "" && !ValidAccount(c.Account) {
		return ""
	}
	for _, a := range harness.All() {
		if a.Auth().Host == nil {
			continue
		}
		for _, name := range []string{a.Info().Name, OfMachine(a.Info().Name)} {
			if acct, ok := accountOf(StoreNamed(pr.Home, name), c.File); ok && acct == c.Account {
				return name
			}
		}
	}
	return ""
}

// reusedLogin is a host login a start has.
type reusedLogin struct {
	a      harness.Adapter
	c      spec.Credential
	st     Status
	what   string // "reusing the host …'s … sign-in"
	detail map[string]any
}

// reuse projects a harness's host login for credential c.
func (pr *Projector) reuse(ctx context.Context, name string, c spec.Credential) (reusedLogin, error) {
	a, _ := AdapterOf(name)
	h := a.Auth().Host
	t := h.Text
	src := sourceOf(pr.Source, pr.Sources, name)
	if src == nil {
		return reusedLogin{}, fmt.Errorf(t.NoSource, ErrNoLogin)
	}
	r := RefresherNamed(name, src, pr.Home)
	r.Now, r.Reread = pr.Now, true
	if c.Account != "" {
		st := StoreAt(c.File, c.Account)
		st.Harness = a.Info().Name
		r.Store, r.Accounts = &st, false
		ctx = WithAccount(ctx, c.Account)
	}
	st, err := r.Check(ctx)
	if err != nil {
		// One that's there and can't be read now (a locked store): the copy
		// from before goes on.
		if _, ok, merr := ReadMetaAt(r.store()); IsMissing(err) || merr != nil || !ok {
			return reusedLogin{}, fmt.Errorf(t.NoReuse, err)
		}
		progress.From(ctx).Info(progress.StepCreds, "going on with the login as it was: "+err.Error(), nil)
	}
	msg := t.Reusing
	detail := map[string]any{"kind": "host_login", "hosts": c.Hosts, "refreshed": st.Refreshed}
	maps.Copy(detail, h.Detail)
	if st.Kind != harness.KindOAuth || st.From != "" {
		// Which of the host harness's logins it is, and where it was
		// found: never any of its value.
		msg += ": its " + harness.KindText(st.Kind)
		if st.From != "" {
			msg += " (" + st.From + ")"
		}
		detail["login"], detail["from"] = harness.KindText(st.Kind), st.From
	}
	if c.Account != "" {
		detail["account"] = c.Account
		if m, ok, err := ReadMetaAt(*r.Store); err == nil && ok && h.Describe != nil {
			// Which of the host's logins it is: never a secret.
			msg = h.Describe(m)
		}
	}
	if st.Via != "" {
		detail["kind"], detail["via"] = "forwarded_login", st.Via
	}
	if !st.Expires.IsZero() {
		detail["expires"] = st.Expires.UTC().Format(time.RFC3339)
	}
	return reusedLogin{a: a, c: c, st: st, what: msg, detail: detail}, nil
}

// told says which logins the agent gets and how long they last: those of one
// computer in one line.
func (pr *Projector) told(rep *progress.Reporter, got []reusedLogin) {
	var from []string
	for _, l := range got {
		if !slices.Contains(from, l.st.Via) {
			from = append(from, l.st.Via)
		}
	}
	for _, via := range from {
		var what, hosts, accounts, lasts []string
		var detail map[string]any
		refreshed := false
		of := slices.DeleteFunc(slices.Clone(got), func(l reusedLogin) bool { return l.st.Via != via })
		for _, l := range of {
			t := l.a.Auth().Host.Text
			what = append(what, l.what)
			for _, h := range l.c.Hosts {
				if !slices.Contains(hosts, h) {
					hosts = append(hosts, h)
				}
			}
			if l.c.Account != "" {
				accounts = append(accounts, l.c.Account)
			}
			refreshed = refreshed || l.st.Refreshed
			if detail == nil {
				detail = l.detail
			}
			if l.st.Expires.IsZero() {
				continue
			}
			renew := t.Renew
			if via != "" {
				// "reusing the host …" is about a login of this machine's.
				renew = "renewed from " + via + " while it's connected"
			}
			which := ""
			if len(of) > 1 {
				which = "the " + cmp.Or(l.c.Login, l.c.Account) + " "
			}
			lasts = append(lasts, which+ExpiryText(l.st.Expires, pr.now())+"; "+renew)
		}
		msg := together(what)
		detail["hosts"], detail["refreshed"] = hosts, refreshed
		if len(accounts) > 1 {
			detail["accounts"] = accounts
		}
		if via != "" {
			msg = ViaText(msg, via)
		} else if refreshed {
			msg += ", just re-read from the host"
		}
		msg += "; swapped in on egress to " + strings.Join(hosts, ", ")
		rep.OK(progress.StepCreds, strings.Join(append([]string{msg}, lasts...), "; "), detail)
	}
	for _, l := range got {
		t, st := l.a.Auth().Host.Text, l.st
		expired := t.StaleIfExpired && !st.Expires.IsZero() && !st.Expires.After(pr.now())
		switch {
		case st.LoginEnding && t.Ending != "":
			rep.Info(progress.StepCreds, fmt.Sprintf(t.Ending, st.LoginEnds.Local().Format("Jan 2 15:04")), nil)
		case !st.Stale && !expired || l.c.Extra:
		case st.Via != "":
			rep.Info(progress.StepCreds, NoticeVia(l.a, st, pr.now()), nil)
		default:
			rep.Info(progress.StepCreds, t.Stale, nil)
		}
	}
}

// together is several "reusing the host X's …" in one sentence.
func together(what []string) string {
	const of = "'s "
	out := what[0]
	i := strings.Index(out, of)
	for n, w := range what[1:] {
		if i >= 0 && strings.HasPrefix(w, out[:i+len(of)]) {
			w = w[i+len(of):]
		}
		if n == len(what)-2 {
			out += " and " + w
		} else {
			out += ", " + w
		}
	}
	return out
}

// Resolve reads the secret a mesh.yaml reference names on this machine.
func (pr *Projector) Resolve(ctx context.Context, ref config.SecretRef) ([]byte, error) {
	var b []byte
	switch ref.Scheme {
	case "env":
		getenv := pr.Getenv
		if getenv == nil {
			getenv = os.Getenv
		}
		b = []byte(getenv(ref.Name))
	case "file":
		path := ref.Name
		if strings.HasPrefix(path, "~") { // as mesh.yaml's paths: ~/… is under your home
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			if path, err = config.ExpandPath(path, home); err != nil {
				return nil, err
			}
		}
		var err error
		if b, err = os.ReadFile(path); err != nil {
			return nil, err
		}
	case "keychain":
		svc, acct, _ := strings.Cut(ref.Name, "/")
		args := []string{"find-generic-password", "-s", svc, "-w"}
		if acct != "" {
			args = append(args, "-a", acct)
		}
		run := pr.Run
		if run == nil {
			run = HostRunner
		}
		var err error
		if b, err = run(ctx, "security", args...); err != nil {
			return nil, fmt.Errorf("Keychain item %q: %v", ref.Name, err)
		}
	default:
		return nil, fmt.Errorf("unknown secret scheme %q", ref.Scheme)
	}
	key := []byte(strings.TrimSpace(string(b)))
	clear(b)
	if len(key) == 0 {
		return nil, fmt.Errorf("the secret is empty")
	}
	return key, nil
}
