package creds

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// recorder is a fake host command runner: it answers by command name and
// keeps every argv.
type recorder struct {
	out   map[string]string
	calls [][]string
}

func (r *recorder) run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	if v, ok := r.out[name]; ok {
		return []byte(v + "\n"), nil
	}
	return nil, errors.New("exit status 44")
}

func TestHostSecretPerOS(t *testing.T) {
	item := harness.SecretItem{Service: "svc", Account: "acct", Attrs: []string{"service", "svc", "account", "acct"}, Target: "svc:acct"}
	for _, tc := range []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"security", "find-generic-password", "-s", "svc", "-a", "acct", "-w"}},
		{"linux", []string{"secret-tool", "lookup", "service", "svc", "account", "acct"}},
		{"freebsd", []string{"secret-tool", "lookup", "service", "svc", "account", "acct"}},
	} {
		r := &recorder{out: map[string]string{"security": "fake-secret", "secret-tool": "fake-secret"}}
		h := &Host{OS: tc.goos, Run: r.run}
		b, err := h.Secret(context.Background(), item)
		if err != nil || string(b) != "fake-secret" {
			t.Errorf("%s: %q, %v", tc.goos, b, err)
		}
		if !reflect.DeepEqual(r.calls[0], tc.want) {
			t.Errorf("%s: argv %q", tc.goos, r.calls[0])
		}
	}
	// Windows reads the Credential Manager by target, UTF-16 or UTF-8.
	var asked string
	utf16le := []byte{'f', 0, 'a', 0, 'k', 0, 'e', 0}
	h := &Host{OS: "windows", Cred: func(target string) ([]byte, error) { asked = target; return utf16le, nil }}
	if b, err := h.Secret(context.Background(), item); err != nil || string(b) != "fake" || asked != "svc:acct" {
		t.Errorf("windows: %q, %v, target %q", b, err, asked)
	}
	h.Cred = func(string) ([]byte, error) { return []byte("fake-utf8"), nil }
	if b, _ := h.Secret(context.Background(), item); string(b) != "fake-utf8" {
		t.Errorf("windows utf-8: %q", b)
	}
	// A missing item is missing (the Find goes on), and names no value.
	r := &recorder{}
	for _, goos := range []string{"darwin", "linux"} {
		_, err := (&Host{OS: goos, Run: r.run}).Secret(context.Background(), item)
		if !IsMissing(err) {
			t.Errorf("%s: missing item: %v", goos, err)
		}
	}
	h.Cred = func(string) ([]byte, error) { return nil, errors.New("not found") }
	if _, err := h.Secret(context.Background(), item); !IsMissing(err) {
		t.Errorf("windows missing: %v", err)
	}
	// An item with no name on this OS isn't looked up.
	r = &recorder{}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		if _, err := (&Host{OS: goos, Run: r.run, Cred: func(string) ([]byte, error) { t.Fatal("looked up"); return nil, nil }}).Secret(context.Background(), harness.SecretItem{}); !IsMissing(err) {
			t.Errorf("%s: unnamed item: %v", goos, err)
		}
	}
	if len(r.calls) != 0 {
		t.Errorf("unnamed items ran %q", r.calls)
	}
}

func TestHostShellAndFiles(t *testing.T) {
	r := &recorder{out: map[string]string{"/bin/sh": "k", "cmd": "k"}}
	(&Host{OS: "linux", Run: r.run}).Shell(context.Background(), "my-helper --x")
	(&Host{OS: "windows", Run: r.run}).Shell(context.Background(), "my-helper --x")
	want := [][]string{{"/bin/sh", "-c", "my-helper --x"}, {"cmd", "/c", "my-helper --x"}}
	if !reflect.DeepEqual(r.calls, want) {
		t.Errorf("shell argv %q", r.calls)
	}
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".x"), 0o700)
	os.WriteFile(filepath.Join(home, ".x", "f"), []byte("in home"), 0o600)
	h := &Host{OS: "linux", HomeDir: home}
	for _, p := range []string{".x/f", "~/.x/f", filepath.Join(home, ".x", "f")} {
		if b, err := h.ReadFile(p); err != nil || string(b) != "in home" {
			t.Errorf("ReadFile(%q) = %q, %v", p, b, err)
		}
	}
	if _, err := h.ReadFile(".x/missing"); !IsMissing(err) {
		t.Errorf("missing file: %v", err)
	}
}

