package copilot

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

const (
	fakeOAuthTok = "gho_FAKEoauthTOKEN0123456789"
	fakePAT      = "github_pat_FAKE0123456789abcdef"
	fakeConfig   = `// Copilot writes this header
{"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"loggedInUsers":[{"host":"https://github.com","login":"octo"}]}`
)

func TestFindLoginEverySourcePerOS(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		home := "/home/me"
		if goos == "windows" {
			home = `C:\Users\me`
		}
		check := func(name string, h *hostenvtest.Fake, tok, from string) {
			t.Helper()
			l, err := FindLogin(ctx, h)
			if err != nil || l.AccessToken != tok || !strings.Contains(l.From, from) {
				t.Errorf("%s %s: %q from %q, %v", goos, name, l.AccessToken, l.From, err)
			}
		}
		// The OS store, by the account config.json names.
		acct := "https://github.com:octo"
		for i, it := range []harness.SecretItem{
			{Service: "copilot-cli", Account: acct, Attrs: []string{"service", "copilot-cli", "account", acct}, Target: "copilot-cli/" + acct},
			{Service: "copilot-cli", Account: acct, Attrs: []string{"service", "copilot-cli", "username", acct}, Target: acct + ".copilot-cli"},
		} {
			if goos == "darwin" && i > 0 {
				continue
			}
			h := hostenvtest.New(goos, home)
			h.Put(".copilot/config.json", fakeConfig)
			h.Secrets[hostenvtest.Key(goos, it)] = fakeOAuthTok
			check("store", h, fakeOAuthTok, "copilot-cli")
		}
		// Plain text in config.json, either key; COPILOT_HOME moves it.
		for _, key := range []string{"authTokens", "copilotTokens"} {
			h := hostenvtest.New(goos, home)
			h.Env["COPILOT_HOME"] = home + "/alt"
			h.Put(home+"/alt/config.json", `{"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"`+key+`":{"https://github.com:octo":{"token":"`+fakePAT+`"}}}`)
			check(key, h, fakePAT, "alt")
			// As Copilot writes it: the token a plain string.
			h.Put(home+"/alt/config.json", `{"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"`+key+`":{"https://github.com:octo":"`+fakePAT+`"}}`)
			check(key+" string", h, fakePAT, "alt")
		}
		// The variables, in Copilot's order, over the store.
		h := hostenvtest.New(goos, home)
		h.Put(".copilot/config.json", fakeConfig)
		h.Env["GITHUB_TOKEN"] = "ghu_FAKEgithubTOKEN0123"
		check("GITHUB_TOKEN", h, "ghu_FAKEgithubTOKEN0123", "GITHUB_TOKEN")
		h.Env["GH_TOKEN"] = fakePAT
		check("GH_TOKEN", h, fakePAT, "GH_TOKEN")
		h.Env["COPILOT_GITHUB_TOKEN"] = fakeOAuthTok
		check("COPILOT_GITHUB_TOKEN", h, fakeOAuthTok, "COPILOT_GITHUB_TOKEN")
		// GITHUB_ASKPASS, then gh.
		h = hostenvtest.New(goos, home)
		h.Env["GITHUB_ASKPASS"] = "/opt/askpass"
		h.Helpers["/opt/askpass"], h.Helpers["'/opt/askpass'"], h.Helpers[`"/opt/askpass"`] = fakePAT, fakePAT, fakePAT
		check("askpass", h, fakePAT, "GITHUB_ASKPASS")
		h = hostenvtest.New(goos, home)
		h.Helpers["gh auth token --hostname github.com"] = fakeOAuthTok
		check("gh", h, fakeOAuthTok, "GitHub CLI")
		// Nothing.
		if _, err := FindLogin(ctx, hostenvtest.New(goos, home)); !errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s nothing: %v", goos, err)
		}
	}
}

func TestFindLoginRefuses(t *testing.T) {
	ctx := context.Background()
	h := hostenvtest.New("linux", "/home/me")
	h.Env["GH_TOKEN"] = "ghp_FAKEclassicTOKEN012345"
	if _, err := FindLogin(ctx, h); err == nil || !strings.Contains(err.Error(), "classic") {
		t.Errorf("classic token: %v", err)
	}
	for _, tc := range []struct{ k, v, want string }{
		{"COPILOT_GH_HOST", "https://acme.ghe.com", "acme.ghe.com"},
		{"GH_HOST", "acme.ghe.com", "acme.ghe.com"},
		{"COPILOT_PROVIDER_BASE_URL", "https://llm.example.test", "model provider"},
	} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env[tc.k] = tc.v
		h.Env["GH_TOKEN"] = fakePAT
		_, err := FindLogin(ctx, h)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "api_key") || errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s: %v", tc.k, err)
		}
	}
	h = hostenvtest.New("linux", "/home/me")
	h.Env["GH_HOST"] = "github.com"
	h.Env["GH_TOKEN"] = fakePAT
	if _, err := FindLogin(ctx, h); err != nil {
		t.Errorf("GH_HOST github.com: %v", err)
	}
	h = hostenvtest.New("linux", "/home/me")
	h.Put(".copilot/config.json", `{"lastLoggedInUser":{"host":"https://acme.ghe.com","login":"octo"}}`)
	if _, err := FindLogin(ctx, h); err == nil || !strings.Contains(err.Error(), "acme.ghe.com") {
		t.Errorf("an enterprise login: %v", err)
	}
}
