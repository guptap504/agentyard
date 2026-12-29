package creds

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// manyLogins is a home whose OpenCode agent "a" reuses the logins of a fake
// host store.
type manyLogins struct {
	t     *testing.T
	home  string
	store string
	srcs  map[string]Source
	now   time.Time
	model string
	said  []progress.Event
}

func newManyLogins(t *testing.T, rows ...[2]string) *manyLogins {
	store := fakeOpenCode(t, rows...)
	return &manyLogins{t: t, home: t.TempDir(), store: store, now: time.Now(),
		srcs: map[string]Source{opencode.Name: File{Path: store, Host: opencode.Adapter{}.Auth().Host}}}
}

func (m *manyLogins) exec(q string, args ...any) {
	m.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(m.store, "opencode.db"))
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		m.t.Fatal(err)
	}
}

// lock has another program hold the store until the test, or unlock, ends it.
func (m *manyLogins) lock() (unlock func()) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(m.store, "opencode.db"))
	if err != nil {
		m.t.Fatal(err)
	}
	conn, err := db.Conn(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := conn.ExecContext(m.t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		m.t.Fatal(err)
	}
	return func() {
		conn.ExecContext(context.Background(), "ROLLBACK")
		conn.Close()
		db.Close()
	}
}

func (m *manyLogins) plan(logins func(string) ([]Meta, error)) (*spec.Spec, *spec.Plan) {
	m.t.Helper()
	model := ""
	if m.model != "" {
		model = ", model: " + m.model
	}
	mesh, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+m.t.TempDir()+", harness: opencode"+model+" }\n"), "/home/me")
	if err != nil {
		m.t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, "a")
	if err != nil {
		m.t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: m.home, HostLogins: logins})
	if err != nil {
		m.t.Fatal(err)
	}
	return s, p
}

func (m *manyLogins) ensure(s *spec.Spec, p *spec.Plan) error {
	m.said = nil
	pr := &Projector{Home: m.home, Sources: m.srcs, Now: func() time.Time { return m.now }}
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { m.said = append(m.said, e) }), "a", progress.OpUp, nil)
	return pr.Ensure(progress.With(context.Background(), rep), s, p)
}

func (m *manyLogins) text() string {
	var out []string
	for _, e := range m.said {
		out = append(out, string(e.Status)+" "+e.Msg)
	}
	return strings.Join(out, "\n")
}

func (m *manyLogins) copies() string {
	var out []string
	for _, st := range accountStores(StoreNamed(m.home, opencode.Name)) {
		out = append(out, st.Account)
	}
	return strings.Join(out, " ")
}

// One that an agent doesn't need never holds its start up: it goes on without
// it, and says so. The one its model needs does.
func TestExtraLoginsHoldNothingUp(t *testing.T) {
	past, key := time.Now().Add(-time.Hour).UnixMilli(), `{"type":"key","key":"FAKE"}`
	ended := fmt.Sprintf(`{"type":"oauth","methodID":"device","access":"FAKE-A","refresh":"FAKE-R","expires":%d}`, past)
	m := newManyLogins(t, [2]string{"openrouter", key}, [2]string{"xai", ended}, [2]string{"groq", key})
	s, p := m.plan(HostLoginsOf(m.srcs))
	m.exec("DELETE FROM credential WHERE integration_id = 'groq'") // between the plan and the start
	if err := m.ensure(s, p); err != nil {
		t.Fatal(err)
	}
	if got := accountsIn(p); got != "xai+? openrouter groq+?" {
		t.Errorf("%s", got)
	}
	for _, want := range []string{"info going on without the xAI sign-in: it expired 1 h ago", "info going on without the Groq API key: ", "ok reusing the host OpenCode's OpenRouter API key"} {
		if !strings.Contains(m.text(), want) {
			t.Errorf("no %q in:\n%s", want, m.text())
		}
	}
	m.model = "groq/x"
	s, p = m.plan(HostLoginsOf(m.srcs))
	if err := m.ensure(s, p); err == nil || !strings.Contains(err.Error(), "no Groq login") {
		t.Errorf("the one its model needs: %v", err)
	}
}

// While another program holds the store's lock, a daemon's plans and starts
// go on with the logins there were; a store with none any more has none.
func TestLoginsWhileTheStoreIsLocked(t *testing.T) {
	t.Parallel() // it waits for the lock, each time
	m := newManyLogins(t, [2]string{"openrouter", `{"type":"key","key":"FAKE-1"}`}, [2]string{"opencode", `{"type":"key","key":"FAKE-2"}`})
	known := KnownLogins(m.home, m.srcs)
	s, p := m.plan(known)
	if err := m.ensure(s, p); err != nil {
		t.Fatal(err)
	}
	was := accountsIn(p)
	unlock := m.lock()
	for name, logins := range map[string]func(string) ([]Meta, error){"known": known, "another daemon's": KnownLogins(m.home, m.srcs)} {
		s, p := m.plan(logins)
		if got := accountsIn(p); got != was {
			t.Errorf("%s: %q while it's locked, was %q", name, got, was)
		}
		if err := m.ensure(s, p); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got := accountsIn(p); got != was {
			t.Errorf("%s: started with %q", name, got)
		}
	}
	// Its refresh loop deletes nothing then.
	r := RefresherFor(opencode.Adapter{}, m.srcs[opencode.Name], m.home)
	r.Check(context.Background())
	if got := m.copies(); got != "opencode openrouter" {
		t.Errorf("the copies while it's locked: %q", got)
	}
	unlock()
	m.exec("DELETE FROM credential")
	if ms, err := known(opencode.Name); len(ms) != 0 {
		t.Errorf("none any more: %v %v", ms, err)
	}
	if _, err := known("nobody"); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no source: %v", err)
	}
}

