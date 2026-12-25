package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The host agy's logins (1.6.1's binary and antigravity.google's docs):
//
//   - with "modelProvider": "gemini" in ~/.gemini/antigravity-cli/
//     settings.json, GEMINI_API_KEY from the environment (alone, or with
//     GOOGLE_API_KEY, it does nothing): an API key, sent as
//     x-goog-api-key to generativelanguage.googleapis.com;
//   - AGY_ADC_AUTH (Vertex through Google's application default
//     credentials) and AGY_LLM_GATEWAY_URL (an enterprise gateway) send
//     elsewhere or mint their own tokens, so they aren't reused;
//   - otherwise its Google sign-in, through go-keyring: service "gemini",
//     account "antigravity" (or "antigravity-unified", the sign-in it
//     shares with the Antigravity app), in the macOS Keychain (value
//     "go-keyring-base64:" and base64 of the JSON), the Secret Service
//     (attributes service and username, the raw JSON) or the Windows
//     Credential Manager (target "gemini:antigravity", the raw JSON); or,
//     with no keyring (AGY_CLI_FORCE_FILE_TOKEN_STORAGE, no D-Bus, SSH, a
//     container), in ~/.gemini/antigravity-cli/antigravity-oauth-token.
//     Gemini CLI's own logins (gemini-cli-oauth, oauth_creds.json) are
//     another harness's, never read.

// HostTokenFile is agy's file store of its sign-in, under the user's home.
var HostTokenFile = filepath.Join(".gemini", filepath.FromSlash(Token))

var keyringAccounts = []string{KeychainAccount, KeychainAccount + "-unified"}

var errNotReusable = harness.NotReusable("the host agy login can't be reused")

// FindLogin is the login the host agy would use (HostLogin.Find).
func FindLogin(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	settings := filepath.Join(h.Home(), ".gemini", filepath.FromSlash(Settings))
	var st struct {
		Provider string `json:"modelProvider"`
	}
	if b, err := h.ReadFile(settings); err == nil {
		_ = json.Unmarshal(b, &st)
		clear(b)
	}
	if st.Provider == "gemini" {
		k := strings.TrimSpace(h.Getenv("GEMINI_API_KEY"))
		if k == "" {
			return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: the host agy is set to the Gemini API (modelProvider in %s) but your login shell exports no GEMINI_API_KEY", harness.ErrNoLogin, settings), harness.EnvPlaces("GEMINI_API_KEY")...)
		}
		return harness.Login{AccessToken: k, LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: "GEMINI_API_KEY in your login shell (modelProvider gemini in " + settings + ")", Env: "GEMINI_API_KEY"}}, nil
	}
	for _, k := range []string{"AGY_ADC_AUTH", "AGY_LLM_GATEWAY_URL"} {
		if v := h.Getenv(k); v != "" && v != "0" && v != "false" {
			return harness.Login{}, fmt.Errorf("%w: the host agy uses %s (%s), which agentyard can't swap a credential in for: set auth: { agy: { api_key: <ref> } } with a Gemini API key, or mode: login", errNotReusable,
				map[string]string{"AGY_ADC_AUTH": "Vertex AI with application default credentials", "AGY_LLM_GATEWAY_URL": "an enterprise LLM gateway"}[k], k)
		}
	}
	file := func() (harness.Login, error) {
		for _, f := range []string{HostTokenFile, HostTokenFile + "-unified"} {
			p := filepath.Join(h.Home(), f)
			b, err := h.ReadFile(p)
			if err != nil {
				continue
			}
			defer clear(b)
			l, err := ParseLogin(b)
			l.From = p
			return l, err
		}
		p := filepath.Join(h.Home(), HostTokenFile)
		return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: no %s (sign in with agy on this machine once)", harness.ErrNoLogin, p), harness.FilePlace(p))
	}
	keyring := func() (harness.Login, error) {
		var errs []error
		for _, acct := range keyringAccounts {
			b, err := h.Secret(ctx, harness.SecretItem{Service: KeychainService, Account: acct,
				Attrs: []string{"service", KeychainService, "username", acct}, Target: KeychainService + ":" + acct})
			if err != nil || len(bytes.TrimSpace(b)) == 0 {
				errs = append(errs, err)
				continue
			}
			defer clear(b)
			l, err := ParseLogin(b)
			l.From = "the " + storeName(h.GOOS()) + " (" + KeychainService + "/" + acct + ")"
			return l, err
		}
		return harness.Login{}, errors.Join(errs...)
	}
	first, then := keyring, file
	if v := h.Getenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE"); v != "" && v != "0" && v != "false" {
		first, then = file, keyring
	}
	l, err := first()
	if err == nil || !harness.IsMissing(err) {
		return l, err
	}
	l, err2 := then()
	if err2 != nil && harness.IsMissing(err2) {
		return l, errors.Join(err, err2)
	}
	return l, err2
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
