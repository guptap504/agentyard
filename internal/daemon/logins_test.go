package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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
	if got.Here || !strings.Contains(got.Detail, "no Copilot login") {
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
	// One that can't be reused is said so, and why; alone, it's no login.
	cloud := creds.Meta{AuthMethod: "amazon-bedrock", TokenType: "key"}
	cloud.SetUnusable("signed requests")
	got = loginOf(ctx, oc, oc.Auth().Host, fakeAccounts{ms: []creds.Meta{cloud, {AuthMethod: "openrouter", TokenType: "key"}}})
	if !got.Here || got.Detail != "reused: OpenCode's OpenRouter API key; not reused: OpenCode's Amazon Bedrock API key" || !strings.Contains(got.More, "signed requests") {
		t.Errorf("opencode with one that can't be: %+v", got)
	}
	got = loginOf(ctx, oc, oc.Auth().Host, fakeAccounts{ms: slices.Repeat([]creds.Meta{cloud}, 300)})
	if got.Here || !strings.Contains(got.Detail, "can't be reused") || !strings.Contains(got.More, "295 more") || len(got.More) > 1000 {
		t.Errorf("opencode with only such: %+v", got)
	}
	got = loginOf(ctx, oc, oc.Auth().Host, fakeAccounts{})
	if got.Here || !strings.Contains(got.Detail, "no OpenCode login") {
		t.Errorf("opencode with none: %+v", got)
	}
}

type countedLogin struct {
	has   bool
	reads int
}

func (f *countedLogin) Login(context.Context) (creds.Login, error) {
	f.reads++
	if !f.has {
		return creds.Login{}, creds.ErrNoLogin
	}
	return creds.Login{AccessToken: "FAKE"}, nil
}

// A form said that there's no login here, and the user signed in: the next
// one says so. One that's there isn't read for every form.
func TestLoginSeenSoonAfterSignIn(t *testing.T) {
	name, src := harness.DefaultName(), &countedLogin{}
	d := &Daemon{own: map[string]creds.Source{name: src}}
	here := func() bool {
		t.Helper()
		ls := d.hostLogins(t.Context())
		if len(ls) != 1 || ls[0].Harness != name {
			t.Fatalf("%+v", ls)
		}
		return ls[0].Here
	}
	later := func(by time.Duration) {
		s := d.hostLogin.seen[name]
		s.at = s.at.Add(-by)
		d.hostLogin.seen[name] = s
	}
	if here() || here() || src.reads != 1 {
		t.Errorf("none there, read %d times", src.reads)
	}
	src.has = true
	later(missingFor)
	if !here() {
		t.Error("signed in, and it still says there's none")
	}
	later(missingFor)
	if here(); src.reads != 2 {
		t.Errorf("read %d times", src.reads)
	}
	later(foundFor)
	if here(); src.reads != 3 {
		t.Errorf("never read again: %d", src.reads)
	}
}
