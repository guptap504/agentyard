package creds

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// Ensure reports which kind of credential each agent gets and when it
// expires, never the token or the key (no Keychain: fake sources only).
func TestEnsureReportsKindsNotSecrets(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+t.TempDir()+" }\n  b: { path: "+t.TempDir()+", auth: { claude: { api_key: env:MY_KEY } } }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expires := now.Add(8*time.Hour + 5*time.Minute).Truncate(time.Millisecond)
	pr := &Projector{Home: home, Sources: map[string]Source{claude.Name: staticSource{Login{AccessToken: fakeAccess, ExpiresAt: expires.UnixMilli()}}},
		Getenv: func(k string) string { return map[string]string{"MY_KEY": "sk-ant-api03-FAKEKEY"}[k] }, Now: func() time.Time { return now }}
	var evs []progress.Event
	for _, name := range []string{"a", "b"} {
		s, _ := spec.Resolve(m, name)
		p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
		if err != nil {
			t.Fatal(err)
		}
		rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), name, progress.OpUp, nil)
		if err := pr.Ensure(progress.With(context.Background(), rep), s, p); err != nil {
			t.Fatal(err)
		}
	}
	if len(evs) != 2 {
		t.Fatalf("events: %+v", evs)
	}
	if e := evs[0]; e.Step != progress.StepCreds || e.Status != progress.OK || e.Msg != "reusing the host Claude login, just re-read from the host; swapped in on egress to api.anthropic.com; "+ExpiryText(expires, now)+"; renewed whenever you use claude on the host" ||
		!strings.Contains(e.Msg, "expires in 8 h 5 min (") ||
		e.Detail["kind"] != "host_login" || e.Detail["expires"] != expires.UTC().Format(time.RFC3339) {
		t.Errorf("login: %q %v", e.Msg, e.Detail)
	}
	if e := evs[1]; e.Msg != "API key from config (env:MY_KEY), swapped in on egress to api.anthropic.com" || e.Detail["kind"] != "api_key" {
		t.Errorf("api key: %q %v", e.Msg, e.Detail)
	}
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), "FAKE") || strings.Contains(string(b), "sk-ant") {
		t.Errorf("a secret in the events: %s", b)
	}
}

func TestExpiryText(t *testing.T) {
	loc := time.Local
	now := time.Date(2026, 12, 18, 0, 15, 0, 0, loc)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{now.Add(34 * time.Minute), "expires in 34 min (00:49)"},
		{now.Add(20 * time.Second), "expires in under a minute (00:15)"},
		{now.Add(9*time.Hour + 5*time.Minute), "expires in 9 h 5 min (09:20)"},
		{now.Add(24 * time.Hour), "expires in 24 h (Dec 19 00:15)"},
		{now.Add(72 * time.Hour), "expires in 3 days (Dec 21 00:15)"},
		{now.Add(-3 * time.Minute), "expired 3 min ago (00:12)"},
	} {
		if got := ExpiryText(tc.at, now); got != tc.want {
			t.Errorf("ExpiryText(%v) = %q, want %q", tc.at.Sub(now), got, tc.want)
		}
	}
}
