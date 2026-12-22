package agy

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// LoginBackup is where a login made in the VM is moved when an explicit
// auth reuse replaces it, so switching modes never silently loses it.
const LoginBackup = Token + ".agentyard-login-backup"

// tokenLife is the expiry written into the VM's placeholder login. It is
// far out on purpose: the real token's lifetime is the host's business.
// smolvm swaps in whatever the host file holds at each request, so the VM
// never needs to know when it changes, and an agy that believed its token
// had expired would try to refresh (it can't: no refresh token, and
// oauth2.googleapis.com is denied) instead of sending it.
const tokenLife = 365 * 24 * time.Hour

// Render writes the agent's agy home. In a VM it must be running (the
// placeholder is read from it in reuse mode), and agy must not be.
func (Adapter) Render(d harness.Dir, list []harness.File, in harness.RenderInput) error {
	files := map[string]*harness.File{}
	for i := range list {
		files[list[i].Rel] = &list[i]
	}
	for _, name := range []string{Settings, Onboarding, HooksFile, MCPFile} {
		if files[name] == nil {
			return fmt.Errorf("the plan renders no agy %s (harness %s)", name, Name)
		}
	}
	for _, dir := range []string{"antigravity-cli/cache", "config"} {
		if err := d.MkdirAll(dir); err != nil {
			return err
		}
	}
	if err := mergeSettings(d, files[Settings]); err != nil {
		return err
	}
	if err := d.Write(Onboarding, []byte(files[Onboarding].Content)); err != nil {
		return err
	}
	if f := files[SessionSettings]; f != nil {
		if err := d.Write(SessionSettings, []byte(f.Content)); err != nil {
			return err
		}
	}
	if err := mergeHooks(d, files[HooksFile]); err != nil {
		return err
	}
	if err := mergeMCP(d, files[MCPFile]); err != nil {
		return err
	}
	mode := in.AuthMode
	if _, ok := files[Token]; mode == harness.AuthReuse && !ok {
		mode = harness.AuthAPIKey // the host agy's own key: no token file planned
	}
	switch mode {
	case harness.AuthReuse:
		if in.Credentials == 0 {
			return errors.New("auth reuse with no credential binding in the plan")
		}
		ph, err := in.Placeholder()
		if err != nil {
			return err
		}
		meta, err := in.Login()
		if err != nil {
			return err
		}
		if err := writeToken(d, ph, meta, in.Now); err != nil {
			return err
		}
	default:
		// api_key or login: a placeholder login would only fail (and in
		// api_key mode confuse which credential agy uses). A login made in
		// the VM stays.
		if tokenIsOurs(d) {
			if err := d.Remove(Token); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergeSettings sets agentyard's keys in settings.json and keeps the rest.
// trustedWorkspaces is a union; modelProvider is ours to set or remove;
// permissions.allow is replaced only when the spec has an allow list.
func mergeSettings(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, Settings)
	if err != nil {
		return err
	}
	cur := readObject(d, Settings)
	trusted, _ := cur["trustedWorkspaces"].([]any)
	for _, w := range ours["trustedWorkspaces"].([]any) {
		if !slices.Contains(trusted, w) {
			trusted = append(trusted, w)
		}
	}
	cur["trustedWorkspaces"] = trusted
	if mp, ok := ours["modelProvider"]; ok {
		cur["modelProvider"] = mp
	} else {
		delete(cur, "modelProvider")
	}
	if pv, ok := ours["permissions"].(map[string]any); ok {
		perms, _ := cur["permissions"].(map[string]any)
		if perms == nil {
			perms = map[string]any{}
		}
		perms["allow"] = pv["allow"]
		cur["permissions"] = perms
	}
	return writeJSON(d, Settings, cur)
}

// mergeHooks replaces the named hook "agentyard" and keeps the others (the
// user's own, added in the VM).
func mergeHooks(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, HooksFile)
	if err != nil {
		return err
	}
	cur := readObject(d, HooksFile)
	cur["agentyard"] = ours["agentyard"]
	return writeJSON(d, HooksFile, cur)
}

// mergeMCP writes the spec's mcpServers, keeping any other top-level keys.
func mergeMCP(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, MCPFile)
	if err != nil {
		return err
	}
	if err := ValidateMCP(ours); err != nil {
		return err
	}
	cur := readObject(d, MCPFile)
	cur["mcpServers"] = ours["mcpServers"]
	return writeJSON(d, MCPFile, cur)
}

