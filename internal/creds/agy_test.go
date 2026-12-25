package creds

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

const (
	fakeAgyAccess  = "ya29.FAKE-AGY-ACCESS-not-real-0123456789"
	fakeAgyRefresh = "1//FAKE-AGY-REFRESH-not-real-9876543210"
)

// agyItem is agy's Keychain value (P9 addendum) with fake tokens.
func agyItem(expiry time.Time) string {
	js := fmt.Sprintf(`{"token":{"access_token":%q,"token_type":"Bearer","refresh_token":%q,"expiry":%q,"expires_in":3599},"auth_method":"consumer","id_token_email":"me@example.com"}`,
		fakeAgyAccess, fakeAgyRefresh, expiry.Format(time.RFC3339))
	return "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(js))
}

func TestAgyKeychainProjectsAccessTokenOnly(t *testing.T) {
	home := t.TempDir()
	exp := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	sec := &fakeSecurity{item: agyItem(exp)}
	m, err := ProjectTo(context.Background(), Keychain{Run: sec.run, Host: agyHost}, StoreOf(home, agy.Adapter{}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"security", "find-generic-password", "-s", "gemini", "-a", "antigravity", "-w"}; !reflect.DeepEqual(sec.calls[0], want) {
		t.Errorf("security argv = %q", sec.calls[0])
	}
	if !m.Expires().Equal(exp) || m.AuthMethod != "consumer" || m.TokenType != "Bearer" || m.Email != "me@example.com" {
		t.Errorf("meta = %+v", m)
	}
	tok, err := os.ReadFile(StoreOf(home, agy.Adapter{}).Token)
	if err != nil || string(tok) != fakeAgyAccess {
		t.Errorf("token file = %q, %v", tok, err)
	}
	if fi, _ := os.Stat(StoreOf(home, agy.Adapter{}).Token); testpath.UnixModes && fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", fi.Mode())
	}
	// The refresh token is nowhere on disk, nor is the Claude store touched.
	filepath.Walk(home, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), fakeAgyRefresh) {
				t.Errorf("%s holds the refresh token", p)
			}
		}
		return nil
	})
	if _, err := os.Stat(StoreOf(home, claude.Adapter{}).Token); !errors.Is(err, os.ErrNotExist) {
		t.Error("agy wrote Claude's token file")
	}
}

