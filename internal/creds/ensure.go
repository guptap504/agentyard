package creds

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// Projector writes the host-only files a spawn plan binds with
// --secret-file, before the harness makes its first request.
type Projector struct {
	Home   string
	Claude Source // the host Claude login, for auth reuse
	Agy    Source // the host agy login, for agy's auth reuse
	Run    Runner // for keychain: API key refs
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
		if s.Harness == "agy" && p.AuthMode == spec.AuthLogin {
			msg := "login mode: nothing projected; log in once in the agent's pane (agy shows its sign-in screen), and the login is kept in its state dir"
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
			key, err := pr.resolve(ctx, *s.Auth.APIKey)
			if err != nil {
				return fmt.Errorf("auth %s: %w", s.Auth.APIKey, err)
			}
			err = atomicfile.Write(c.File, key, 0o600)
			clear(key)
			if err != nil {
				return err
			}
			rep.OK(progress.StepCreds, fmt.Sprintf("API key from config (%s), swapped in on egress to %s", s.Auth.APIKey, hosts),
				map[string]any{"kind": "api_key", "ref": s.Auth.APIKey.String(), "hosts": c.Hosts})
		case c.File == TokenFile(pr.Home):
			if pr.Claude == nil {
				return fmt.Errorf("%w: no source configured", ErrNoLogin)
			}
			st, err := (&Refresher{Source: pr.Claude, Home: pr.Home}).Check(ctx)
			if err != nil {
				return err
			}
			msg := "reusing the host Claude login"
			detail := map[string]any{"kind": "host_login", "hosts": c.Hosts, "refreshed": st.Refreshed}
			renew := "renewed whenever you use claude on the host"
			switch {
			case st.Via != "":
				msg = "a short-lived Claude token forwarded by " + st.Via + " (never its refresh token)"
				renew = "renewed from " + st.Via + " while it's linked"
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
			switch {
			case st.LoginEnding:
				rep.Info(progress.StepCreds, "the host login itself ends at "+st.LoginEnds.Local().Format("Jan 2 15:04")+": log in to claude on the host again before then", nil)
			case st.Stale && st.Via != "":
				rep.Info(progress.StepCreds, "it expires soon and "+st.Via+" has nothing newer: run claude there once", nil)
			case st.Stale:
				rep.Info(progress.StepCreds, "it expires soon and nothing has refreshed it: run claude on the host once", nil)
			}
		case c.File == AgyTokenFile(pr.Home):
			if pr.Agy == nil {
				return fmt.Errorf("%w: no agy source configured", ErrNoLogin)
			}
			r := AgyRefresher(pr.Agy, pr.Home)
			r.Now = pr.Now
			st, err := r.Check(ctx)
			if err != nil {
				return fmt.Errorf("%w; or set auth: { agy: { mode: login } } to log in inside the agent, or an api_key", err)
			}
			msg := "reusing the host agy login"
			detail := map[string]any{"kind": "host_login", "harness": "agy", "hosts": c.Hosts, "refreshed": st.Refreshed}
			if st.Refreshed {
				msg += ", just re-read from the host"
			}
			msg += "; swapped in on egress to " + hosts
			if !st.Expires.IsZero() {
				msg += "; " + ExpiryText(st.Expires, pr.now()) + "; renewed only while agy runs on the host"
				detail["expires"] = st.Expires.UTC().Format(time.RFC3339)
			}
			rep.OK(progress.StepCreds, msg, detail)
			if st.Stale || (!st.Expires.IsZero() && !st.Expires.After(pr.now())) {
				rep.Info(progress.StepCreds, "it expires soon and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents", nil)
			}
		default:
			return fmt.Errorf("don't know how to fill credential %s (%s)", c.Env, c.File)
		}
	}
	return nil
}

// resolve reads the secret a mesh.yaml reference names.
func (pr *Projector) resolve(ctx context.Context, ref config.SecretRef) ([]byte, error) {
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
