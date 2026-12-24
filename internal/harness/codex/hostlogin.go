package codex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
)

// The host Codex's own logins (Codex 0.179, codex-rs login/src/auth):
//
//   - its home is $CODEX_HOME, else ~/.codex, on every OS;
//   - config.toml's cli_auth_credentials_store says where auth.json's
//     record is: "file" (the default) is $CODEX_HOME/auth.json; "keyring"
//     the OS store (service "Codex Auth", account "cli|" and the first 16
//     hex digits of the sha256 of the canonical home path); "auto" the
//     keyring, then the file; "ephemeral" nowhere agentyard can read;
//   - the record is a ChatGPT sign-in (auth_mode chatgpt: tokens) or an
//     API key (auth_mode apikey: OPENAI_API_KEY), each reused; a personal
//     access token, an agent identity and Bedrock keys aren't;
//   - CODEX_ACCESS_TOKEN in the environment comes before any store, and
//     OPENAI_API_KEY there isn't a login (Codex only offers it at sign-in);
//   - model_provider (or openai_base_url) other than OpenAI's sends the
//     login elsewhere, which reuse doesn't follow.
const (
	keyringService = "Codex Auth"
	accessTokenEnv = "CODEX_ACCESS_TOKEN"
)

// ErrNotReusable says the host Codex's login is one agentyard can't swap
// in for an agent (it says which, and what to use instead).
var errNotReusable = harness.NotReusable("the host Codex login can't be reused")

// hostConfig is what config.toml says about the login.
type hostConfig struct {
	Store    string `toml:"cli_auth_credentials_store"`
	Provider string `toml:"model_provider"`
	BaseURL  string `toml:"openai_base_url"`
	Forced   string `toml:"forced_login_method"`
}

// homeOf is the host Codex's home as Find reads it: $CODEX_HOME, else
// ~/.codex.
func homeOf(h harness.HostEnv) string {
	if v := h.Getenv(HomeEnv); v != "" {
		return v
	}
	return filepath.Join(h.Home(), ".codex")
}

// keyringAccount is Codex's keyring account for its home: "cli|" and the
// first 16 hex digits of the sha256 of the canonical path.
func keyringAccount(home string) string {
	if p, err := filepath.EvalSymlinks(home); err == nil {
		home = p
	}
	if p, err := filepath.Abs(home); err == nil {
		home = p
	}
	sum := sha256.Sum256([]byte(home))
	return "cli|" + hex.EncodeToString(sum[:])[:16]
}

// FindLogin is the login the host Codex would use (HostLogin.Find).
func FindLogin(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	if h.Getenv(accessTokenEnv) != "" {
		return harness.Login{}, fmt.Errorf("%w: the host Codex uses %s (a personal access token or an agent identity), which agentyard can't swap in for an agent: set auth: { codex: { api_key: <ref> } } with an OpenAI API key, or mode: login", errNotReusable, accessTokenEnv)
	}
	home := homeOf(h)
	var cfg hostConfig
	if b, err := h.ReadFile(filepath.Join(home, ConfigFile)); err == nil {
		// A config Codex can't read either: its defaults.
		_, _ = toml.Decode(string(b), &cfg)
	}
	if p := cfg.Provider; p != "" && p != "openai" {
		return harness.Login{}, fmt.Errorf("%w: the host Codex sends to the model provider %q (model_provider in config.toml), and agentyard reuses only Codex's OpenAI logins: set auth: { codex: { api_key: <ref> } } with an OpenAI API key, or mode: login", errNotReusable, p)
	}
	if u := cfg.BaseURL; u != "" && !strings.Contains(u, APIHost) && !strings.Contains(u, ChatGPTHost) {
		return harness.Login{}, fmt.Errorf("%w: the host Codex sends to %s (openai_base_url in config.toml), which agentyard can't swap a key for", errNotReusable, u)
	}
	auth := filepath.Join(home, AuthFile)
	file := func() (harness.Login, error) {
		b, err := h.ReadFile(auth)
		if err != nil {
			return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: no %s (sign in with codex on this machine once)", harness.ErrNoLogin, auth), harness.FilePlace(auth))
		}
		defer clear(b)
		l, err := parseFound(b, cfg.Forced)
		l.From = auth
		return l, err
	}
	keyring := func() (harness.Login, error) {
		if h.GOOS() == "windows" {
			// Codex keeps it encrypted there (secrets/codex_auth.age).
			return harness.Login{}, fmt.Errorf("%w: the host Codex keeps its login in its encrypted store on Windows (cli_auth_credentials_store = %q), which agentyard can't read: set it to \"file\", or an api_key", errNotReusable, cfg.Store)
		}
		acct := keyringAccount(home)
		b, err := h.Secret(ctx, harness.SecretItem{Service: keyringService, Account: acct,
			Attrs: []string{"service", keyringService, "username", acct}})
		if err != nil {
			return harness.Login{}, err
		}
		defer clear(b)
		l, err := parseFound(b, cfg.Forced)
		l.From = "the " + storeName(h.GOOS()) + " (" + keyringService + ")"
		return l, err
	}
	switch cfg.Store {
	case "keyring":
		return keyring()
	case "auto":
		l, kerr := keyring()
		if kerr == nil {
			return l, nil
		}
		l, err := file()
		if err != nil && harness.IsMissing(err) {
			err = harness.Nowhere(err, harness.PlacesOf(errors.Join(kerr, err))...)
		}
		return l, err
	case "ephemeral":
		return harness.Login{}, fmt.Errorf("%w: the host Codex keeps its login in memory only (cli_auth_credentials_store = \"ephemeral\")", harness.ErrNoLogin)
	}
	return file()
}

func storeName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS Keychain"
	case "windows":
		return "Credential Manager"
	}
	return "Secret Service"
}

// parseFound reads an auth.json record as Find does: forced_login_method
// keeps Codex to one kind ("chatgpt" or "api").
func parseFound(b []byte, forced string) (harness.Login, error) {
	l, err := ParseLogin(b)
	if err != nil {
		return l, err
	}
	switch {
	case forced == "chatgpt" && l.Kind == harness.KindAPIKey,
		forced == "api" && l.Kind == harness.KindOAuth:
		return harness.Login{}, fmt.Errorf("%w: the host Codex's login is %s, which forced_login_method = %q refuses", harness.ErrNoLogin, harness.KindText(l.Kind), forced)
	}
	return l, nil
}
