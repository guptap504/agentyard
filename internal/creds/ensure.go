package creds

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/smolmesh/smolmesh/internal/atomicfile"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// Projector writes the host-only files a spawn plan binds with
// --secret-file, before the harness makes its first request.
type Projector struct {
	Home   string
	Claude Source // the host login, for auth reuse
	Run    Runner // for keychain: API key refs
	Getenv func(string) string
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
		rep.Skip(progress.StepCreds, "no credentials to project", nil)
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
			if !st.Expires.IsZero() {
				msg += " (expires " + st.Expires.Local().Format("15:04") + ")"
				detail["expires"] = st.Expires.UTC().Format(time.RFC3339)
			}
			if st.Refreshed {
				msg += ", just re-read from the host"
			}
			rep.OK(progress.StepCreds, msg+"; swapped in on egress to "+hosts, detail)
			switch {
			case st.LoginEnding:
				rep.Info(progress.StepCreds, "the host login itself ends at "+st.LoginEnds.Local().Format("Jan 2 15:04")+": log in to claude on the host again before then", nil)
			case st.Stale:
				rep.Info(progress.StepCreds, "it expires soon and nothing has refreshed it: run claude on the host once", nil)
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
		var err error
		if b, err = os.ReadFile(ref.Name); err != nil {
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
