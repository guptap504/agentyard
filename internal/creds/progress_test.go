package creds

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// Ensure reports which kind of credential each agent gets and when it
// expires, never the token or the key (no Keychain: fake sources only).
func TestEnsureReportsKindsNotSecrets(t *testing.T) {
	home := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+t.TempDir()+" }\n  b: { path: "+t.TempDir()+", auth: { claude: { api_key: env:MY_KEY } } }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(8 * time.Hour).Truncate(time.Millisecond)
	pr := &Projector{Home: home, Claude: staticSource{Login{AccessToken: fakeAccess, Meta: Meta{ExpiresAt: expires.UnixMilli()}}},
		Getenv: func(k string) string { return map[string]string{"MY_KEY": "sk-ant-api03-FAKEKEY"}[k] }}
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
	if e := evs[0]; e.Step != progress.StepCreds || e.Status != progress.OK || e.Msg != "reusing the host Claude login (expires "+expires.Local().Format("15:04")+"), just re-read from the host; swapped in on egress to api.anthropic.com" ||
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