// The refresh loop deletes the copy of a login that the user removed on the
// host, keeps the others, and says nothing of one that no agent needs when it
// ends.
func TestCopiesFollowTheHost(t *testing.T) {
	soon := time.Now().Add(time.Hour)
	m := newManyLogins(t, [2]string{"openrouter", `{"type":"key","key":"FAKE-1"}`},
		[2]string{"xai", fmt.Sprintf(`{"type":"oauth","methodID":"device","access":"FAKE-A","refresh":"FAKE-R","expires":%d}`, soon.UnixMilli())},
		[2]string{"groq", `{"type":"key","key":"FAKE-3"}`})
	s, p := m.plan(HostLoginsOf(m.srcs))
	if err := m.ensure(s, p); err != nil {
		t.Fatal(err)
	}
	var told []Status
	r := RefresherFor(opencode.Adapter{}, m.srcs[opencode.Name], m.home)
	r.Notify = func(s Status) { told = append(told, s) }
	r.Now = func() time.Time { return soon.Add(-time.Minute) }
	r.Spare = func(account string) bool { return account != "openrouter" }
	m.exec("DELETE FROM credential WHERE integration_id = 'groq'")
	st, err := r.Check(context.Background())
	if err != nil || st.Stale || len(told) != 0 {
		t.Errorf("one no agent needs: %+v %v %v", st, err, told)
	}
	if got := m.copies(); got != "openrouter xai" {
		t.Errorf("copies %q", got)
	}
	if _, err := os.Stat(StoreFor(m.home, opencode.Adapter{}, "groq").Meta); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its fields are there still: %v", err)
	}
	r.Spare = nil
	if st, _ := r.Check(context.Background()); !st.Stale || len(told) != 1 {
		t.Errorf("one an agent needs: %+v %v", st, told)
	}

	// Another account of the same provider in its place, then a key instead
	// of the sign-in: the copy is the host's active one.
	m.exec("UPDATE credential SET value = ? WHERE integration_id = 'xai'", `{"type":"key","key":"FAKE-KEY"}`)
	if _, err := r.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(StoreFor(m.home, opencode.Adapter{}, "xai").Token)
	if meta, _, _ := ReadMetaAt(StoreFor(m.home, opencode.Adapter{}, "xai")); string(b) != "FAKE-KEY" || meta.TokenType != "key" {
		t.Errorf("another kind: %s", meta.TokenType)
	}
}

// Another computer's logins fill in for the providers this one has none of;
// while it's away, or can't say, those from before go on, and one that it has
// no more is deleted.
func TestForwardedPerProvider(t *testing.T) {
	m := newManyLogins(t, [2]string{"openrouter", `{"type":"key","key":"FAKE-OWN"}`})
	theirs := []string{"openrouter", "groq", "opencode"}
	var fail error
	fw := Forwarded{Home: m.home, Adapter: opencode.Adapter{}, Ask: func(_ context.Context, account string, list bool) (Login, []Meta, error) {
		if fail != nil {
			return Login{}, nil, fail
		}
		var ms []Meta
		for _, id := range theirs {
			ms = append(ms, Meta{AuthMethod: id, TokenType: "key", Via: "studio"})
		}
		if list {
			return Login{}, ms, nil
		}
		if !slices.Contains(theirs, account) {
			return Login{}, nil, errors.New("no login of it here")
		}
		return Login{AccessToken: "FAKE-THEIRS-" + account, Meta: Meta{AuthMethod: account, TokenType: "key", Via: "studio"}}, nil, nil
	}}
	own := m.srcs[opencode.Name]
	m.srcs[opencode.Name] = Fallback{own, fw}
	known := KnownLogins(m.home, m.srcs)
	s, p := m.plan(known)
	if err := m.ensure(s, p); err != nil {
		t.Fatal(err)
	}
	if got := accountsIn(p); got != "opencode+ openrouter groq+" {
		t.Fatalf("%s", got)
	}
	for id, want := range map[string]string{"openrouter": "FAKE-OWN", "groq": "FAKE-THEIRS-groq", "opencode": "FAKE-THEIRS-opencode"} {
		if b, _ := os.ReadFile(StoreFor(m.home, opencode.Adapter{}, id).Token); string(b) != want {
			t.Errorf("%s: %s", id, b)
		}
	}
	if !strings.Contains(m.text(), "using studio's OpenCode's OpenCode Zen (and Go) API key and Groq API key, forwarded") || !strings.Contains(m.text(), "reusing the host OpenCode's OpenRouter API key") {
		t.Errorf("Activity:\n%s", m.text())
	}

	r := RefresherFor(opencode.Adapter{}, m.srcs[opencode.Name], m.home)
	r.Reread = true
	was := accountsIn(p)
	for _, fail = range []error{ErrAway, context.DeadlineExceeded, errors.New("its store is busy")} {
		_, p := m.plan(known)
		if got := accountsIn(p); got != was {
			t.Errorf("%v: %s", fail, got)
		}
		r.Check(context.Background())
		if got := m.copies(); got != "groq opencode openrouter" {
			t.Errorf("%v: copies %s", fail, got)
		}
	}
	fail = nil
	theirs = []string{"opencode"}
	r.Check(context.Background())
	if got := m.copies(); got != "opencode openrouter" {
		t.Errorf("one it has no more: %s", got)
	}
	theirs = nil
	r.Check(context.Background())
	if _, p = m.plan(known); accountsIn(p) != "openrouter" || m.copies() != "openrouter" {
		t.Errorf("none any more: %s, copies %s", accountsIn(p), m.copies())
	}
}
