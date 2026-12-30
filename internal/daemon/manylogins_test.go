package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
)

// Only the login that an agent's model needs is asked for: not one more that
// the host has and that ended, nor one that its harness has for a provider
// nobody knows.
func TestExtraLoginIsntAskedFor(t *testing.T) {
	h := newSignHome(t, "projects: {}\n")
	os.MkdirAll(filepath.Join(h.user, ".local/share/opencode"), 0o700)
	os.WriteFile(filepath.Join(h.user, ".local/share/opencode/auth.json"), []byte(fmt.Sprintf(
		`{"openrouter":{"type":"api","key":"FAKE-1"},"xai":{"type":"oauth","access":"FAKE-A","refresh":"FAKE-R","expires":%d},"own-llm":{"type":"api","key":"FAKE-2"}}`,
		time.Now().Add(-time.Hour).UnixMilli())), 0o600)
	for model, asks := range map[string]bool{"": false, "openrouter/x": false, "own-llm/x": false, "opencode/x-free": false, "groq/x": true} {
		m, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("projects:\n  p: { path: %s/one, harness: opencode, isolation: none, model: %q }\n", h.user, model)), h.user)
		if err != nil {
			t.Fatal(err)
		}
		s, err := spec.Resolve(m, "p")
		if err != nil {
			t.Fatal(err)
		}
		p, err := spec.PlanSpawn(s, spec.Env{Dir: h.home, TZ: "UTC", UserHome: h.user, HostExe: "/x/agentyard", HostLogins: creds.HostLoginsOf(h.d.srcs)})
		if err != nil {
			t.Fatal(err)
		}
		need := h.d.Login(t.Context(), s, p)
		if (need != nil) != asks || need != nil && need.State != signin.Missing {
			t.Errorf("model %q: %+v", model, need)
		}
	}
}

// An agent on another machine has this one's logins for the providers its own
// has none of, and gets what changes on either while it runs.
func TestForwardedLoginsFollow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its program is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte("#!/bin/sh\necho 99.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin") // nothing is installed
	l := newLender(t, true)
	l.write("user-b/.local/share/opencode/auth.json", `{"openrouter":{"type":"api","key":"sk-or-v1-fake-of-b"}}`)
	l.mesh(l.homeB, "/opencode, harness: opencode }", "/opencode, harness: opencode, isolation: none }")
	l.reload(l.b)
	if err := l.b.d.Broker.Up("opencode"); err != nil {
		t.Fatal(err)
	}
	has := func() string {
		b, err := os.ReadFile(filepath.Join(l.homeB, "state", "opencode", "opencode", "config", "agentyard-logins.json"))
		if err != nil {
			return ""
		}
		if strings.Contains(string(b), "fake") {
			t.Errorf("a real key: %s", b)
		}
		var f struct {
			Logins []struct{ IntegrationID string }
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Error(err)
		}
		var ids []string
		for _, l := range f.Logins {
			ids = append(ids, l.IntegrationID)
		}
		slices.Sort(ids)
		return strings.Join(ids, " ")
	}
	until := func(want string) {
		t.Helper()
		waitUntil(t, want, 30*time.Second, func() bool { return has() == want })
	}
	until("anthropic openai openrouter")
	token := func(id string) string {
		b, _ := os.ReadFile(filepath.Join(l.homeB, "secrets", "opencode-access-token."+id))
		return string(b)
	}
	if token("openrouter") != "sk-or-v1-fake-of-b" || token("openai") != "sk-fake-openai-of-a" {
		t.Error("whose the logins are")
	}
	launches := func() int { return len(l.b.agents.rex.Launches()) }
	waitUntil(t, "its first start", 20*time.Second, func() bool { return launches() > 0 }) // the logins are there just before
	was := launches()

	// Its machine's own changes; then this one's.
	l.write("user-b/.local/share/opencode/auth.json", `{"openrouter":{"type":"api","key":"sk-or-v1-fake-of-b"},"groq":{"type":"api","key":"gsk_fake-of-b"},"openai":{"type":"api","key":"sk-fake-openai-of-b"}}`)
	until("anthropic groq openai openrouter")
	waitUntil(t, "its machine's own before a forwarded one", 20*time.Second, func() bool { return token("openai") == "sk-fake-openai-of-b" })
	l.write("user-a/.local/share/opencode/auth.json", `{"deepseek":{"type":"api","key":"sk-fake-ds-of-a"}}`)
	l.b.d.lookAtForwarded() // else within a minute
	until("deepseek groq openai openrouter")
	waitUntil(t, "the copy of one that's gone deleted", 20*time.Second, func() bool { return token("anthropic") == "" })

	// The link goes: what it has goes on.
	l.link(false)
	l.b.d.lookAtForwarded()
	time.Sleep(3 * refreshEvery)
	if got := has(); got != "deepseek groq openai openrouter" {
		t.Errorf("with the link gone: %s", got)
	}
	if launches() != was {
		t.Error("it was restarted")
	}
}
