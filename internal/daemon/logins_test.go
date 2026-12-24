package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
)

type fakeLogin struct {
	lg  creds.Login
	err error
}

func (f fakeLogin) Login(context.Context) (creds.Login, error) { return f.lg, f.err }

type fakeAccounts struct {
	fakeLogin
	ms []creds.Meta
}

func (f fakeAccounts) Accounts(context.Context) ([]creds.Meta, error) { return f.ms, nil }

// TestHostLoginsForEveryHarness: the forms hear about every harness's
// host login, not only the default one's.
func TestHostLoginsForEveryHarness(t *testing.T) {
	get := func(name string) harness.Adapter {
		a, ok := harness.Get(name)
		if !ok || a.Auth().Host == nil {
			t.Fatalf("no %s adapter with a host login", name)
		}
		return a
	}
	cp, oc := get("copilot"), get("opencode")
	ctx := context.Background()

	got := loginOf(ctx, cp, cp.Auth().Host, fakeLogin{lg: creds.Login{AccessToken: "gho_x", Meta: creds.Meta{From: "gh auth token"}}})
	if !got.Here || !strings.Contains(got.Detail, "Copilot") || !strings.Contains(got.Detail, "gh auth token") || strings.Contains(got.Detail, "gho_x") {
		t.Errorf("copilot with a login: %+v", got)
	}
	got = loginOf(ctx, cp, cp.Auth().Host, fakeLogin{err: fmt.Errorf("%w: nothing in the Keychain", creds.ErrNoLogin)})
	if got.Here || !strings.Contains(got.Detail, "no Copilot login") || !strings.Contains(got.Detail, "in its window") {
		t.Errorf("copilot with none: %+v", got)
	}
	if got.More != "nothing in the Keychain" || strings.Contains(got.Detail, "Keychain") {
		t.Errorf("where it looked isn't apart: %+v", got)
	}
	got = loginOf(ctx, cp, cp.Auth().Host, fakeLogin{err: errors.New("exit status 44")})
	if got.Here || strings.Contains(got.Detail, "44") || got.More != "exit status 44" {
		t.Errorf("copilot that can't be read: %+v", got)
	}

	got = loginOf(ctx, oc, oc.Auth().Host, fakeAccounts{ms: []creds.Meta{{AuthMethod: "opencode", TokenType: "api"}, {AuthMethod: "anthropic", TokenType: "oauth"}}})
	if !got.Here || !strings.Contains(got.Detail, ";") {
		t.Errorf("opencode with two providers: %+v", got)
	}
	got = loginOf(ctx, oc, oc.Auth().Host, fakeAccounts{})
	if got.Here || !strings.Contains(got.Detail, "no OpenCode login") {
		t.Errorf("opencode with none: %+v", got)
	}
}
