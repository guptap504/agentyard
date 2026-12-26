package creds

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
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
	Run     Runner // for keychain: API key refs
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
// key mesh.yaml names.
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
	for _, c := range p.Credentials {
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
			if err := pr.reuse(ctx, pr.hostLogin(c), c, hosts); err != nil {
				return err
			}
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

// reuse projects a harness's host login for credential c, and says which
// login the agent gets and how long it lasts.
func (pr *Projector) reuse(ctx context.Context, name string, c spec.Credential, hosts string) error {
	a, _ := AdapterOf(name)
	rep := progress.From(ctx)
	h := a.Auth().Host
	t := h.Text
	src := pr.Sources[name]
	if src == nil {
		return fmt.Errorf(t.NoSource, ErrNoLogin)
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
		return fmt.Errorf(t.NoReuse, err)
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
	renew := t.Renew
	switch {
	case st.Via != "":
		// "reusing the host …" is about a login of this machine's.
		msg = ViaText(msg, st.Via)
		renew = "renewed from " + st.Via + " while it's connected"
		detail["kind"], detail["via"] = "forwarded_login", st.Via
	case st.Refreshed:
		msg += ", just re-read from the host"
	}
	msg += "; swapped in on egress to " + hosts
	if !st.Expires.IsZero() {
		msg += "; " + ExpiryText(st.Expires, pr.now()) + "; " + renew
		detail["expires"] = st.Expires.UTC().Format(time.RFC3339)
	}
	rep.OK(progress.StepCreds, msg, detail)
	expired := t.StaleIfExpired && !st.Expires.IsZero() && !st.Expires.After(pr.now())
	switch {
	case st.LoginEnding && t.Ending != "":
		rep.Info(progress.StepCreds, fmt.Sprintf(t.Ending, st.LoginEnds.Local().Format("Jan 2 15:04")), nil)
	case (st.Stale || expired) && st.Via != "":
		rep.Info(progress.StepCreds, NoticeVia(a, st, pr.now()), nil)
	case st.Stale || expired:
		rep.Info(progress.StepCreds, t.Stale, nil)
	}
	return nil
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
