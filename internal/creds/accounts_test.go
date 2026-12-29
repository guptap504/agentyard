package creds

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

func TestAccountNames(t *testing.T) {
	for acct, ok := range map[string]bool{"openai": true, "github-copilot": true, "a.b_c": true, "": false, ".x": false, "x.": false,
		"a/b": false, `a\b`: false, "x.meta.json": false, "x.header": false, strings.Repeat("a", 65): false} {
		if ValidAccount(acct) != ok {
			t.Errorf("%q: %v", acct, !ok)
		}
	}
	home := t.TempDir()
	a := opencode.Adapter{}
	st := StoreFor(home, a, "openai")
	if filepath.Base(st.Token) != opencode.TokenFile+".openai" || st.Meta != st.Token+".meta.json" || st.Account != "openai" {
		t.Errorf("%+v", st)
	}
	if HoldsLogin([]string{"x", opencode.TokenFile + ".openai"}, home, a) != true || HoldsLogin([]string{opencode.TokenFile + ".a/b"}, home, a) {
		t.Error("HoldsLogin")
	}
	os.MkdirAll(filepath.Dir(st.Token), 0o700)
	for _, f := range []string{st.Token, st.Meta, StoreFor(home, a, "groq").Token, StoreFor(home, a, "groq").Token + ".header"} {
		os.WriteFile(f, []byte("x"), 0o600)
	}
	var got []string
	for _, s := range accountStores(StoreOf(home, a)) {
		got = append(got, s.Account)
	}
	if strings.Join(got, ",") != "groq,openai" {
		t.Errorf("stores %v", got)
	}
}

// fakeOpenCode is an OpenCode 2.x data dir with these credentials, each
// {provider, value JSON}.
func fakeOpenCode(t *testing.T, rows ...[2]string) string {
	d := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(d, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if _, err := db.Exec("INSERT INTO credential VALUES (?, ?, 'x', ?, NULL, NULL, 1, ?, ?)", fmt.Sprint(i), r[0], r[1], i, i); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// accountsIn are p's logins, those it can do without with a +.
func accountsIn(p *spec.Plan) string {
	var out []string
	for _, c := range p.Credentials {
		a := c.Account
		if c.Extra {
			a += "+"
		}
		if c.Absent {
			a += "?"
		}
		out = append(out, a)
	}
	return strings.Join(out, " ")
}

// An OpenCode agent reuses its model's provider's host login, any kind:
// projected on its own (the access token, never the refresh token), said
// by kind and provider; the refresh loop keeps every projected one fresh;
// a provider the host has no login of says what it has.
func TestOpencodeAccounts(t *testing.T) {
	const refresh = "FAKE-REFRESH-TOKEN"
	now := time.Now()
	exp := now.Add(2 * time.Hour).UnixMilli()
	store := fakeOpenCode(t,
		[2]string{"github-copilot", `{"type":"oauth","methodID":"device","refresh":"gho_FAKECOPILOT","access":"gho_FAKECOPILOT","expires":0}`},
		[2]string{"openai", fmt.Sprintf(`{"type":"oauth","methodID":"chatgpt-token-sharing","refresh":%q,"access":"eyJFAKEACCESS","expires":%d,"metadata":{"email":"me@example.com","clientID":"c"}}`, refresh, exp)},
		[2]string{"groq", `{"type":"key","key":"gsk_FAKEKEY"}`},
	)
	h := opencode.Adapter{}.Auth().Host
	srcs := map[string]Source{opencode.Name: File{Path: store, Host: h}}
	home := t.TempDir()
	pr := &Projector{Home: home, Sources: srcs, Now: func() time.Time { return now }}
	root := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  c: { path: %[1]s/c, harness: opencode, model: github-copilot/gpt-5 }
  o: { path: %[1]s/o, harness: opencode, model: openai/gpt-5.5 }
  x: { path: %[1]s/x, harness: opencode, model: xai/grok-4 }
`, root)), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	env := spec.Env{Dir: home, HostLogins: HostLoginsOf(srcs)}
	ensure := func(name string) ([]progress.Event, *spec.Plan, error) {
		s, err := spec.Resolve(m, name)
		if err != nil {
			t.Fatal(err)
		}
		p, err := spec.PlanSpawn(s, env)
		if err != nil {
			t.Fatal(err)
		}
		var evs []progress.Event
		rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), name, progress.OpUp, nil)
		return evs, p, pr.Ensure(progress.With(context.Background(), rep), s, p)
	}
	_, p, err := ensure("c")
	if err != nil {
		t.Fatal(err)
	}
	if got := accountsIn(p); got != "openai+ github-copilot groq+" && got != "github-copilot openai+ groq+" {
		t.Fatalf("%s", got)
	}
	evs, _, err := ensure("o")
	if err != nil {
		t.Fatal(err)
	}
	msg := evs[len(evs)-1].Msg
	if !strings.Contains(msg, "reusing the host OpenCode's ") || !strings.Contains(msg, "ChatGPT sign-in (me@example.com)") || !strings.Contains(msg, "Groq API key") || strings.Count(msg, "reusing") != 1 || !strings.Contains(msg, "api.openai.com") || !strings.Contains(msg, "expires in 2 h") {
		t.Errorf("message %q", msg)
	}
	for acct, want := range map[string]string{"github-copilot": "gho_FAKECOPILOT", "openai": "eyJFAKEACCESS", "groq": "gsk_FAKEKEY"} {
		b, err := os.ReadFile(StoreFor(home, opencode.Adapter{}, acct).Token)
		if err != nil || string(b) != want {
			t.Errorf("%s: %q %v", acct, b, err)
		}
	}
	_, p, err = ensure("x")
	if err == nil || !strings.Contains(err.Error(), "no xAI login") || !strings.Contains(err.Error(), "ChatGPT sign-in") || len(p.Warnings) != 1 {
		t.Errorf("xai: %v %q", err, p.Warnings)
	}
	filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), refresh) {
				t.Errorf("%s holds a secret it shouldn't", path)
			}
		}
		return nil
	})

	// The refresh loop checks each projected account: ChatGPT's near
	// expiry with nothing newer on the host is stale.
	r := RefresherFor(opencode.Adapter{}, srcs[opencode.Name], home)
	r.Now = func() time.Time { return now.Add(110 * time.Minute) }
	var notified []Status
	r.Notify = func(s Status) { notified = append(notified, s) }
	st, err := r.Check(context.Background())
	if err != nil || !st.Stale || st.Account != "openai" || len(notified) != 1 {
		t.Errorf("check %+v %v %v", st, err, notified)
	}
	list, err := HostLoginsOf(srcs)(opencode.Name)
	if err != nil || len(list) != 3 {
		t.Errorf("list %v %v", list, err)
	}
	if _, err := HostLoginsOf(srcs)("nobody"); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no source: %v", err)
	}
	if _, err := AccountsOf(context.Background(), Fallback{staticSource{}, srcs[opencode.Name]}); err != nil {
		t.Errorf("through a fallback: %v", err)
	}
	if _, err := (File{Path: store, Host: h}).Login(context.Background()); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no account named: %v", err)
	}
	// Status says which logins agents reuse: provider and kind.
	got := strings.Join(Reused(home, opencode.Adapter{}, now), "\n")
	if !strings.Contains(got, "reusing the host OpenCode's GitHub Copilot sign-in\n") || !strings.Contains(got, "ChatGPT sign-in (me@example.com), token expires in 2 h") ||
		strings.Contains(got, "FAKE") {
		t.Errorf("reused:\n%s", got)
	}
	_ = harness.ErrNoLogin
}