func TestLoginShellEnvCachesAndFallsBack(t *testing.T) {
	n := 0
	get := LoginShellEnv(func(context.Context) (map[string]string, error) {
		n++
		return map[string]string{"FAKE_KEY": "from-shell"}, nil
	}, time.Hour)
	if get("FAKE_KEY") != "from-shell" || get("FAKE_KEY") != "from-shell" || n != 1 {
		t.Errorf("cached read: %d reads", n)
	}
	t.Setenv("AGENTYARD_TEST_ONLY_VAR", "from-process")
	get = LoginShellEnv(func(context.Context) (map[string]string, error) { return nil, errors.New("no shell") }, time.Hour)
	if get("AGENTYARD_TEST_ONLY_VAR") != "from-process" {
		t.Error("a failed read doesn't fall back to this process's environment")
	}
}

// findHost is a HostLogin with a Find, for the generic paths.
func findHost(find func(context.Context, harness.HostEnv) (harness.Login, error)) *harness.HostLogin {
	return &harness.HostLogin{Token: "fake-token", EnvFile: "AGENTYARD_FAKE_LOGIN_FILE", Find: find, Text: harness.LoginText{Reusing: "reusing the host Fake login", Renew: "renewed"}}
}

func TestOwnOnUsesFindUnlessEnvFile(t *testing.T) {
	var saw harness.HostEnv
	h := findHost(func(_ context.Context, he harness.HostEnv) (harness.Login, error) {
		saw = he
		return harness.Login{AccessToken: "sk-fake-key-0123456789", LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: "FAKE_API_KEY in your login shell", Env: "FAKE_API_KEY"}}, nil
	})
	host := &Host{OS: "linux", HomeDir: t.TempDir()}
	l, err := OwnOn(h, func(string) string { return "" }, nil, host).Login(context.Background())
	if err != nil || l.AccessToken != "sk-fake-key-0123456789" || l.Kind != harness.KindAPIKey || saw.(*recorded).HostEnv != host {
		t.Fatalf("login %v (%v), host %v", l, err, saw)
	}
	// The dev override still wins, and Find isn't asked.
	f := filepath.Join(t.TempDir(), "tok")
	os.WriteFile(f, []byte("dev-token-0123456789"), 0o600)
	saw = nil
	h.Parse = func(b []byte) (harness.Login, error) {
		return harness.Login{AccessToken: strings.TrimSpace(string(b))}, nil
	}
	l, err = OwnOn(h, func(k string) string {
		if k == "AGENTYARD_FAKE_LOGIN_FILE" {
			return f
		}
		return ""
	}, nil, host).Login(context.Background())
	if err != nil || l.AccessToken != "dev-token-0123456789" || saw != nil {
		t.Errorf("dev override: %v (%v), Find asked: %v", l, err, saw != nil)
	}
}

func TestStaticKeyReReadAndActivitySaysWhere(t *testing.T) {
	home := t.TempDir()
	key := "sk-fake-key-AAAAAAAAAAAA"
	from := "FAKE_API_KEY in your login shell"
	src := SourceFunc(func(context.Context) (Login, error) {
		return Login{AccessToken: key, Meta: Meta{Kind: harness.KindAPIKey, From: from, Env: "FAKE_API_KEY"}}, nil
	})
	st := Store{Harness: "fake", Token: filepath.Join(home, "secrets", "fake-token"), Meta: filepath.Join(home, "secrets", "fake-token.meta.json")}
	r := &Refresher{Source: src, Store: &st}
	s, err := r.Check(context.Background())
	if err != nil || s.Kind != harness.KindAPIKey || s.From != from {
		t.Fatalf("%+v, %v", s, err)
	}
	// The host's key changed: the next check swaps in the new one (a key
	// has no expiry, so every check reads the host).
	key = "sk-fake-key-BBBBBBBBBBBB"
	if _, err := r.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(st.Token); string(b) != key {
		t.Errorf("token file = %q, want the host's current key", b)
	}
	// A sign-in made since replaces it, and the kind follows.
	src2 := SourceFunc(func(context.Context) (Login, error) {
		return Login{AccessToken: "fake-oauth-access-0123", Meta: Meta{ExpiresAt: time.Now().Add(8 * time.Hour).UnixMilli(), From: "the Keychain"}}, nil
	})
	r.Source = src2
	s, _ = r.Check(context.Background())
	if s.Kind != harness.KindOAuth || s.From != "the Keychain" {
		t.Errorf("after a sign-in: %+v", s)
	}
	m, _, _ := ReadMetaAt(st)
	if m.Kind != "" || m.Env != "" {
		t.Errorf("meta kept the old key's fields: %+v", m)
	}
}

