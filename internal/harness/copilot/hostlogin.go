package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The host Copilot CLI's logins, in its own order (1.0.63's
// getPrioritizedAuthMethods; 1.0.129's help and strings):
//
//  1. COPILOT_GITHUB_TOKEN, then GH_TOKEN, then GITHUB_TOKEN; with none,
//     GITHUB_ASKPASS's output;
//  2. its stored login: the user config.json names (lastLoggedInUser,
//     else loggedInUsers[0]) as {host, login}, its token in the OS store
//     (service copilot-cli, account "<host>:<login>": keytar's form, which
//     1.0.129 still writes as its legacy slot), or in config.json in
//     plain text (authTokens, or copilotTokens);
//  3. the GitHub CLI's: gh auth token --hostname github.com.
//
// Each is a GitHub token sent straight to the Copilot API as a bearer:
// gho_, ghu_ and github_pat_ are taken, a classic ghp_ isn't. Copilot's
// home is $COPILOT_HOME, else ~/.copilot, on every OS. A GitHub Enterprise
// host (COPILOT_GH_HOST, GH_HOST) and bring-your-own-key providers
// (COPILOT_PROVIDER_BASE_URL) send elsewhere, which reuse doesn't follow.

var tokenEnvs = []string{TokenEnv, "GH_TOKEN", "GITHUB_TOKEN"}

var errNotReusable = harness.NotReusable("the host Copilot login can't be reused")

const githubURL = "https://github.com"

// FindLogin is the token the host Copilot would use (HostLogin.Find).
func FindLogin(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	if u := h.Getenv("COPILOT_PROVIDER_BASE_URL"); u != "" {
		return harness.Login{}, fmt.Errorf("%w: the host Copilot uses your own model provider (COPILOT_PROVIDER_BASE_URL), which agentyard can't swap a key for: set auth: { copilot: { api_key: <ref> } } with a GitHub token that has Copilot Requests, or mode: login", errNotReusable)
	}
	for _, k := range []string{GHHostEnv, "GH_HOST"} {
		if v := h.Getenv(k); v != "" && hostOf(v) != "github.com" {
			return harness.Login{}, fmt.Errorf("%w: the host Copilot signs in to %s (%s), and agentyard swaps Copilot tokens only for github.com's Copilot API: set auth: { copilot: { api_key: <ref> } }, or mode: login", errNotReusable, hostOf(v), k)
		}
	}
	for _, k := range tokenEnvs {
		if v := strings.TrimSpace(h.Getenv(k)); v != "" {
			l, err := tokenLogin(v)
			l.From, l.Env = k+" in "+harness.EnvPlace(h.GOOS()), k
			return l, err
		}
	}
	if p := h.Getenv("GITHUB_ASKPASS"); p != "" {
		q := harness.ShellQuote(p)
		if h.GOOS() == "windows" {
			q = `"` + p + `"`
		}
		out, err := h.Shell(ctx, q)
		defer clear(out)
		if err == nil && len(bytes.TrimSpace(out)) > 0 {
			l, err := tokenLogin(string(out))
			l.From = "GITHUB_ASKPASS's program"
			return l, err
		}
	}
	l, err := stored(ctx, h)
	if err == nil || !harness.IsMissing(err) {
		return l, err
	}
	out, gerr := h.Shell(ctx, strings.Join(GHCommand, " "))
	defer clear(out)
	if gerr != nil || len(bytes.TrimSpace(out)) == 0 {
		return harness.Login{}, harness.Nowhere(errors.Join(err, fmt.Errorf("%w: no GitHub CLI login (gh auth token)", harness.ErrNoLogin)),
			append(append(harness.EnvPlaces(tokenEnvs...), harness.PlacesOf(err)...), harness.CommandPlace(strings.Join(GHCommand, " ")))...)
	}
	l, err = tokenLogin(string(out))
	l.From = "the GitHub CLI's login (gh auth token)"
	return l, err
}

func hostOf(v string) string {
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	if u, err := url.Parse(v); err == nil && u.Hostname() != "" {
		return strings.TrimPrefix(u.Hostname(), "api.")
	}
	return v
}

// configOf is the host Copilot's config.json.
func configOf(h harness.HostEnv) string {
	if d := h.Getenv(ConfigEnv); d != "" {
		return filepath.Join(d, "config.json")
	}
	return filepath.Join(h.Home(), filepath.FromSlash(LoginFile))
}

// stored is Copilot's own stored login: the user config.json names, its
// token in the OS store or in the file.
func stored(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	cfg := configOf(h)
	places := []harness.Place{harness.FilePlace(cfg)}
	b, err := h.ReadFile(cfg)
	if err != nil {
		if h.GOOS() == "darwin" {
			// The Keychain item finds itself by service alone.
			s, serr := h.Secret(ctx, harness.SecretItem{Service: KeychainService})
			places = append(places, harness.PlacesOf(serr)...)
			if serr == nil && len(bytes.TrimSpace(s)) > 0 {
				defer clear(s)
				l, err := tokenLogin(string(s))
				l.From = "the macOS Keychain (" + KeychainService + ")"
				return l, err
			}
		}
		return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: no %s (sign in with copilot on this machine once)", harness.ErrNoLogin, cfg), places...)
	}
	defer clear(b)
	var v struct {
		Last  *user  `json:"lastLoggedInUser"`
		Users []user `json:"loggedInUsers"`
	}
	if err := json.Unmarshal(stripComments(bytes.TrimSpace(b)), &v); err != nil {
		return harness.Login{}, fmt.Errorf("the host Copilot config isn't the expected JSON: %v", err)
	}
	u := v.Last
	if u == nil && len(v.Users) > 0 {
		u = &v.Users[0]
	}
	if u != nil && u.Login != "" {
		if u.Host != "" && hostOf(u.Host) != "github.com" {
			return harness.Login{}, fmt.Errorf("%w: the host Copilot's login is on %s, and agentyard swaps Copilot tokens only for github.com's: set auth: { copilot: { api_key: <ref> } }, or mode: login", errNotReusable, hostOf(u.Host))
		}
		acct := githubURL + ":" + u.Login
		for _, it := range []harness.SecretItem{
			{Service: KeychainService, Account: acct, Attrs: []string{"service", KeychainService, "account", acct}, Target: KeychainService + "/" + acct},
			{Service: KeychainService, Account: acct, Attrs: []string{"service", KeychainService, "username", acct}, Target: acct + "." + KeychainService},
		} {
			s, serr := h.Secret(ctx, it)
			places = append(places, harness.PlacesOf(serr)...)
			if serr == nil && len(bytes.TrimSpace(s)) > 0 {
				defer clear(s)
				l, err := tokenLogin(string(s))
				l.From = "the " + storeName(h.GOOS()) + " (" + KeychainService + ", " + acct + ")"
				return l, err
			}
			if h.GOOS() == "darwin" {
				break // the Keychain has one form
			}
		}
	}
	l, err := ParseLogin(b)
	if err == nil {
		l.From = cfg
	} else if harness.IsMissing(err) {
		err = harness.Nowhere(err, places...)
	}
	return l, err
}

type user struct {
	Host  string `json:"host"`
	Login string `json:"login"`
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