func TestParseAgyLogin(t *testing.T) {
	exp := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	l, err := agy.ParseLogin([]byte(agyItem(exp) + "\n"))
	if err != nil || l.AccessToken != fakeAgyAccess || !l.Expires().Equal(exp) {
		t.Fatalf("%v %v", l, err)
	}
	if s := fmt.Sprintf("%v %+v %#v", l, l, l); strings.Contains(s, fakeAgyAccess) {
		t.Errorf("login prints its token: %s", s)
	}
	// Bare JSON (the VM's file format) works too.
	if l, err := agy.ParseLogin([]byte(`{"token":{"access_token":"x","expiry":"2026-12-18T12:00:00Z"},"auth_method":"m"}`)); err != nil || l.AuthMethod != "m" {
		t.Errorf("bare: %+v %v", l, err)
	}
	for in, want := range map[string]string{
		"go-keyring-base64:!!!": "base64",
		`{"token":{}}`:          "no access token",
		`not json`:              "isn't the expected JSON",
		"go-keyring-base64:" + b64(`{"auth_method":1`): "isn't the expected JSON",
	} {
		_, err := agy.ParseLogin([]byte(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
	_, err = agy.ParseLogin([]byte(`{"token":{}}`))
	if !errors.Is(err, ErrNoLogin) {
		t.Errorf("no token: %v isn't ErrNoLogin", err)
	}
	if _, err := (Keychain{Run: (&fakeSecurity{err: errors.New("exit 44")}).run, Host: agyHost}).Login(context.Background()); !errors.Is(err, ErrNoLogin) || !strings.Contains(err.Error(), "agy on the host") {
		t.Errorf("missing item: %v", err)
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestAgyFromEnv(t *testing.T) {
	if _, ok := FromEnv(agyHost, func(string) string { return "" }, nil).(Keychain); !ok {
		t.Error("default isn't the Keychain")
	}
	f := filepath.Join(t.TempDir(), "login")
	os.WriteFile(f, []byte(agyItem(time.Now().Add(time.Hour))), 0o600)
	src := FromEnv(agyHost, func(k string) string {
		if k == agy.EnvLoginFile {
			return f
		}
		return ""
	}, nil)
	if l, err := src.Login(context.Background()); err != nil || l.AccessToken != fakeAgyAccess {
		t.Errorf("file source: %v", err)
	}
}

// TestAgyRefresher: the hour-long token is re-read only within AgyMargin
// of its expiry; a host agy that has refreshed it is picked up; none is
// stale, with agy's notice.
func TestAgyRefresher(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	sec := &fakeSecurity{item: agyItem(now.Add(50 * time.Minute))}
	r := RefresherFor(agy.Adapter{}, Keychain{Run: sec.run, Host: agyHost}, home)
	r.Now = func() time.Time { return now }
	st, err := r.Check(context.Background())
	if err != nil || !st.Refreshed || st.Stale {
		t.Fatalf("first: %+v %v", st, err)
	}
	now = now.Add(30 * time.Minute) // 20 min left: no read
	if st, _ := r.Check(context.Background()); st.Refreshed || st.Stale || len(sec.calls) != 1 {
		t.Errorf("mid-life: %+v, %d reads", st, len(sec.calls))
	}
	now = now.Add(12 * time.Minute) // 8 min left, nothing newer: stale
	st, _ = r.Check(context.Background())
	if !st.Stale || st.Refreshed || len(sec.calls) != 2 {
		t.Errorf("near expiry: %+v, %d reads", st, len(sec.calls))
	}
	if n := Notice(agy.Adapter{}, Status{Stale: true, Expires: st.Expires}); !strings.Contains(n, "run agy on the host once, or set an api_key") {
		t.Errorf("notice %q", n)
	}
	sec.item = agyItem(now.Add(time.Hour)) // the host agy refreshed
	if st, _ := r.Check(context.Background()); !st.Refreshed || st.Stale {
		t.Errorf("after the host refresh: %+v", st)
	}
}

func TestHostLoginCheck(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	sec := &fakeSecurity{item: agyItem(now.Add(40 * time.Minute))}
	c := &HostLoginCheck{Sources: map[string]Source{agy.Name: Keychain{Run: sec.run, Host: agyHost}}, Home: home, Now: func() time.Time { return now }}
	if !c.Fresh("agy") || c.Fresh("claude") {
		t.Error("fresh login not fresh")
	}
	if _, err := os.Stat(StoreOf(home, agy.Adapter{}).Token); err != nil {
		t.Errorf("the check didn't project: %v", err)
	}
	now = now.Add(30 * time.Second)
	c.Fresh("agy")
	if len(sec.calls) != 1 {
		t.Errorf("%d Keychain reads within a minute", len(sec.calls))
	}
	now = now.Add(37 * time.Minute) // 2.5 min left, nothing newer
	if c.Fresh("agy") {
		t.Error("a token about to expire counts as fresh")
	}
	none := &HostLoginCheck{Sources: map[string]Source{agy.Name: Keychain{Run: (&fakeSecurity{err: errors.New("exit 44")}).run, Host: agyHost}}, Home: t.TempDir()}
	if none.Fresh("agy") {
		t.Error("no login counts as fresh")
	}
}

func TestEnsureAgy(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: /a, harness: agy, auth: { agy: { mode: reuse } } }\n  k: { path: /k, harness: agy, auth: { agy: { api_key: env:GEMKEY } } }\n  l: { path: /l, harness: agy, auth: { agy: { mode: login } } }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	sec := &fakeSecurity{item: agyItem(now.Add(50 * time.Minute))}
	pr := &Projector{Home: home, Sources: map[string]Source{agy.Name: Keychain{Run: sec.run, Host: agyHost}}, Now: func() time.Time { return now }, Getenv: func(k string) string {
		if k == "GEMKEY" {
			return "AIzaFAKEKEY"
		}
		return ""
	}}
	var events []progress.Event
	ctx := progress.With(context.Background(), progress.NewReporter(progress.SinkFunc(func(e progress.Event) { events = append(events, e) }), "a", progress.OpUp, func() time.Time { return now }))
	for _, name := range []string{"a", "k", "l"} {
		s, _ := spec.Resolve(m, name)
		p, err := spec.PlanSpawn(s, spec.Env{Dir: home, TZ: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if err := pr.Ensure(ctx, s, p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(StoreOf(home, agy.Adapter{}).Token); string(b) != fakeAgyAccess {
		t.Errorf("reuse token file %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "secrets", "k.gemini-api-key")); string(b) != "AIzaFAKEKEY" {
		t.Errorf("api key file %q", b)
	}
	var msgs []string
	for _, e := range events {
		msgs = append(msgs, e.Msg)
		for _, secret := range []string{fakeAgyAccess, fakeAgyRefresh, "AIzaFAKEKEY"} {
			if strings.Contains(fmt.Sprint(e), secret) {
				t.Errorf("event carries a secret: %+v", e)
			}
		}
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"reusing the host agy login", "renewed only while agy runs on the host", "API key from config (env:GEMKEY)", "login mode: nothing projected"} {
		if !strings.Contains(all, want) {
			t.Errorf("progress lacks %q:\n%s", want, all)
		}
	}
	// No host login: the error says what to do.
	pr.Sources[agy.Name] = Keychain{Run: (&fakeSecurity{err: errors.New("exit 44")}).run, Host: agyHost}
	os.RemoveAll(filepath.Join(home, "secrets"))
	s, _ := spec.Resolve(m, "a")
	p, _ := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err := pr.Ensure(context.Background(), s, p); err == nil || !strings.Contains(err.Error(), "mode: login") {
		t.Errorf("no login: %v", err)
	}
}
