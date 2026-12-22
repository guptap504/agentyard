package agy

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

const fakeRecord = `{"token":{"access_token":"ya29.FAKE-access","token_type":"Bearer","refresh_token":"1//FAKE-REFRESH","expiry":"2026-12-22T12:00:00Z"},"auth_method":"consumer","id_token_email":"me@example.com"}`

func TestFindLoginEveryStorePerOS(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		home := "/home/me"
		check := func(name string, h *hostenvtest.Fake, tok, kind, from string) {
			t.Helper()
			l, err := FindLogin(ctx, h)
			if err != nil || l.AccessToken != tok || l.Kind != kind || !strings.Contains(l.From, from) {
				t.Errorf("%s %s: %q %q from %q, %v", goos, name, l.AccessToken, l.Kind, l.From, err)
			}
			if strings.Contains(l.String()+l.From, "FAKE-REFRESH") {
				t.Error("the refresh token was kept")
			}
		}
		value := fakeRecord
		if goos == "darwin" {
			value = "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(fakeRecord))
		}
		for _, acct := range []string{"antigravity", "antigravity-unified"} {
			h := hostenvtest.New(goos, home)
			h.Secrets[hostenvtest.Key(goos, harness.SecretItem{Service: "gemini", Account: acct, Attrs: []string{"service", "gemini", "username", acct}, Target: "gemini:" + acct})] = value
			check("keyring "+acct, h, "ya29.FAKE-access", harness.KindOAuth, "gemini/"+acct)
		}
		// The file store, and its order when agy is told to use it.
		h := hostenvtest.New(goos, home)
		h.Put(".gemini/antigravity-cli/antigravity-oauth-token", fakeRecord)
		check("file", h, "ya29.FAKE-access", harness.KindOAuth, "antigravity-oauth-token")
		h.Env["AGY_CLI_FORCE_FILE_TOKEN_STORAGE"] = "1"
		h.Secrets[hostenvtest.Key(goos, harness.SecretItem{Service: "gemini", Account: "antigravity", Attrs: []string{"service", "gemini", "username", "antigravity"}, Target: "gemini:antigravity"})] = strings.Replace(value, "FAKE-access", "other", 1)
		check("forced file", h, "ya29.FAKE-access", harness.KindOAuth, "antigravity-oauth-token")
		// The Gemini API key, only with modelProvider gemini.
		h = hostenvtest.New(goos, home)
		h.Env["GEMINI_API_KEY"] = "AIzaFAKEkey"
		h.Put(".gemini/antigravity-cli/antigravity-oauth-token", fakeRecord)
		check("key alone does nothing", h, "ya29.FAKE-access", harness.KindOAuth, "oauth-token")
		h.Put(".gemini/antigravity-cli/settings.json", `{"modelProvider":"gemini"}`)
		check("api key", h, "AIzaFAKEkey", harness.KindAPIKey, "GEMINI_API_KEY")
		delete(h.Env, "GEMINI_API_KEY")
		if _, err := FindLogin(ctx, h); !errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
			t.Errorf("%s provider with no key: %v", goos, err)
		}
		// Gemini CLI's logins are never read.
		h = hostenvtest.New(goos, home)
		h.Put(".gemini/oauth_creds.json", `{"access_token":"ya29.GEMINI-CLI"}`)
		h.Secrets[hostenvtest.Key(goos, harness.SecretItem{Service: "gemini-cli-oauth", Account: "main-account"})] = fakeRecord
		if _, err := FindLogin(ctx, h); !errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s another harness's login was read: %v", goos, err)
		}
	}
}

func TestFindLoginRefuses(t *testing.T) {
	for _, k := range []string{"AGY_ADC_AUTH", "AGY_LLM_GATEWAY_URL"} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env[k] = "true"
		h.Put(".gemini/antigravity-cli/antigravity-oauth-token", fakeRecord)
		_, err := FindLogin(context.Background(), h)
		if err == nil || !strings.Contains(err.Error(), k) || !strings.Contains(err.Error(), "api_key") || errors.Is(err, harness.ErrNoLogin) {
			t.Errorf("%s: %v", k, err)
		}
	}
}

// The host's key: an API key login in the sandbox (modelProvider gemini,
// no token file), bound for the Gemini API only; unisolated, only when
// the user's shell exports it (agy otherwise reads its own login).
func TestReuseHostKey(t *testing.T) {
	meta := func() (harness.LoginMeta, bool) { return harness.LoginMeta{Kind: harness.KindAPIKey}, true }
	for _, iso := range []string{harness.IsolationVM, harness.IsolationContainer} {
		in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), GuestState: "/state", Isolation: iso, Workdir: "/workspace",
			Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}}, Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: meta}}
		c, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Credentials) != 1 || c.Credentials[0].Env != "GEMINI_API_KEY" || !c.Credentials[0].HostLogin || c.Credentials[0].Hosts[0] != APIKeyHost || strings.Join(c.Egress, ",") != APIKeyHost {
			t.Errorf("%s: %+v egress %v", iso, c.Credentials, c.Egress)
		}
		for _, f := range c.Files {
			if f.Rel == Token {
				t.Errorf("%s: a token file next to the key", iso)
			}
			if f.Rel == Settings && !strings.Contains(f.Content, `"modelProvider": "gemini"`) && !strings.Contains(f.Content, `"modelProvider":"gemini"`) {
				t.Errorf("%s: settings %s", iso, f.Content)
			}
		}
	}
	in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), Isolation: harness.IsolationNone, Workdir: "/p",
		Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}}, Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: meta}}
	if c, _ := (Adapter{}).Configure(in); c.AuthMode != harness.AuthReuse || len(c.Credentials) != 1 || c.Credentials[0].Prefix != "AIza" {
		t.Errorf("unisolated with the key exported: %s %+v", c.AuthMode, c.Credentials)
	}
	in.Auth.OwnLogin = true
	if c, _ := (Adapter{}).Configure(in); c.AuthMode != harness.AuthHost || len(c.Credentials) != 0 {
		t.Errorf("unisolated with its own login: %s %+v", c.AuthMode, c.Credentials)
	}
}
