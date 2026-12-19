package creds

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// agy's host login (P9 addendum): the macOS Keychain item service
// "gemini", account "antigravity", whose value is "go-keyring-base64:" +
// base64 of {"token":{access_token, token_type, refresh_token, expiry,
// expires_in}, auth_method, id_token_email}. The access token lives an
// hour, and only a running host agy refreshes it (about 5 minutes before
// it expires).
//
// agentyard projects only the access token, into <home>/secrets/
// agy-access-token (0600), which VMs bind with --secret-file and
// --credential agy=…@daily-cloudcode-pa.googleapis.com,aicode.googleapis.com.
// The refresh token is never decoded into anything kept, stored, logged or
// written. The VM's own token file holds the placeholder (harness/agy).
const (
	AgyKeychainService = "gemini"
	AgyKeychainAccount = "antigravity"
	agyKeyringPrefix   = "go-keyring-base64:"
	agyTokenName       = "agy-access-token"
	agyMetaName        = "agy-access-token.meta.json"
)

// AgyTokenFile is the host-only file holding agy's access token.
func AgyTokenFile(home string) string { return filepath.Join(home, "secrets", agyTokenName) }

// AgyStore is the agy login's store.
func AgyStore(home string) Store {
	return Store{Harness: "agy", Token: AgyTokenFile(home), Meta: filepath.Join(home, "secrets", agyMetaName)}
}

// AgyMargin is how long before the agy token's expiry the refresher looks
// for a newer one, and past which an unrefreshed token is stale. The host
// agy refreshes 5 minutes before expiry, so a re-read inside this window
// finds its new token; if none is there, nobody is running agy on the
// host and the user is told (§11 decision 6, with agy's 1 h lifetime).
const AgyMargin = 10 * time.Minute

// AgyFresh is how much life a host token must have left to count as a
// fresh login for agy's default auth (spec.AgyAuth).
const AgyFresh = 5 * time.Minute

// AgyKeychain reads the host agy login with `security
// find-generic-password -s gemini -a antigravity -w` (no dialog: P9).
type AgyKeychain struct {
	Run Runner
}

func (k AgyKeychain) Login(ctx context.Context) (Login, error) {
	out, err := k.Run(ctx, "security", "find-generic-password", "-s", AgyKeychainService, "-a", AgyKeychainAccount, "-w")
	defer clear(out)
	if err != nil {
		return Login{}, fmt.Errorf("%w: Keychain item %q/%q (log in with agy on the host): %v", ErrNoLogin, AgyKeychainService, AgyKeychainAccount, err)
	}
	return ParseAgyLogin(out)
}

// ParseAgyLogin reads agy's stored login: the Keychain value (with the
// go-keyring-base64: prefix) or the bare JSON. Only the access token and
// non-secret fields are kept; the struct has no refresh_token field.
func ParseAgyLogin(b []byte) (Login, error) {
	b = bytes.TrimSpace(b)
	var raw []byte
	if rest, ok := bytes.CutPrefix(b, []byte(agyKeyringPrefix)); ok {
		raw = make([]byte, base64.StdEncoding.DecodedLen(len(rest)))
		n, err := base64.StdEncoding.Decode(raw, rest)
		if err != nil {
			clear(raw)
			return Login{}, fmt.Errorf("the host agy login isn't valid base64 after %s", agyKeyringPrefix)
		}
		raw = raw[:n]
		defer clear(raw)
	} else {
		raw = b
	}
	var v struct {
		Token *struct {
			AccessToken string    `json:"access_token"`
			TokenType   string    `json:"token_type"`
			Expiry      time.Time `json:"expiry"`
		} `json:"token"`
		AuthMethod string `json:"auth_method"`
		Email      string `json:"id_token_email"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		// json's errors quote at most a character, never the input.
		return Login{}, fmt.Errorf("the host agy login isn't the expected JSON: %v", err)
	}
	if v.Token == nil || v.Token.AccessToken == "" {
		return Login{}, fmt.Errorf("%w: no access token in the host agy login", ErrNoLogin)
	}
	l := Login{AccessToken: v.Token.AccessToken, Meta: Meta{AuthMethod: v.AuthMethod, TokenType: v.Token.TokenType, Email: v.Email}}
	if !v.Token.Expiry.IsZero() {
		l.ExpiresAt = v.Token.Expiry.UnixMilli()
	}
	return l, nil
}

// AgyFile reads agy's login record from a file someone else keeps fresh
// (AGENTYARD_AGY_LOGIN_FILE): a dev and test source, in the Keychain
// value's format.
type AgyFile struct {
	Path string
}

func (f AgyFile) Login(context.Context) (Login, error) {
	b, err := os.ReadFile(f.Path)
	if err != nil {
		return Login{}, fmt.Errorf("%w: %v", ErrNoLogin, err)
	}
	defer clear(b)
	return ParseAgyLogin(b)
}

// EnvAgyLoginFile names an agy login file to use instead of the Keychain.
const EnvAgyLoginFile = "AGENTYARD_AGY_LOGIN_FILE"

// AgyFromEnv picks agy's source: an AgyFile if AGENTYARD_AGY_LOGIN_FILE is
// set, else the Keychain via run.
func AgyFromEnv(getenv func(string) string, run Runner) Source {
	if p := getenv(EnvAgyLoginFile); p != "" {
		return AgyFile{Path: p}
	}
	return AgyKeychain{Run: run}
}

// AgyRefresher is the refresher for agy's login.
func AgyRefresher(src Source, home string) *Refresher {
	st := AgyStore(home)
	return &Refresher{Source: src, Home: home, Store: &st, Margin: AgyMargin}
}

// AgyNotice is the user-facing notice for a stale agy login.
func AgyNotice(expires time.Time) string {
	return fmt.Sprintf("the host agy login expires at %s and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents", expires.Local().Format("15:04"))
}

// HostLoginCheck reports whether a harness's host login is fresh (spec.
// HostLogin): for agy, whether its token has more than AgyFresh left. It
// projects the login as it checks, so the token file exists before the
// VM is created, and reads the source at most once a minute (and only
// when the projected token is near its end).
type HostLoginCheck struct {
	Agy  Source
	Home string
	Now  func() time.Time

	mu    sync.Mutex
	at    time.Time
	fresh bool
}

func (c *HostLoginCheck) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Fresh is the spec.HostLogin func.
func (c *HostLoginCheck) Fresh(harness string) bool {
	if harness != "agy" || c.Agy == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if !c.at.IsZero() && now.Sub(c.at) < time.Minute {
		return c.fresh
	}
	c.at = now
	r := AgyRefresher(c.Agy, c.Home)
	r.Now = c.Now
	st, err := r.Check(context.Background())
	c.fresh = err == nil && (st.Expires.IsZero() || st.Expires.Sub(now) > AgyFresh)
	return c.fresh
}

// AgyProjectedFresh is HostLogin without the Keychain, for the CLI: whether
// the host agy login the daemon last projected (its meta, beside the token
// file) has more than AgyFresh left. `agentyard spec` shows the default the
// daemon would pick from that.
func AgyProjectedFresh(home string, now time.Time) func(harness string) bool {
	return func(harness string) bool {
		if harness != "agy" {
			return false
		}
		m, ok, err := ReadMetaAt(AgyStore(home))
		return err == nil && ok && m.Expires().Sub(now) > AgyFresh
	}
}
