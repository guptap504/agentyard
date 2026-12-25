package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The host Claude Code's logins, in its own order (code.claude.com/docs
// authentication, "Authentication precedence"; storage from Claude Code's
// cli.js, 1.0 to 2.0, and 2.1.351's own strings):
//
//  1. a cloud provider (CLAUDE_CODE_USE_BEDROCK, _VERTEX, _FOUNDRY):
//     each sends to a host of the user's region or resource, or signs its
//     requests, so it isn't reused in a sandbox (unisolated, Claude uses
//     it itself);
//  2. ANTHROPIC_AUTH_TOKEN: a bearer token;
//  3. ANTHROPIC_API_KEY: an API key;
//  4. apiKeyHelper in its settings: a key the helper prints, run on the
//     host as Claude would (sh -c; cmd /c on Windows);
//  5. CLAUDE_CODE_OAUTH_TOKEN: a long-lived sign-in token (setup-token);
//  6. an Anthropic profile (ANTHROPIC_PROFILE, federation): not reused;
//  7. its /login: a Console API key (the Keychain item "Claude Code", or
//     primaryApiKey in .claude.json), or the claude.ai sign-in (the
//     Keychain item "Claude Code-credentials", or .credentials.json).
//
// The environment is the user's login shell's, with the env blocks of
// the user's and the managed settings over it (as Claude applies them).
// CLAUDE_CONFIG_DIR moves its files, and suffixes its Keychain items
// with "-" and 8 hex digits of the dir's sha256. ANTHROPIC_BASE_URL
// pointing anywhere but api.anthropic.com is a gateway, not reused.

// Variables Claude reads its credentials from (HostLogin.EnvKeys).
var envKeys = []string{authTok, apiKeyEnv, oauthEnv}

// Variables that put Claude on a cloud provider (HostLogin.BackendKeys).
var cloudKeys = []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}

var cloudName = map[string]string{"CLAUDE_CODE_USE_BEDROCK": "Amazon Bedrock", "CLAUDE_CODE_USE_VERTEX": "Google Vertex AI", "CLAUDE_CODE_USE_FOUNDRY": "Microsoft Foundry"}

// errNotReusable is a host login agentyard can't swap in for an agent.
var errNotReusable = harness.NotReusable("the host Claude login can't be reused")

// ManagedSettings is Claude Code's managed settings file per OS.
var ManagedSettings = map[string]string{
	"darwin":  "/Library/Application Support/ClaudeCode/managed-settings.json",
	"linux":   "/etc/claude-code/managed-settings.json",
	"windows": `C:\Program Files\ClaudeCode\managed-settings.json`,
}

// hostSettings is what Claude's settings say about its login.
type hostSettings struct {
	Env    map[string]string `json:"env"`
	Helper string            `json:"apiKeyHelper"`
}

// claudeHost is the host Claude as FindLogin reads it.
type claudeHost struct {
	h      harness.HostEnv
	dir    string // its config dir
	suffix string // its Keychain items' suffix
	env    map[string]string
	envAt  map[string]string // where each settings variable came from
	helper string
	from   string // the settings file the helper is in
}

// configSuffix ends the names of the secrets kept for config dir d.
func configSuffix(d string) string {
	sum := sha256.Sum256([]byte(d))
	return "-" + hex.EncodeToString(sum[:])[:8]
}

func readHost(h harness.HostEnv) *claudeHost {
	c := &claudeHost{h: h, dir: filepath.Join(h.Home(), ".claude"), env: map[string]string{}, envAt: map[string]string{}}
	if d := h.Getenv(ConfigEnv); d != "" {
		c.dir = d
		c.suffix = configSuffix(d)
	}
	// The user's settings, then the managed ones over them.
	for _, f := range []string{filepath.Join(c.dir, SettingsFile), ManagedSettings[h.GOOS()]} {
		if f == "" {
			continue
		}
		b, err := h.ReadFile(f)
		if err != nil {
			continue
		}
		var s hostSettings
		if json.Unmarshal(b, &s) != nil {
			clear(b)
			continue
		}
		clear(b)
		for k, v := range s.Env {
			c.env[k], c.envAt[k] = v, f
		}
		if s.Helper != "" {
			c.helper, c.from = s.Helper, f
		}
	}
	return c
}

