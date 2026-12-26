package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// InstructionsHeader marks a CLAUDE.md agentyard wrote, so it's removed
// again when the spec drops its instructions.
const InstructionsHeader = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

// Render writes the agent's $CLAUDE_CONFIG_DIR. The harness must not be
// running.
func (Adapter) Render(d harness.Dir, files []harness.File, in harness.RenderInput) error {
	byName := map[string]*harness.File{}
	for i := range files {
		byName[files[i].Rel] = &files[i]
	}
	if byName[SettingsFile] == nil || byName[ClaudeJSON] == nil {
		return errors.New("the plan renders no Claude settings")
	}
	// The placeholder is minted per create but stable for the machine's
	// life; reading it every start (one exec, ~30 ms) also repairs a
	// state dir that was reset or a file the guest changed.
	var ph string
	if in.Credentials > 0 {
		var err error
		if ph, err = in.Placeholder(); err != nil {
			return err
		}
	}
	if err := mergeSettings(d, byName[SettingsFile]); err != nil {
		return err
	}
	if err := mergeClaudeJSON(d, byName[ClaudeJSON], in.Workdir, ph, in.AuthMode == harness.AuthAPIKey); err != nil {
		return err
	}
	if err := writeInstructions(d, byName[InstructionsFile]); err != nil {
		return err
	}
	switch in.AuthMode {
	case harness.AuthReuse, harness.AuthLogin: // login in a VM: reuse (the plan says so)
		meta, err := in.Login()
		if err != nil {
			return err
		}
		if err := writeKeyLogin(d, ph, meta.Kind); err != nil {
			return err
		}
		if meta.Kind != harness.KindOAuth {
			// The host's Claude uses a key or a token: no sign-in to show.
			return d.Remove(CredentialsFile)
		}
		if err := writeCredentials(d, ph, meta, in.Now); err != nil {
			return err
		}
	case harness.AuthAPIKey:
		if err := writeKeyLogin(d, "", harness.KindOAuth); err != nil {
			return err
		}
		// An API key and a credentials file together: the key wins, so a
		// stale login file would only confuse (§6).
		if err := d.Remove(CredentialsFile); err != nil {
			return err
		}
	}
	return nil
}

// mergeSettings replaces agentyard's keys in settings.json and keeps the
// rest (the user may have changed settings in the VM).
func mergeSettings(d harness.Dir, f *harness.File) error {
	var ours map[string]any
	if err := json.Unmarshal([]byte(f.Content), &ours); err != nil {
		return fmt.Errorf("planned settings.json: %w", err)
	}
	cur := readObject(d, SettingsFile)
	maps.Copy(cur, ours)
	return writeJSON(d, SettingsFile, cur)
}

// mergeClaudeJSON merges the seed into .claude.json, keeping Claude's own
// state (projects' history, tips, caches). theme is only a default.
func mergeClaudeJSON(d harness.Dir, f *harness.File, workdir, ph string, apiKey bool) error {
	var seed map[string]any
	if err := json.Unmarshal([]byte(f.Content), &seed); err != nil {
		return fmt.Errorf("planned .claude.json: %w", err)
	}
	cur := readObject(d, ClaudeJSON)
	for k, v := range seed {
		switch k {
		case "theme":
			if _, ok := cur[k]; !ok {
				cur[k] = v
			}
		case "projects":
			projects, _ := cur[k].(map[string]any)
			if projects == nil {
				projects = map[string]any{}
			}
			for dir, pv := range v.(map[string]any) {
				p, _ := projects[dir].(map[string]any)
				if p == nil {
					p = map[string]any{}
				}
				maps.Copy(p, pv.(map[string]any))
				projects[dir] = p
			}
			cur[k] = projects
		case "customApiKeyResponses":
			// Claude asks once to approve a custom key, keyed on its last
			// 20 characters: the placeholder's, new at every create.
			if apiKey && ph != "" {
				resp, _ := cur[k].(map[string]any)
				if resp == nil {
					resp = map[string]any{}
				}
				approved, _ := resp["approved"].([]any)
				last := ph[max(0, len(ph)-20):]
				if !containsAny(approved, last) {
					approved = append(approved, last)
				}
				resp["approved"] = approved
				cur[k] = resp
			}
		default:
			cur[k] = v
		}
	}
	return writeJSON(d, ClaudeJSON, cur)
}

func writeInstructions(d harness.Dir, f *harness.File) error {
	if f != nil && f.Content != "" {
		return d.Write(InstructionsFile, []byte(InstructionsHeader+f.Content))
	}
	b, ok, err := d.Read(InstructionsFile)
	if err != nil || !ok || !bytes.HasPrefix(b, []byte(InstructionsHeader)) {
		return err // not ours: leave it
	}
	return d.Remove(InstructionsFile)
}

// helperMark ends the apiKeyHelper agentyard writes, so it's told apart
// from one set in the sandbox.
const helperMark = " # agentyard: the host's key, swapped in on egress"

// writeKeyLogin puts a reused key or token where Claude reads it, as the
// host's Claude does: an API key from settings.json's apiKeyHelper
// (which prints the placeholder; Claude asks nothing, unlike for
// ANTHROPIC_API_KEY), a bearer token as ANTHROPIC_AUTH_TOKEN in its env.
// Another kind takes agentyard's helper out again (the env block is
// agentyard's own, rendered afresh every start).
func writeKeyLogin(d harness.Dir, ph, kind string) error {
	cur := readObject(d, SettingsFile)
	env, _ := cur["env"].(map[string]any)
	changed := false
	if h, _ := cur["apiKeyHelper"].(string); strings.HasSuffix(h, helperMark) && kind != harness.KindAPIKey {
		delete(cur, "apiKeyHelper")
		changed = true
	}
	switch kind {
	case harness.KindAPIKey:
		if ph == "" {
			return errors.New("no credential placeholder to render")
		}
		cur["apiKeyHelper"] = "echo " + harness.ShellQuote(ph) + helperMark
		changed = true
	case harness.KindBearer:
		if ph == "" {
			return errors.New("no credential placeholder to render")
		}
		if env == nil {
			env = map[string]any{}
		}
		env[authTok] = ph
		cur["env"] = env
		changed = true
	}
	if !changed {
		return nil
	}
	return writeJSON(d, SettingsFile, cur)
}

// writeCredentials writes the login Claude sees: the placeholder as the
// access token, no refresh token (so Claude never tries to refresh: P6),
// and expiresAt a year out (the real expiry is the host's business).
func writeCredentials(d harness.Dir, ph string, m harness.LoginMeta, now time.Time) error {
	if ph == "" {
		return errors.New("no credential placeholder to render")
	}
	oauth := map[string]any{
		"accessToken": ph,
		"expiresAt":   now.Add(365 * 24 * time.Hour).UnixMilli(),
		"scopes":      m.Scopes,
	}
	if len(m.Scopes) == 0 {
		oauth["scopes"] = []string{"user:inference", "user:profile"}
	}
	for k, v := range map[string]string{"subscriptionType": m.SubscriptionType, "subscriptionTypeSource": m.SubscriptionTypeSource, "rateLimitTier": m.RateLimitTier} {
		if v != "" {
			oauth[k] = v
		}
	}
	return writeJSON(d, CredentialsFile, map[string]any{"claudeAiOauth": oauth})
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not an object (Claude rewrites a broken file anyway).
// Numbers stay json.Number.
func readObject(d harness.Dir, name string) map[string]any {
	b, ok, err := d.Read(name)
	if err != nil || !ok {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep Claude's numbers (ms timestamps, counters) exact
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

func containsAny(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
