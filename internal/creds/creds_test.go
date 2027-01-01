package creds

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
)

const (
	fakeAccess  = "sk-ant-oat01-FAKEACCESSTOKEN-not-real-0123456789"
	fakeRefresh = "sk-ant-ort01-FAKEREFRESHTOKEN-not-real-9876543210"
)

// keychainItem is a Claude Code credentials record with fake tokens.
func keychainItem(expires int64) string {
	return fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"refreshToken":%q,"expiresAt":%d,"refreshTokenExpiresAt":1798000000000,"scopes":["user:inference","user:profile"],"subscriptionType":"max","subscriptionTypeSource":"profile","rateLimitTier":"default_claude_max_5x"},"mcpOAuth":{"x":{"accessToken":"other"}}}`, fakeAccess, fakeRefresh, expires)
}

// fakeSecurity stands in for /usr/bin/security; it never touches the real
// Keychain.
type fakeSecurity struct {
	item  string
	calls [][]string
	err   error
}

func (f *fakeSecurity) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.err != nil {
		return nil, f.err
	}
	return []byte(f.item + "\n"), nil
}

func TestKeychainProjectsAccessTokenOnly(t *testing.T) {
	home := t.TempDir()
	sec := &fakeSecurity{item: keychainItem(1797600000000)}
	m, err := ProjectTo(context.Background(), Keychain{Run: sec.run, Host: claudeHost}, StoreOf(home, script("claude")))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"security", "find-generic-password", "-s", "Claude Code-credentials", "-w"}
	if !reflect.DeepEqual(sec.calls[0], want) {
		t.Errorf("security argv = %q", sec.calls[0])
	}
	if m.ExpiresAt != 1797600000000 || m.RefreshTokenExpiresAt != 1798000000000 || m.SubscriptionType != "max" || len(m.Scopes) != 2 {
		t.Errorf("meta = %+v", m)
	}
	tok, err := os.ReadFile(StoreOf(home, script("claude")).Token)
	if err != nil || string(tok) != fakeAccess {
		t.Errorf("token file = %q, %v", tok, err)
	}
	for _, p := range []string{StoreOf(home, script("claude")).Token, StoreOf(home, script("claude")).Meta} {
		fi, _ := os.Stat(p)
		if testkit.UnixModes && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, fi.Mode())
		}
	}
	if fi, _ := os.Stat(filepath.Join(home, "secrets")); testkit.UnixModes && fi.Mode().Perm() != 0o700 {
		t.Errorf("secrets dir mode %v", fi.Mode())
	}
	// The refresh token is nowhere on disk, and the meta holds no token.
	filepath.Walk(home, func(p string, fi os.FileInfo, err error) error {
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "ort01") {
				t.Errorf("%s holds the refresh token", p)
			}
			if p != StoreOf(home, script("claude")).Token && strings.Contains(string(b), "oat01") {
				t.Errorf("%s holds the access token", p)
			}
		}
		return nil
	})
	got, ok, err := ReadMetaAt(StoreOf(home, script("claude")))
	if err != nil || !ok || !reflect.DeepEqual(got, m) {
		t.Errorf("ReadMeta = %+v %v %v", got, ok, err)
	}
}

func TestLoginNeverPrintsToken(t *testing.T) {
	l, err := claudeHost.Parse([]byte(keychainItem(1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fmt.Sprint(l), fmt.Sprintf("%v %+v %#v %s", l, l, l, l)} {
		if strings.Contains(s, "oat01") {
			t.Errorf("printed the token: %s", s)
		}
	}
}

func TestKeychainErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		sec  *fakeSecurity
		is   error
	}{
		{"no item", &fakeSecurity{err: errors.New("exit status 44")}, ErrNoLogin},
		{"no oauth", &fakeSecurity{item: `{"mcpOAuth":{}}`}, ErrNoLogin},
		{"empty token", &fakeSecurity{item: `{"claudeAiOauth":{"accessToken":""}}`}, ErrNoLogin},
	} {
		_, err := ProjectTo(context.Background(), Keychain{Run: tc.sec.run, Host: claudeHost}, StoreOf(t.TempDir(), script("claude")))
		if !errors.Is(err, tc.is) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// Not JSON: the error must not echo the input.
	_, err := Keychain{Run: (&fakeSecurity{item: "garbage-" + fakeAccess}).run, Host: claudeHost}.Login(context.Background())
	if err == nil || strings.Contains(err.Error(), "oat01") {
		t.Errorf("bad JSON: %v", err)
	}
	// A placeholder is never projected as a token.
	ph := `{"claudeAiOauth":{"accessToken":"SMOL_PLACEHOLDER_CLAUDE_0123"}}`
	if _, err := ProjectTo(context.Background(), Keychain{Run: (&fakeSecurity{item: ph}).run, Host: claudeHost}, StoreOf(t.TempDir(), script("claude"))); err == nil {
		t.Error("projected a placeholder")
	}
}

func TestFileSource(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude-access-token")
	os.WriteFile(p, []byte(fakeAccess+"\n"), 0o600)
	os.WriteFile(p+".expiresAt", []byte("1797600000000\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "claude-oauth-meta.json"), []byte(`{"expiresAt":1,"refreshTokenExpiresAt":1798000000000,"scopes":["user:inference"],"subscriptionType":"max","rateLimitTier":"t"}`), 0o600)
	src := FromEnv(claudeHost, func(k string) string {
		if k == "AGENTYARD_CLAUDE_TOKEN_FILE" {
			return p
		}
		return ""
	}, nil)
	l, err := src.Login(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if l.AccessToken != fakeAccess || l.ExpiresAt != 1797600000000 || l.RefreshTokenExpiresAt != 1798000000000 || l.SubscriptionType != "max" {
		t.Errorf("login = %+v / meta %+v", l, l.Meta)
	}
	if _, ok := FromEnv(claudeHost, func(string) string { return "" }, nil).(Keychain); !ok {
		t.Error("no env: want the Keychain source")
	}
	if _, err := (File{Path: filepath.Join(dir, "missing"), Host: claudeHost}).Login(context.Background()); !errors.Is(err, ErrNoLogin) {
		t.Errorf("missing file: %v", err)
	}
}

// seqSource returns logins in turn and counts reads.
type seqSource struct {
	logins []Login
	reads  int
}

func (s *seqSource) Login(context.Context) (Login, error) {
	l := s.logins[min(s.reads, len(s.logins)-1)]
	s.reads++
	return l, nil
}

func TestRefresher(t *testing.T) {
	home := t.TempDir()
	now := time.UnixMilli(1797500000000)
	at := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	src := &seqSource{logins: []Login{
		{AccessToken: fakeAccess + "-1", ExpiresAt: at(8 * time.Hour), RefreshTokenExpiresAt: at(30 * 24 * time.Hour)},
		{AccessToken: fakeAccess + "-1", ExpiresAt: at(8 * time.Hour), RefreshTokenExpiresAt: at(30 * 24 * time.Hour)},
		{AccessToken: fakeAccess + "-2", ExpiresAt: at(16 * time.Hour), RefreshTokenExpiresAt: at(30 * 24 * time.Hour)},
	}}
	var notes []Status
	r := &Refresher{Source: src, Home: home, Now: func() time.Time { return now }, Notify: func(s Status) { notes = append(notes, s) }}
	ctx := context.Background()

	// Nothing projected: read and write.
	st, err := r.Check(ctx)
	if err != nil || !st.Refreshed || st.Stale || src.reads != 1 {
		t.Fatalf("first check: %+v %v reads=%d", st, err, src.reads)
	}
	// Fresh: the source isn't read (a Keychain read may prompt).
	now = now.Add(time.Hour)
	if st, _ = r.Check(ctx); st.Refreshed || src.reads != 1 {
		t.Errorf("fresh check read the source: %+v reads=%d", st, src.reads)
	}
	// Near expiry, host login not refreshed yet: stale, notified.
	now = now.Add(6*time.Hour + 45*time.Minute)
	st, _ = r.Check(ctx)
	if st.Refreshed || !st.Stale || src.reads != 2 || len(notes) != 1 {
		t.Errorf("stale check: %+v reads=%d notes=%d", st, src.reads, len(notes))
	}
	// The host Claude refreshed: the newer token is written.
	st, _ = r.Check(ctx)
	if !st.Refreshed || st.Stale {
		t.Errorf("refresh check: %+v", st)
	}
	if b, _ := os.ReadFile(StoreOf(home, script("claude")).Token); string(b) != fakeAccess+"-2" {
		t.Error("token file not rewritten")
	}
	// The login's hard end is near.
	now = time.UnixMilli(at(30*24*time.Hour - time.Hour))
	src.logins = append(src.logins, Login{AccessToken: fakeAccess + "-3", ExpiresAt: now.Add(8 * time.Hour).UnixMilli(), RefreshTokenExpiresAt: now.Add(time.Hour).UnixMilli()})
	if st, _ = r.Check(ctx); !st.LoginEnding {
		t.Errorf("login end: %+v", st)
	}
}

func TestEnsure(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+t.TempDir()+" }\n  b: { path: "+t.TempDir()+", auth: { claude: { api_key: env:MY_KEY } } }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	pr := &Projector{Home: home, Sources: map[string]Source{"claude": staticSource{Login{AccessToken: fakeAccess}}}, Getenv: func(k string) string {
		if k == "MY_KEY" {
			return "sk-ant-api03-FAKE\n"
		}
		return ""
	}}
	for _, name := range []string{"a", "b"} {
		s, err := spec.Resolve(m, name)
		if err != nil {
			t.Fatal(err)
		}
		p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
		if err != nil {
			t.Fatal(err)
		}
		if err := pr.Ensure(context.Background(), s, p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f := p.Credentials[0].File
		b, err := os.ReadFile(f)
		want := map[string]string{"a": fakeAccess, "b": "sk-ant-api03-FAKE"}[name]
		if err != nil || string(b) != want {
			t.Errorf("%s: %s = %q %v", name, f, b, err)
		}
		if name == "a" && f != StoreOf(home, script("claude")).Token {
			t.Errorf("plan binds %s, creds writes %s", f, StoreOf(home, script("claude")).Token)
		}
	}
}

// A file: key reference may start with ~/, as mesh.yaml's paths do.
func TestResolveFileUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.WriteFile(filepath.Join(home, "key"), []byte("sk-ant-api03-FAKE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pr := &Projector{Home: t.TempDir()}
	b, err := pr.Resolve(context.Background(), config.SecretRef{Scheme: "file", Name: "~/key"})
	if err != nil || string(b) != "sk-ant-api03-FAKE" {
		t.Errorf("file:~/key = %q, %v", b, err)
	}
}

// A harness with no Keychain item keeps its login in a file on macOS too;
// one in a file it opens itself (a database) is read by its ReadPath.
func TestOwnWithoutKeychain(t *testing.T) {
	home := t.TempDir()
	h := &harness.HostLogin{File: ".local/share/x/logins.db", ReadPath: func(path string) (harness.Login, error) {
		return harness.Login{AccessToken: "tok-" + filepath.Base(path)}, nil
	}}
	src := Own(h, func(string) string { return "" }, nil, "darwin", home)
	if _, err := src.Login(context.Background()); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no file: %v", err)
	}
	p := filepath.Join(home, ".local", "share", "x", "logins.db")
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte("not read as bytes"), 0o600)
	l, err := src.Login(context.Background())
	if err != nil || l.AccessToken != "tok-logins.db" {
		t.Fatalf("login %v %v", l, err)
	}
}

// A harness that keeps its login in a file on every OS (no Keychain item)
// is read from that file on macOS too, after its Renew command runs.
func TestOwnFileWithRenew(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".h"), 0o700)
	os.WriteFile(filepath.Join(home, ".h", "login.json"), []byte(fakeAccess), 0o600)
	var ran [][]string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return []byte("a token the renewer printed\n"), nil
	}
	h := &harness.HostLogin{File: filepath.Join(".h", "login.json"), EnvFile: "X_LOGIN_FILE", Renew: []string{"h", "renew"},
		Parse: func(b []byte) (harness.Login, error) { return harness.Login{AccessToken: string(b)}, nil }}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		ran = nil
		src := Own(h, func(string) string { return "" }, run, goos, home)
		if _, ok := src.(HostFile); !ok {
			t.Fatalf("%s: source %T, want the login file", goos, src)
		}
		l, err := src.Login(context.Background())
		if err != nil || l.AccessToken != fakeAccess {
			t.Errorf("%s: %v %v", goos, l, err)
		}
		if len(ran) != 1 || strings.Join(ran[0], " ") != "h renew" {
			t.Errorf("%s: ran %v", goos, ran)
		}
	}
	// One with a Keychain item is still read there on macOS.
	h.Keychain.Service = "svc"
	if _, ok := Own(h, func(string) string { return "" }, run, "darwin", home).(Keychain); !ok {
		t.Error("a Keychain harness on macOS: want the Keychain")
	}
	// A failed renew reads the login as it is.
	h.Keychain.Service = ""
	fail := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no such binary") }
	if l, err := Own(h, func(string) string { return "" }, fail, "linux", home).Login(context.Background()); err != nil || l.AccessToken != fakeAccess {
		t.Errorf("after a failed renew: %v %v", l, err)
	}
}

// A login that is a file is read again once it's written anew (the user
// signed in again, maybe to another account) or gone (signed out), however
// long its old token still lasts; one that isn't a file never is.
func TestRefresherSeesANewSignIn(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	f := filepath.Join(t.TempDir(), "auth.json")
	os.WriteFile(f, []byte("{}"), 0o600)
	old := now.Add(-time.Hour)
	os.Chtimes(f, old, old)
	var l Login
	var lerr error
	reads := 0
	src := sourceFunc(func(context.Context) (Login, error) { reads++; return l, lerr })
	st := Store{Token: filepath.Join(home, "tok"), Meta: filepath.Join(home, "tok.meta.json")}
	r := &Refresher{Source: src, Home: home, Store: &st, Now: func() time.Time { return now }}
	exp := now.Add(9 * 24 * time.Hour).UnixMilli()
	set := func(tok, from string, exp int64) {
		l = Login{AccessToken: tok, ExpiresAt: exp, From: from}
	}
	check := func(what, tok string, wantReads int) {
		t.Helper()
		reads = 0
		s, err := r.Check(t.Context())
		b, _ := os.ReadFile(st.Token)
		if err != nil || string(b) != tok || reads != wantReads {
			t.Errorf("%s: %q, %d reads, %+v, %v", what, b, reads, s, err)
		}
	}
	set("first", f, exp)
	check("first", "first", 1)
	check("unchanged", "first", 0)
	if d := r.Next(Status{Expires: time.UnixMilli(exp), From: f}, nil); d != time.Minute {
		t.Errorf("a file is looked at every %s", d)
	}
	// Another account's, whose token ends sooner.
	set("second", f, exp-int64(24*time.Hour/time.Millisecond))
	later := now.Add(time.Hour)
	os.Chtimes(f, later, later)
	check("signed in again", "second", 1)
	lerr = errors.New("unexpected end of JSON input")
	check("half written", "second", 1)
	lerr = nil
	os.Chtimes(f, old, old)
	check("settled", "second", 0)
	os.Remove(f)
	lerr = fmt.Errorf("%w: no login", ErrNoLogin)
	if _, err := r.Check(t.Context()); !errors.Is(err, ErrNoLogin) {
		t.Errorf("signed out: %v", err)
	}
	// Signed in elsewhere since (a keychain): read once, then not again.
	lerr = nil
	set("third", "the macOS Keychain (x)", exp)
	check("elsewhere", "third", 1)
	check("not a file", "third", 0)
	if d := r.Next(Status{Expires: time.UnixMilli(exp), From: l.Meta.From}, nil); d < 24*time.Hour {
		t.Errorf("a keychain is looked at every %s", d)
	}
}

type sourceFunc func(context.Context) (Login, error)

func (f sourceFunc) Login(ctx context.Context) (Login, error) { return f(ctx) }

// Another computer's login that lands while a look for it finds none: what's
// told is whose it is, as that one is who has to sign in.
func TestRefresherLoginLandsAsItLooks(t *testing.T) {
	r := &Refresher{Home: t.TempDir()}
	ends := time.Now().Add(time.Minute)
	r.Source = sourceFunc(func(ctx context.Context) (Login, error) {
		if _, err := ProjectTo(ctx, staticSource{Login{AccessToken: "sk-ant-oat01-fake", Meta: Meta{ExpiresAt: ends.UnixMilli(), Via: "laptop"}}}, r.store()); err != nil {
			t.Error(err)
		}
		return Login{}, ErrNoLogin
	})
	if st, err := r.Check(t.Context()); !errors.Is(err, ErrNoLogin) || st.Via != "laptop" || st.Expires.UnixMilli() != ends.UnixMilli() {
		t.Errorf("%+v %v", st, err)
	}
}