// getenv is a variable as Claude sees it, and where it's set.
func (c *claudeHost) getenv(k string) (v, from string) {
	if v, ok := c.env[k]; ok {
		return v, "the env block of " + c.envAt[k]
	}
	return c.h.Getenv(k), harness.EnvPlace(c.h.GOOS())
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// FindLogin is the login the host Claude Code would use (HostLogin.Find).
func FindLogin(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	c := readHost(h)
	for _, k := range cloudKeys {
		if v, from := c.getenv(k); truthy(v) {
			return harness.Login{}, fmt.Errorf("%w: the host Claude Code uses %s (%s in %s), which signs its requests or sends them to your own region's host, so agentyard can't swap it in for a sandboxed agent: set auth: { claude: { api_key: <ref> } } with an Anthropic API key, or run the agent with isolation: none, where Claude uses it itself", errNotReusable, cloudName[k], k, from)
		}
	}
	if u, from := c.getenv("ANTHROPIC_BASE_URL"); u != "" {
		if p, err := url.Parse(u); err != nil || p.Hostname() != APIHost {
			return harness.Login{}, fmt.Errorf("%w: the host Claude Code sends to a gateway (ANTHROPIC_BASE_URL in %s), and agentyard swaps Claude credentials only for %s: set auth: { claude: { api_key: <ref> } } with an Anthropic API key, or run the agent with isolation: none", errNotReusable, from, APIHost)
		}
	}
	for _, k := range []struct{ env, kind string }{{authTok, harness.KindBearer}, {apiKeyEnv, harness.KindAPIKey}} {
		if v, from := c.getenv(k.env); v != "" {
			return harness.Login{AccessToken: strings.TrimSpace(v), LoginMeta: harness.LoginMeta{Kind: k.kind, From: k.env + " in " + from, Env: k.env}}, nil
		}
	}
	if c.helper != "" {
		out, err := h.Shell(ctx, c.helper)
		defer clear(out)
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			// Its error says how it exited, never what it printed.
			why := "it printed nothing"
			if err != nil {
				why = err.Error()
			}
			return harness.Login{}, fmt.Errorf("the host Claude Code's apiKeyHelper (in %s) failed: %s", c.from, why)
		}
		return harness.Login{AccessToken: string(bytes.TrimSpace(out)), LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: "the apiKeyHelper in " + c.from}}, nil
	}
	if v, from := c.getenv(oauthEnv); v != "" {
		return harness.Login{AccessToken: strings.TrimSpace(v), LoginMeta: harness.LoginMeta{From: oauthEnv + " in " + from, Env: oauthEnv, Scopes: []string{"user:inference"}}}, nil
	}
	for _, k := range []string{"ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID"} {
		if v, from := c.getenv(k); v != "" {
			return harness.Login{}, fmt.Errorf("%w: the host Claude Code signs in with an Anthropic profile (%s in %s), which agentyard doesn't reuse: set auth: { claude: { api_key: <ref> } }, or log in to claude on the host with /login", errNotReusable, k, from)
		}
	}
	l, kerr := c.consoleKey(ctx)
	if kerr == nil || !harness.IsMissing(kerr) {
		return l, kerr
	}
	l, err := c.signIn(ctx)
	if err != nil && harness.IsMissing(err) {
		// Its text stays the sign-in's; the places are all of them.
		return l, harness.Nowhere(err, append(harness.PlacesOf(errors.Join(err, kerr)), harness.EnvPlaces(envKeys...)...)...)
	}
	return l, err
}

// keychain is a Keychain item of Claude's: its service with the config
// dir's suffix, under the user's account.
func (c *claudeHost) keychain(service string) harness.SecretItem {
	acct := c.h.Getenv("USER")
	if acct == "" {
		acct = filepath.Base(c.h.Home())
	}
	return harness.SecretItem{Service: service + c.suffix, Account: acct}
}

// secret reads a Keychain item under the user's account, else under any
// (an install whose account was another name).
func (c *claudeHost) secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	b, err := c.h.Secret(ctx, it)
	if err != nil && harness.IsMissing(err) {
		it.Account = ""
		b, err = c.h.Secret(ctx, it)
	}
	return b, err
}

// consoleKey is the API key Claude's Console /login saved: in the
// Keychain on macOS, else (or when that failed) primaryApiKey in its
// global config.
func (c *claudeHost) consoleKey(ctx context.Context) (harness.Login, error) {
	var places []harness.Place
	if c.h.GOOS() == "darwin" {
		it := c.keychain("Claude Code")
		b, err := c.secret(ctx, it)
		places = harness.PlacesOf(err)
		if err == nil && len(bytes.TrimSpace(b)) > 0 {
			defer clear(b)
			return harness.Login{AccessToken: string(bytes.TrimSpace(b)), LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: "the Console login's key in the macOS Keychain, " + it.Service}}, nil
		}
	}
	// .config.json beside it wins when it exists (older installs).
	cfgDir := c.h.Home()
	if c.suffix != "" {
		cfgDir = c.dir
	}
	global := filepath.Join(cfgDir, ClaudeJSON)
	for _, f := range []string{filepath.Join(c.dir, ".config.json"), global} {
		b, err := c.h.ReadFile(f)
		if err != nil {
			continue
		}
		var v struct {
			Key string `json:"primaryApiKey"`
		}
		err = json.Unmarshal(b, &v)
		clear(b)
		if err == nil && v.Key != "" {
			return harness.Login{AccessToken: v.Key, LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: "the Console login's key, primaryApiKey in " + f}}, nil
		}
		break // the first that exists is Claude's
	}
	return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: no Console API key", harness.ErrNoLogin), append(places, harness.FilePlace(global))...)
}

// signIn is the claude.ai sign-in: the Keychain item on macOS (then the
// file, where Claude falls back when the Keychain fails), the file
// elsewhere; on Windows the Credential Manager when Claude is set to use
// it.
func (c *claudeHost) signIn(ctx context.Context) (harness.Login, error) {
	var errs []error
	if c.h.GOOS() == "darwin" {
		it := c.keychain(KeychainService)
		b, err := c.secret(ctx, it)
		if err == nil {
			defer clear(b)
			l, err := ParseLogin(b)
			l.From = "the macOS Keychain (" + it.Service + ")"
			return l, err
		}
		errs = append(errs, err)
	}
	if c.h.GOOS() == "windows" && truthy(c.h.Getenv("CLAUDE_CODE_FORCE_WINDOWS_CREDMAN")) {
		target := KeychainService + c.suffix + "/claude-code-user"
		b, err := c.h.Secret(ctx, harness.SecretItem{Target: target})
		if err == nil {
			defer clear(b)
			l, err := ParseLogin(b)
			l.From = "the Credential Manager (" + target + ")"
			return l, err
		}
		errs = append(errs, err)
	}
	f := filepath.Join(c.dir, CredentialsFile)
	b, err := c.h.ReadFile(f)
	if err != nil {
		errs = append(errs, harness.Nowhere(fmt.Errorf("%w: no %s (log in with claude once on this machine)", harness.ErrNoLogin, f), harness.FilePlace(f)))
		return harness.Login{}, errors.Join(errs...)
	}
	defer clear(b)
	l, err := ParseLogin(b)
	l.From = f
	return l, err
}
