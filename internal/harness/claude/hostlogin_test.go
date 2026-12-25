package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

const (
	fakeOAuth   = `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-FAKE-signin","refreshToken":"sk-ant-ort01-FAKE-REFRESH","expiresAt":1797600000000,"subscriptionType":"max"}}`
	fakeConsole = "sk-ant-api03-FAKE-console"
)

func homeOf(goos string) string {
	if goos == "windows" {
		return `C:\Users\me`
	}
	return "/home/me"
}

// Every kind of login Claude Code has, where it keeps it on each OS.
func TestFindLoginEveryKindPerOS(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		fresh := func() *hostenvtest.Fake {
			h := hostenvtest.New(goos, homeOf(goos))
			h.Env["USER"] = "me"
			return h
		}
		check := func(name string, h *hostenvtest.Fake, tok, kind, from string) {
			t.Helper()
			l, err := FindLogin(ctx, h)
			if err != nil || l.AccessToken != tok || l.Kind != kind || !strings.Contains(l.From, from) {
				t.Errorf("%s %s: %q kind %q from %q, %v", goos, name, l.AccessToken, l.Kind, l.From, err)
			}
			if strings.Contains(l.String()+l.From, "FAKE-REFRESH") {
				t.Errorf("%s %s: the refresh token was kept", goos, name)
			}
		}
		// The claude.ai sign-in.
		h := fresh()
		if goos == "darwin" {
			h.Secrets["keychain:Claude Code-credentials/me"] = fakeOAuth
			check("sign-in", h, "sk-ant-oat01-FAKE-signin", harness.KindOAuth, "macOS Keychain")
		}
		h = fresh()
		h.Put(".claude/.credentials.json", fakeOAuth)
		check("sign-in file", h, "sk-ant-oat01-FAKE-signin", harness.KindOAuth, ".credentials.json")
		if goos == "windows" {
			h = fresh()
			h.Env["CLAUDE_CODE_FORCE_WINDOWS_CREDMAN"] = "1"
			h.Secrets["wincred:Claude Code-credentials/claude-code-user"] = fakeOAuth
			check("credman", h, "sk-ant-oat01-FAKE-signin", harness.KindOAuth, "Credential Manager")
		}
		// The Console login's key.
		h = fresh()
		if goos == "darwin" {
			h.Secrets["keychain:Claude Code/me"] = fakeConsole
			check("console", h, fakeConsole, harness.KindAPIKey, "macOS Keychain, Claude Code")
		}
		h = fresh()
		h.Put(".claude.json", `{"primaryApiKey":"`+fakeConsole+`","projects":{}}`)
		h.Put(".claude/.credentials.json", fakeOAuth) // the key comes first
		check("console file", h, fakeConsole, harness.KindAPIKey, "primaryApiKey")
		// Variables, the helper and settings' env.
		h = fresh()
		h.Env["ANTHROPIC_API_KEY"] = "sk-ant-api03-FAKE-env"
		check("api key env", h, "sk-ant-api03-FAKE-env", harness.KindAPIKey, "ANTHROPIC_API_KEY in "+harness.EnvPlace(goos))
		h.Env["ANTHROPIC_AUTH_TOKEN"] = "FAKE-bearer"
		check("auth token wins", h, "FAKE-bearer", harness.KindBearer, "ANTHROPIC_AUTH_TOKEN")
		h = fresh()
		h.Put(".claude/settings.json", `{"apiKeyHelper":"my-key-helper --fake"}`)
		h.Helpers["my-key-helper --fake"] = "sk-ant-api03-FAKE-helper"
		h.Env["CLAUDE_CODE_OAUTH_TOKEN"] = "sk-ant-oat01-FAKE-long"
		check("helper over oauth token", h, "sk-ant-api03-FAKE-helper", harness.KindAPIKey, "apiKeyHelper")
		h = fresh()
		h.Env["CLAUDE_CODE_OAUTH_TOKEN"] = "sk-ant-oat01-FAKE-long"
		h.Put(".claude/.credentials.json", fakeOAuth)
		check("setup-token", h, "sk-ant-oat01-FAKE-long", harness.KindOAuth, "CLAUDE_CODE_OAUTH_TOKEN")
		h = fresh()
		h.Env["ANTHROPIC_API_KEY"] = "sk-ant-api03-FAKE-shell"
		h.Put(".claude/settings.json", `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-FAKE-settings"}}`)
		check("settings env over the shell", h, "sk-ant-api03-FAKE-settings", harness.KindAPIKey, "settings.json")
		h.Put(ManagedSettings[goos], `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-FAKE-managed"}}`)
		check("managed over user settings", h, "sk-ant-api03-FAKE-managed", harness.KindAPIKey, "managed-settings.json")
		// CLAUDE_CONFIG_DIR moves the files and suffixes the items.
		h = fresh()
		dir := homeOf(goos) + "/alt-claude"
		h.Env["CLAUDE_CONFIG_DIR"] = dir
		sum := sha256.Sum256([]byte(dir))
		if goos == "darwin" {
			h.Secrets["keychain:Claude Code-credentials-"+hex.EncodeToString(sum[:])[:8]+"/me"] = fakeOAuth
			check("config dir keychain", h, "sk-ant-oat01-FAKE-signin", harness.KindOAuth, "Claude Code-credentials-")
		} else {
			h.Put(dir+"/.credentials.json", fakeOAuth)
			check("config dir file", h, "sk-ant-oat01-FAKE-signin", harness.KindOAuth, "alt-claude")
		}
		// Nothing: a missing login, said as one.
		if _, err := FindLogin(ctx, fresh()); !errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s nothing: %v", goos, err)
		}
	}
}

