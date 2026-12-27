package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
)

// HookEvents are the Codex hooks agentyard registers (Codex 0.179). There
// is no hook at launch: SessionStart fires with the first prompt.
var HookEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "PostModelRequest", "Stop", "Interrupt", "SessionEnd"}

// hookTimeout is each hook's timeout in seconds, as hooks.json says it
// (and its trust hash hashes it). SessionEnd and Interrupt allow at most
// 3.
func hookTimeout(event string) int {
	switch event {
	case "SessionStart":
		return 10
	case "SessionEnd", "Interrupt":
		return 2
	}
	return 5
}

// snake is a hook event's name in a trust key (SessionStart →
// session_start).
func snake(event string) string {
	var b strings.Builder
	for i, r := range event {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// HookCommand is the guest relay for one Codex hook event (exe names
// agentyard, as a shell word).
func HookCommand(exe, event string) string { return exe + " guest hook --harness codex " + event }

// handler is one hooks.json command handler.
func handler(exe, event string) map[string]any {
	return map[string]any{"type": "command", "command": HookCommand(exe, event), "timeout": hookTimeout(event)}
}

// TrustHash is the hash Codex trusts a hook group's handler by
// ("sha256:<hex>"): of the compact, key-sorted JSON of its event name
// (snake case) and its normalized handler (Codex's hook_hash). A group
// with a matcher would hash it too; agentyard's have none.
func TrustHash(event string, h map[string]any) string {
	n := map[string]any{"type": h["type"], "command": h["command"], "timeout": h["timeout"], "async": false}
	// encoding/json sorts map keys, and writes no spaces.
	b, _ := json.Marshal(map[string]any{"event_name": snake(event), "hooks": []any{n}})
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// hooksJSON is agentyard's hooks.json: one group per event with one
// handler, so each is trusted as "<file>:<event>:0:0".
func hooksJSON(exe string) (string, error) {
	hooks := map[string]any{}
	for _, ev := range HookEvents {
		hooks[ev] = []any{map[string]any{"hooks": []any{handler(exe, ev)}}}
	}
	return harness.IndentJSON(map[string]any{"hooks": hooks})
}

// trust is config.toml's hooks.state: each of agentyard's hooks trusted
// by its hash, keyed by where Codex sees hooks.json.
func trust(exe, hooksPath string) map[string]any {
	st := map[string]any{}
	for _, ev := range HookEvents {
		st[hooksPath+":"+snake(ev)+":0:0"] = map[string]any{"trusted_hash": TrustHash(ev, handler(exe, ev))}
	}
	return st
}

// seenAt is path as Codex names it: with the links on its way followed (an
// agentyard home behind one), else it asks about hooks that agentyard trusts.
// What isn't there yet has none.
func seenAt(in harness.Input, path string) string {
	if in.Isolation != harness.IsolationNone {
		return path
	}
	for dir, rest := path, ""; ; dir, rest = filepath.Dir(dir), filepath.Join(filepath.Base(dir), rest) {
		if p, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(p, rest)
		} else if dir == filepath.Dir(dir) {
			return path
		}
	}
}

// keepModel are the newer models Codex's own catalogue (models.json) offers
// in place of older ones, as Codex notes that its user has seen the offer:
// it asks at the first start ("Try new model"), before it takes a task, and
// the agent's model is what mesh.yaml says. Not the two it has dropped
// (gpt-5.4 and gpt-5.4-mini), which it can't run any more.
var keepModel = map[string]any{
	"gpt-5.5":       "gpt-6-sol",
	"gpt-5.6-sol":   "gpt-6-sol",
	"gpt-5.6-terra": "gpt-6-sol",
	"gpt-5.6-luna":  "gpt-6-luna",
}

// config is agentyard's keys in config.toml.
func config(in harness.Input, home string) map[string]any {
	approval, sandbox := "never", "danger-full-access"
	if in.Permissions.Mode != harness.PermSkip {
		// Codex asks when the model wants more than its own sandbox
		// gives: the closest it has to asking before each tool use.
		approval, sandbox = "on-request", "workspace-write"
	}
	c := map[string]any{
		"approval_policy":             approval,
		"sandbox_mode":                sandbox,
		"check_for_update_on_startup": false,
		"cli_auth_credentials_store":  "file",
		"file_opener":                 "none",
		"analytics":                   map[string]any{"enabled": false},
		"feedback":                    map[string]any{"enabled": false},
		"otel":                        map[string]any{"exporter": "none", "metrics_exporter": "none", "trace_exporter": "none"},
		"features": map[string]any{
			"daemon_auto_start": false, "daemon_updates": false, "in_app_updates": false,
			"plugins": false, "remote_plugin": false, "apps": false, "memories": false,
		},
		"notice": map[string]any{"hide_full_access_warning": true, "model_migrations": keepModel},
		// show_tooltips only hides the startup tip: Codex 0.179 still
		// fetches its announcement tip from raw.githubusercontent.com at
		// every TUI start (tooltips::announcement::prewarm in
		// tui/src/lib.rs, unconditional), and no config key or variable
		// turns that off. A sandbox's egress denies it (harmless: a 2 s
		// GET with no credentials); an unisolated agent makes it, as the
		// user's own Codex does.
		"tui": map[string]any{
			"show_tooltips": false, "notifications": false, "disable_paste_burst": true,
			// agentyard reads its status from the title (Status.Title).
			"terminal_title": []any{"activity", "thread-name", "project-name"},
		},
		"projects":    map[string]any{in.Workdir: map[string]any{"trust_level": "trusted"}},
		"mcp_servers": servers(in),
		"hooks":       map[string]any{"state": trust(in.HookExe, seenAt(in, homeFile(in, home, HooksFile)))},
	}
	if in.Model != "" {
		c["model"] = in.Model
	}
	return c
}

// servers is the agent's MCP servers: agentyard's own, with no approval
// prompt and a timeout past its longest wait, and the spec's.
func servers(in harness.Input) map[string]any {
	ay := in.Agentyard
	k, v, _ := strings.Cut(HarnessEnv, "=")
	out := map[string]any{
		ay.Name: map[string]any{
			"command": ay.Command[0], "args": anyList(ay.Command[1:]),
			"env":                         map[string]any{k: v},
			"env_vars":                    anyList(guestVars),
			"startup_timeout_sec":         30,
			"tool_timeout_sec":            mcpTimeout,
			"default_tools_approval_mode": "approve",
		},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			out[m.Name] = map[string]any{"url": m.URL}
		default:
			srv := map[string]any{"command": m.Command[0], "args": anyList(m.Command[1:])}
			if len(m.Env) > 0 {
				env := map[string]any{}
				for k, v := range m.Env {
					env[k] = v
				}
				srv["env"] = env
			}
			out[m.Name] = srv
		}
	}
	return out
}

func anyList(s []string) []any {
	out := make([]any, len(s))
	for i, x := range s {
		out[i] = x
	}
	return out
}

// tomlText is v as TOML.
func tomlText(v map[string]any) (string, error) {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(v); err != nil {
		return "", err
	}
	return b.String(), nil
}

// instructionsMark starts the AGENTS.md agentyard writes, so it removes
// only its own.
const instructionsMark = "<!-- agentyard: the spec's instructions -->\n"

// render is the files the Codex adapter renders into <state>/codex (home
// is where Codex sees it).
func render(in harness.Input, cfg, home, mode string) ([]harness.File, error) {
	conf, err := tomlText(config(in, home))
	if err != nil {
		return nil, err
	}
	hooks, err := hooksJSON(in.HookExe)
	if err != nil {
		return nil, err
	}
	perm := "no approvals, no sandbox of its own"
	if in.Permissions.Mode != harness.PermSkip {
		perm = "asks on request, its own workspace-write sandbox"
	}
	out := []harness.File{
		{Rel: ConfigFile, Purpose: "merged (Codex writes back into it): " + perm + "; updates, analytics, telemetry, its daemon and plugins off; " + in.Workdir + " trusted; MCP servers; agentyard's hooks trusted", Content: conf, Merge: harness.MergeKeys},
		{Rel: HooksFile, Purpose: fmt.Sprintf("agentyard's hooks (%d events)", len(HookEvents)), Content: hooks, Merge: harness.MergeReplace},
	}
	if in.Instructions != "" {
		out = append(out, harness.File{Rel: InstructionsFile, Purpose: "the spec's instructions (the repo's own AGENTS.md is still read)", Content: instructionsMark + in.Instructions + "\n", Merge: harness.MergeOwned})
	}
	purpose := map[string]string{
		harness.AuthReuse:  "the ChatGPT login Codex sees: the placeholder as access_token, no refresh_token (re-rendered at every start)",
		harness.AuthAPIKey: "the API key login Codex sees: the placeholder as OPENAI_API_KEY (re-rendered at every start)",
	}[mode]
	if purpose == "" {
		purpose = "Codex's own login, made in its window: kept (agentyard's placeholder login is removed)"
	}
	out = append(out, harness.File{Rel: AuthFile, Purpose: purpose, Merge: harness.MergeLogin})
	for i := range out {
		out[i].Path = filepath.Join(cfg, filepath.FromSlash(out[i].Rel))
	}
	return out, nil
}

// --- Render ---

// LoginBackup is where a login made in the sandbox is moved when reuse or
// an API key replaces it, so switching modes never silently loses it.
const LoginBackup = AuthFile + ".agentyard-login-backup"

// loginLife is how far ahead the placeholder login's times are: Codex
// refreshes a login whose last_refresh is 8 days old (or whose token is
// near its exp), and a sandbox can't (no refresh token, auth.openai.com
// denied). The real token's lifetime is the host's business: the swap
// re-reads it at every request.
const loginLife = 10 * 365 * 24 * time.Hour

// Render writes the agent's Codex home. In a VM it must be running (the
// placeholder is read from it), and Codex must not be.
func (Adapter) Render(d harness.Dir, list []harness.File, in harness.RenderInput) error {
	files := map[string]*harness.File{}
	for i := range list {
		files[list[i].Rel] = &list[i]
	}
	for _, name := range []string{ConfigFile, HooksFile} {
		if files[name] == nil {
			return fmt.Errorf("the plan renders no Codex %s (harness %s)", name, Name)
		}
	}
	if err := mergeConfig(d, files[ConfigFile]); err != nil {
		return err
	}
	if err := d.Write(HooksFile, []byte(files[HooksFile].Content)); err != nil {
		return err
	}
	if f := files[InstructionsFile]; f != nil {
		if err := d.Write(InstructionsFile, []byte(f.Content)); err != nil {
			return err
		}
	} else if b, ok, err := d.Read(InstructionsFile); err == nil && ok && bytes.HasPrefix(b, []byte(instructionsMark)) {
		if err := d.Remove(InstructionsFile); err != nil {
			return err
		}
	}
	switch in.AuthMode {
	case harness.AuthReuse, harness.AuthAPIKey:
		if in.Credentials == 0 {
			// Unisolated, with no login of the account's to reuse: Codex
			// asks for its own in its window.
			return dropOurs(d)
		}
		ph, err := in.Placeholder()
		if err != nil {
			return err
		}
		if ph == "" {
			return dropOurs(d)
		}
		var meta harness.LoginMeta
		mode := in.AuthMode
		if in.AuthMode == harness.AuthReuse {
			if meta, err = in.Login(); err != nil {
				return err
			}
			if meta.Kind == harness.KindAPIKey {
				mode = harness.AuthAPIKey // the host Codex's own key
			}
		}
		return writeLogin(d, mode, ph, meta, in.Now)
	default:
		// login: a placeholder login would only fail. A login made in the
		// sandbox stays.
		return dropOurs(d)
	}
}

// dropOurs removes agentyard's placeholder login, if that's what
// auth.json holds.
func dropOurs(d harness.Dir) error {
	b, ok, err := d.Read(AuthFile)
	defer clear(b)
	if err == nil && ok && isOurs(b) {
		return d.Remove(AuthFile)
	}
	return nil
}

// isOurs reports whether an auth.json holds agentyard's placeholder: a
// smolvm one, or the swap proxy's.
func isOurs(b []byte) bool {
	var v authJSON
	if json.Unmarshal(b, &v) != nil {
		return false
	}
	ph := func(s string) bool {
		return strings.HasPrefix(s, "SMOL_PLACEHOLDER_") || strings.Contains(s, "smph") && !strings.Contains(s, ".")
	}
	if v.APIKey != nil && ph(*v.APIKey) {
		return true
	}
	return v.Tokens != nil && ph(v.Tokens.AccessToken) && v.Tokens.RefreshToken == ""
}

// authJSON is Codex's auth.json, as far as agentyard reads or writes it.
// It's written only with a placeholder; reading it (to tell a login made
// in the sandbox from agentyard's) never keeps a token.
type authJSON struct {
	AuthMode string  `json:"auth_mode"`
	APIKey   *string `json:"OPENAI_API_KEY"`
	Tokens   *struct {
		IDToken      string `json:"id_token"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		AccountID    string `json:"account_id,omitempty"`
	} `json:"tokens"`
	LastRefresh string `json:"last_refresh,omitempty"`
}

// writeLogin writes the login Codex sees: reuse, a ChatGPT login with the
// placeholder as its access token, an empty refresh token and an unsigned
// id_token carrying the login's non-secret claims; api_key, the
// placeholder as the key. A login made in the sandbox is moved aside
// first, not overwritten.
func writeLogin(d harness.Dir, mode, ph string, m harness.LoginMeta, now time.Time) error {
	if b, ok, err := d.Read(AuthFile); err == nil && ok && len(bytes.TrimSpace(b)) > 0 && !isOurs(b) {
		clear(b)
		if err := d.Rename(AuthFile, LoginBackup); err != nil {
			return fmt.Errorf("moving the sandbox's own Codex login aside: %w", err)
		}
	}
	var rec map[string]any
	if mode == harness.AuthAPIKey {
		rec = map[string]any{"auth_mode": "apikey", "OPENAI_API_KEY": ph, "tokens": nil}
	} else {
		rec = map[string]any{
			"auth_mode":      "chatgpt",
			"OPENAI_API_KEY": nil,
			"tokens": map[string]any{
				"id_token":      idToken(m, now),
				"access_token":  ph,
				"refresh_token": "",
				"account_id":    m.AccountID,
			},
			"last_refresh": now.Add(loginLife).UTC().Format(time.RFC3339),
		}
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(AuthFile, append(b, '\n'))
}

// authClaims is the id_token claim Codex reads its plan and ids from.
const authClaims = "https://api.openai.com/auth"

// idToken is an unsigned JWT with the login's non-secret claims: Codex
// decodes the id_token without checking its signature, for the account
// it shows and sends.
func idToken(m harness.LoginMeta, now time.Time) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	auth := map[string]any{}
	if m.SubscriptionType != "" {
		auth["chatgpt_plan_type"] = m.SubscriptionType
	}
	if m.AccountID != "" {
		auth["chatgpt_account_id"] = m.AccountID
	}
	if m.UserID != "" {
		auth["chatgpt_user_id"] = m.UserID
	}
	claims := map[string]any{"exp": now.Add(loginLife).Unix(), authClaims: auth}
	if m.Email != "" {
		claims["email"] = m.Email
	}
	return enc(map[string]any{"alg": "none", "typ": "JWT"}) + "." + enc(claims) + "." + base64.RawURLEncoding.EncodeToString([]byte("agentyard"))
}

// owned are config.toml's tables agentyard owns whole: the spec says
// every MCP server.
var owned = []string{"mcp_servers"}

// mergeConfig merges agentyard's keys into config.toml and keeps the
// rest (Codex's own writes: trust answers, dismissed notices, hook
// trust). Tables merge key by key; mcp_servers is replaced. A file that
// isn't TOML is replaced (Codex would refuse to start with it).
func mergeConfig(d harness.Dir, f *harness.File) error {
	var ours map[string]any
	if _, err := toml.Decode(f.Content, &ours); err != nil {
		return fmt.Errorf("planned %s isn't TOML: %v", ConfigFile, err)
	}
	cur := map[string]any{}
	if b, ok, err := d.Read(ConfigFile); err == nil && ok {
		if _, err := toml.Decode(string(b), &cur); err != nil || cur == nil {
			cur = map[string]any{}
		}
	}
	for _, k := range owned {
		delete(cur, k)
	}
	// An offer of a newer Codex's, answered in its window, stays answered.
	if n, ok := cur["notice"].(map[string]any); ok {
		if seen, ok := n["model_migrations"].(map[string]any); ok {
			if o, ok := ours["notice"].(map[string]any); ok {
				if m, ok := o["model_migrations"].(map[string]any); ok {
					merge(m, seen)
				}
			}
		}
	}
	merge(cur, ours)
	text, err := tomlText(cur)
	if err != nil {
		return err
	}
	return d.Write(ConfigFile, []byte(text))
}

// merge sets src's keys in dst, merging tables key by key.
func merge(dst, src map[string]any) {
	for _, k := range slices.Sorted(maps.Keys(src)) {
		sv := src[k]
		if sm, ok := sv.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = sv
	}
}