// ValidateMCP checks what agy needs of mcp_config.json, since it skips a
// server it can't read with only a log line (P9): each server has a
// command or a serverUrl, timeoutSeconds is a positive number or -1 (no
// limit), and tools maps names to objects (a bare {"eager": true} at the
// tools level makes agy skip the whole server).
func ValidateMCP(cfg map[string]any) error {
	servers, ok := cfg["mcpServers"].(map[string]any)
	if !ok {
		return errors.New("mcp_config.json: mcpServers isn't an object")
	}
	for name, v := range servers {
		srv, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("mcp_config.json: server %s isn't an object", name)
		}
		cmd, _ := srv["command"].(string)
		url, _ := srv["serverUrl"].(string)
		if cmd == "" && url == "" {
			return fmt.Errorf("mcp_config.json: server %s has neither command nor serverUrl", name)
		}
		if t, ok := srv["timeoutSeconds"]; ok {
			if n, ok := t.(float64); !ok || (n <= 0 && n != -1) {
				return fmt.Errorf("mcp_config.json: server %s: timeoutSeconds must be a positive number, or -1 for none", name)
			}
		}
		if tools, ok := srv["tools"]; ok {
			tm, ok := tools.(map[string]any)
			if !ok {
				return fmt.Errorf("mcp_config.json: server %s: tools must map tool names to settings", name)
			}
			for tn, tv := range tm {
				if _, ok := tv.(map[string]any); !ok {
					return fmt.Errorf("mcp_config.json: server %s: tools.%s must be an object like {\"eager\": true}", name, tn)
				}
			}
		}
	}
	return nil
}

// writeToken writes the login agy sees in reuse mode: agy's own record
// (the Keychain item's JSON) with the placeholder as the access token, no
// refresh token, and the login's auth_method and account copied. A login
// made in the VM is moved aside first, not overwritten.
func writeToken(d harness.Dir, ph string, m harness.LoginMeta, now time.Time) error {
	if ph == "" {
		return errors.New("no credential placeholder to render")
	}
	if b, ok, err := d.Read(Token); err == nil && ok && len(bytes.TrimSpace(b)) > 0 && !isOurs(b) {
		clear(b)
		if err := d.Rename(Token, LoginBackup); err != nil {
			return fmt.Errorf("moving the VM's own agy login aside: %w", err)
		}
	}
	tt := m.TokenType
	if tt == "" {
		tt = "Bearer"
	}
	tok := map[string]any{
		"access_token": ph,
		"token_type":   tt,
		"expiry":       now.Add(tokenLife).UTC().Format(time.RFC3339),
		"expires_in":   int(tokenLife.Seconds()),
	}
	// agy reads a token file only with an auth_method it knows (an
	// empty or missing one is "unrecognized saved credential format"):
	// the login's own, else a consumer account's.
	rec := map[string]any{"token": tok, "auth_method": cmp.Or(m.AuthMethod, "consumer")}
	if m.Email != "" {
		rec["id_token_email"] = m.Email
	}
	return writeJSON(d, Token, rec)
}

// tokenIsOurs reports whether the agy home's token file is agentyard's
// placeholder login.
func tokenIsOurs(d harness.Dir) bool {
	b, ok, err := d.Read(Token)
	defer clear(b)
	return err == nil && ok && isOurs(b)
}

func parseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not an object. Numbers stay json.Number.
func readObject(d harness.Dir, name string) map[string]any {
	b, ok, err := d.Read(name)
	if err != nil || !ok {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v map[string]any
	if dec.Decode(&v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

func writeJSON(d harness.Dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(name, append(b, '\n'))
}
