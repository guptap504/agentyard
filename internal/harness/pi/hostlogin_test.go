package pi

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

const fakeAnthropic = `"anthropic":{"type":"oauth","access":"sk-ant-oat01-FAKEaccess","refresh":"sk-ant-ort01-FAKE-REFRESH","expires":4102444800000}`

func TestFindLoginEveryKind(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		check := func(name string, h *hostenvtest.Fake, tok, kind, prov, from string) {
			t.Helper()
			l, err := FindLogin(ctx, h)
			if err != nil || l.AccessToken != tok || l.Kind != kind || l.AuthMethod != prov || !strings.Contains(l.From, from) {
				t.Errorf("%s %s: %q %q %q from %q, %v", goos, name, l.AccessToken, l.Kind, l.AuthMethod, l.From, err)
			}
			if strings.Contains(l.String()+l.From, "FAKE-REFRESH") {
				t.Error("the refresh token was kept")
			}
		}
		h := hostenvtest.New(goos, "/home/me")
		h.Put(".pi/agent/auth.json", "{"+fakeAnthropic+"}")
		check("anthropic sign-in", h, "FAKEaccess", harness.KindOAuth, "anthropic", "anthropic entry")
		// A stored key, literal, from a variable, from a command.
		for _, key := range []string{"sk-proj-FAKEkey", "$MY_OPENAI", "${MY_OPENAI}", "!fake-pass openai"} {
			h := hostenvtest.New(goos, "/home/me")
			h.Env["MY_OPENAI"] = "sk-proj-FAKEkey"
			h.Helpers["fake-pass openai"] = "sk-proj-FAKEkey"
			h.Put(".pi/agent/auth.json", `{"openai":{"type":"api_key","key":"`+key+`"}}`)
			check("openai key "+key, h, "sk-proj-FAKEkey", harness.KindAPIKey, "openai", "openai entry")
		}
		// defaultProvider picks among several; else pi's own order.
		h = hostenvtest.New(goos, "/home/me")
		h.Put(".pi/agent/auth.json", `{`+fakeAnthropic+`,"groq":{"type":"api_key","key":"gsk_FAKE"}}`)
		check("pi's order", h, "FAKEaccess", harness.KindOAuth, "anthropic", "anthropic")
		h.Put(".pi/agent/settings.json", `{"defaultProvider":"groq","defaultModel":"x"}`)
		check("defaultProvider", h, "gsk_FAKE", harness.KindAPIKey, "groq", "groq entry")
		// Variables, when auth.json has none for the provider; stored first.
		h = hostenvtest.New(goos, "/home/me")
		h.Env["ANTHROPIC_API_KEY"] = "sk-ant-api03-FAKEenv"
		check("anthropic env", h, "sk-ant-api03-FAKEenv", harness.KindAPIKey, "anthropic", "ANTHROPIC_API_KEY")
		h.Env["ANTHROPIC_AUTH_TOKEN"] = "FAKEbearer"
		check("anthropic bearer", h, "FAKEbearer", harness.KindBearer, "anthropic", "ANTHROPIC_AUTH_TOKEN")
		h.Put(".pi/agent/auth.json", "{"+fakeAnthropic+"}")
		check("stored over env", h, "FAKEaccess", harness.KindOAuth, "anthropic", "entry")
		h = hostenvtest.New(goos, "/home/me")
		h.Env["XAI_API_KEY"] = "xai-FAKE"
		check("xai env", h, "xai-FAKE", harness.KindAPIKey, "xai", "XAI_API_KEY")
		// PI_CODING_AGENT_DIR moves it; OpenRouter's sign-in is a key.
		h = hostenvtest.New(goos, "/home/me")
		h.Env["PI_CODING_AGENT_DIR"] = "/srv/pi"
		h.Put("/srv/pi/auth.json", `{"openrouter":{"type":"oauth","access":"sk-or-FAKE","refresh":"x","expires":9007199254740991}}`)
		check("openrouter", h, "sk-or-FAKE", harness.KindAPIKey, "openrouter", filepath.FromSlash("/srv/pi"))
		if _, err := FindLogin(ctx, hostenvtest.New(goos, "/home/me")); !errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s nothing: %v", goos, err)
		}
	}
}

func TestFindLoginRenewsAnthropicNearExpiry(t *testing.T) {
	h := hostenvtest.New("linux", "/home/me")
	h.Put(".pi/agent/auth.json", `{"anthropic":{"type":"oauth","access":"sk-ant-oat01-OLD","refresh":"r","expires":1}}`)
	l, err := FindLogin(context.Background(), h)
	if err != nil || l.AccessToken != "OLD" {
		t.Fatalf("%v %v", l, err)
	}
	if len(h.Asked) != 1 || h.Asked[0] != "shell:pi auth print-bearer-token --provider anthropic --min-expiry 45m" {
		t.Errorf("renewal: %q", h.Asked)
	}
}

func TestFindLoginRefuses(t *testing.T) {
	for _, tc := range []struct{ auth, env, want string }{
		{`{"github-copilot":{"type":"oauth","access":"x","refresh":"y","expires":4102444800000}}`, "", "github-copilot's sign-in"},
		{`{"openai-codex":{"type":"oauth","access":"x","refresh":"y","expires":4102444800000}}`, "", "openai-codex's sign-in"},
		{`{"azure":{"type":"api_key","key":"k"}}`, "", "azure"},
		{"", "AWS_PROFILE", "amazon-bedrock"},
		{"", "GOOGLE_CLOUD_API_KEY", "google-vertex"},
	} {
		h := hostenvtest.New("linux", "/home/me")
		if tc.auth != "" {
			h.Put(".pi/agent/auth.json", tc.auth)
		}
		if tc.env != "" {
			h.Env[tc.env] = "fake"
		}
		_, err := FindLogin(context.Background(), h)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "api_key") || errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s: %v", tc.want, err)
		}
	}
}

// Reuse of the host pi's key: auth.json's entry for its provider reads
// the placeholder, bound for that provider's host only.
func TestReuseHostKeyPlan(t *testing.T) {
	for _, iso := range []string{harness.IsolationVM, harness.IsolationContainer, harness.IsolationNone} {
		in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), GuestState: "/state", Isolation: iso, Workdir: "/w", Model: "anthropic/claude-x",
			Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}},
			Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) {
				return harness.LoginMeta{Kind: harness.KindAPIKey, AuthMethod: "groq"}, true
			}}}
		c, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Credentials) != 1 || c.Credentials[0].Hosts[0] != "api.groq.com" || !c.Credentials[0].HostLogin || c.Credentials[0].Env != TokenEnv {
			t.Errorf("%s: %+v", iso, c.Credentials)
		}
		if iso != harness.IsolationNone && strings.Join(c.Egress, ",") != "api.groq.com" {
			t.Errorf("%s: egress %v", iso, c.Egress)
		}
		var auth string
		for _, f := range c.Files {
			if f.Rel == AuthFile {
				auth = f.Content
			}
		}
		if !strings.Contains(auth, `"groq"`) || !strings.Contains(auth, "${"+TokenEnv+"}") || strings.Contains(auth, "anthropic") {
			t.Errorf("%s: auth.json %s", iso, auth)
		}
		if len(c.Warnings) == 0 || !strings.Contains(c.Warnings[0], "groq") {
			t.Errorf("%s: no warning for the model's other provider: %v", iso, c.Warnings)
		}
	}
}