// The user signs in to another account, whose token doesn't outlast the
// one projected: an agent's start takes it, though the old one hasn't
// expired. (Seen with Codex: its start went on with the old account's
// token, refused with 401, for days.)
func TestStartTakesTheLoginTheHostHasNow(t *testing.T) {
	home := t.TempDir()
	tok, exp := "fake-oauth-old-0123", time.Now().Add(8*time.Hour)
	var fail error
	src := SourceFunc(func(context.Context) (Login, error) {
		return Login{AccessToken: tok, Meta: Meta{ExpiresAt: exp.UnixMilli(), From: "a file"}}, fail
	})
	st := Store{Harness: "fake", Token: filepath.Join(home, "secrets", "fake-token"), Meta: filepath.Join(home, "secrets", "fake-token.meta.json")}
	check := func(reread bool, want string) {
		t.Helper()
		s, err := (&Refresher{Source: src, Store: &st, Reread: reread}).Check(context.Background())
		if err != nil || s.Expires.IsZero() {
			t.Errorf("%+v, %v", s, err)
		}
		if b, _ := os.ReadFile(st.Token); string(b) != want {
			t.Errorf("the agent has %q, want %q", b, want)
		}
	}
	check(true, "fake-oauth-old-0123")
	tok, exp = "fake-oauth-new-0123", exp.Add(-time.Hour)
	check(false, "fake-oauth-old-0123")
	check(true, "fake-oauth-new-0123")
	// One about to expire doesn't replace one that lasts.
	tok, exp = "fake-oauth-stale-0123", time.Now().Add(time.Minute)
	check(true, "fake-oauth-new-0123")
	// The host can't be read (a locked keychain): the one it has lasts.
	fail = errors.New("the keychain is locked")
	check(true, "fake-oauth-new-0123")
}

func TestReuseMessageNamesKindAndPlace(t *testing.T) {
	var evs []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "a", progress.OpUp, nil)
	ctx := progress.With(context.Background(), rep)
	home := t.TempDir()
	pr := &Projector{Home: home, Sources: map[string]Source{claude.Name: SourceFunc(func(context.Context) (Login, error) {
		return Login{AccessToken: "sk-ant-api03-FAKEKEY-0123456789", Meta: Meta{Kind: harness.KindAPIKey, From: "ANTHROPIC_API_KEY in your login shell"}}, nil
	})}}
	l, err := pr.reuse(ctx, claude.Name, spec.Credential{File: StoreOf(home, claude.Adapter{}).Token, Hosts: []string{claude.APIHost}})
	if err != nil {
		t.Fatal(err)
	}
	pr.told(rep, []reusedLogin{l})
	b, _ := json.Marshal(evs)
	if len(evs) == 0 || !strings.Contains(evs[0].Msg, "reusing the host Claude login: its API key (ANTHROPIC_API_KEY in your login shell)") || strings.Contains(string(b), "FAKEKEY") {
		t.Errorf("Activity: %s", b)
	}
}

// A key that appears just after a look found none: Meta says so for the
// next start (which has it forget), not only a minute later, when the
// agent would have been given the placeholder of another kind of login.
func TestMetaAfterForget(t *testing.T) {
	key := ""
	own := Own(claude.Adapter{}.Auth().Host, func(k string) string {
		if k == "ANTHROPIC_API_KEY" {
			return key
		}
		return ""
	}, func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("none") }, "windows", t.TempDir())
	c := &HostLoginCheck{Sources: map[string]Source{claude.Name: own}, Home: t.TempDir()}
	if m, ok := c.Meta(claude.Name); ok {
		t.Fatalf("found %+v", m)
	}
	key = "sk-ant-api03-FAKE"
	c.Forget()
	if m, ok := c.Meta(claude.Name); !ok || m.Kind != harness.KindAPIKey || m.From != "ANTHROPIC_API_KEY in your environment variables" {
		t.Errorf("%v %+v", ok, m)
	}
}
