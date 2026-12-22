package codex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

const (
	fakeKeyLogin  = `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-proj-FAKE-key-0123456789","tokens":null}`
	fakeChatLogin = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":"x.e30.y","access_token":"fake-chatgpt-access","refresh_token":"FAKE-REFRESH-never-kept","account_id":"acct-1"}}`
)

func TestFindLoginEveryStorePerOS(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		home := t.TempDir()
		// The file store (the default), an API key and a sign-in.
		for _, tc := range []struct{ rec, tok, kind string }{{fakeKeyLogin, "sk-proj-FAKE-key-0123456789", harness.KindAPIKey}, {fakeChatLogin, "fake-chatgpt-access", harness.KindOAuth}} {
			h := hostenvtest.New(goos, home)
			h.Put(".codex/auth.json", tc.rec)
			l, err := FindLogin(ctx, h)
			if err != nil || l.AccessToken != tc.tok || l.Kind != tc.kind || !strings.HasSuffix(filepath.ToSlash(l.From), ".codex/auth.json") {
				t.Errorf("%s file %q: %+v, %v", goos, tc.kind, l.LoginMeta, err)
			}
			if strings.Contains(l.String()+l.From, "FAKE-REFRESH") {
				t.Error("the refresh token was kept")
			}
		}
		// CODEX_HOME moves it.
		h := hostenvtest.New(goos, home)
		alt := filepath.Join(home, "alt")
		h.Env["CODEX_HOME"] = alt
		h.Put(filepath.Join(alt, "auth.json"), fakeKeyLogin)
		if l, err := FindLogin(ctx, h); err != nil || l.Kind != harness.KindAPIKey {
			t.Errorf("%s CODEX_HOME: %+v, %v", goos, l.LoginMeta, err)
		}
		// The keyring store: the OS store's item for this home.
		h = hostenvtest.New(goos, home)
		h.Put(".codex/config.toml", `cli_auth_credentials_store = "keyring"`)
		acct := keyringAccount(filepath.Join(home, ".codex"))
		item := harness.SecretItem{Service: "Codex Auth", Account: acct, Attrs: []string{"service", "Codex Auth", "username", acct}}
		h.Secrets[hostenvtest.Key(goos, item)] = fakeChatLogin
		l, err := FindLogin(ctx, h)
		if goos == "windows" {
			if err == nil || !strings.Contains(err.Error(), "encrypted store") {
				t.Errorf("windows keyring: %v", err)
			}
		} else if err != nil || l.AccessToken != "fake-chatgpt-access" || !strings.Contains(l.From, "Codex Auth") {
			t.Errorf("%s keyring: %+v, %v", goos, l.LoginMeta, err)
		}
		// auto: the keyring, else the file.
		h = hostenvtest.New(goos, home)
		h.Put(".codex/config.toml", `cli_auth_credentials_store = "auto"`)
		h.Put(".codex/auth.json", fakeKeyLogin)
		if l, err := FindLogin(ctx, h); err != nil || l.Kind != harness.KindAPIKey {
			t.Errorf("%s auto falls back to the file: %+v, %v", goos, l.LoginMeta, err)
		}
	}
}

func TestKeyringAccountIsCodexs(t *testing.T) {
	dir := t.TempDir()
	real, _ := filepath.EvalSymlinks(dir)
	sum := sha256.Sum256([]byte(real))
	if got := keyringAccount(dir); got != "cli|"+hex.EncodeToString(sum[:])[:16] {
		t.Errorf("account %q", got)
	}
}

func TestFindLoginRefusesWhatItCantSwap(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, config, env, want string
	}{
		{"custom provider", `model_provider = "azure"`, "", `model provider "azure"`},
		{"gateway", `openai_base_url = "https://gateway.example.test/v1"`, "", "gateway.example.test"},
		{"access token", "", "CODEX_ACCESS_TOKEN", "CODEX_ACCESS_TOKEN"},
		{"forced", `forced_login_method = "chatgpt"`, "", "forced_login_method"},
	} {
		h := hostenvtest.New("linux", "/home/u")
		h.Put(".codex/auth.json", fakeKeyLogin)
		if tc.config != "" {
			h.Put(".codex/config.toml", tc.config)
		}
		if tc.env != "" {
			h.Env[tc.env] = "fake"
		}
		_, err := FindLogin(ctx, h)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.name != "forced" && (errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), "api_key") && tc.name != "gateway") {
			t.Errorf("%s: not a clear refusal: %v", tc.name, err)
		}
	}
	h := hostenvtest.New("linux", "/home/u")
	if _, err := FindLogin(ctx, h); !errors.Is(err, harness.ErrNoLogin) {
		t.Errorf("no login: %v", err)
	}
}