// Backends a header swap can't serve are refused, saying which and what
// to use instead; they come first, as in Claude's own order.
func TestFindLoginRefusesWhatItCantSwap(t *testing.T) {
	for _, tc := range []struct{ env, val, want string }{
		{"CLAUDE_CODE_USE_BEDROCK", "1", "Amazon Bedrock"},
		{"CLAUDE_CODE_USE_VERTEX", "true", "Google Vertex AI"},
		{"CLAUDE_CODE_USE_FOUNDRY", "1", "Microsoft Foundry"},
		{"ANTHROPIC_BASE_URL", "https://llm-gateway.example.test", "gateway"},
		{"ANTHROPIC_PROFILE", "work", "Anthropic profile"},
	} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env[tc.env] = tc.val
		if tc.env != "ANTHROPIC_PROFILE" {
			h.Env["ANTHROPIC_API_KEY"] = "sk-ant-api03-FAKE"
		}
		_, err := FindLogin(context.Background(), h)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "api_key") || errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s: %v", tc.env, err)
		}
		if err != nil && strings.Contains(err.Error(), "FAKE") {
			t.Errorf("%s: the error holds the key", tc.env)
		}
	}
	h := hostenvtest.New("linux", "/home/me")
	h.Env["ANTHROPIC_BASE_URL"] = "https://api.anthropic.com"
	h.Env["CLAUDE_CODE_USE_BEDROCK"] = "0"
	h.Env["ANTHROPIC_API_KEY"] = "sk-ant-api03-FAKE"
	if l, err := FindLogin(context.Background(), h); err != nil || l.Kind != harness.KindAPIKey {
		t.Errorf("Anthropic's own URL and a disabled backend: %v", err)
	}
	// A helper that fails says how, not what it printed.
	h = hostenvtest.New("linux", "/home/me")
	h.Put(".claude/settings.json", `{"apiKeyHelper":"broken-helper"}`)
	if _, err := FindLogin(context.Background(), h); err == nil || !strings.Contains(err.Error(), "apiKeyHelper") {
		t.Errorf("a failed helper: %v", err)
	}
}
