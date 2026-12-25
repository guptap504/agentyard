package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// The host pi's logins (pi 1.10.0: packages/ai/src/auth, env-api-keys.ts,
// coding-agent's auth-storage.ts and model-resolver.ts):
//
//   - its agent dir is $PI_CODING_AGENT_DIR, else ~/.pi/agent, on every
//     OS; auth.json there holds one entry per provider, {"type":"oauth",
//     access, refresh, expires} or {"type":"api_key", key}, where a key
//     "!command" is the command's output and "$VAR" or "${VAR}" the
//     environment's;
//   - a provider's stored entry comes before its variables (ANTHROPIC_
//     AUTH_TOKEN, ANTHROPIC_OAUTH_TOKEN, ANTHROPIC_API_KEY, OPENAI_API_KEY,
//     …);
//   - the provider is settings.json's defaultProvider when it has a
//     login, else the first with one in pi's own order of providers.
//
// The login reused is that provider's: its sign-in or key, as a key the
// agent's auth.json reads from the placeholder (Anthropic's sign-in with
// its sk-ant-oat01- prefix, so pi sends it as one). A provider that signs
// its requests (Bedrock, Vertex), sends them to the user's own resource
// (Azure, Cloudflare) or needs a token exchange or proof the placeholder
// can't stand in for (Copilot, ChatGPT's Codex, Google AI Ultra) isn't
// reused; neither is another harness's login.

// providerOrder is pi's own order of providers for a default model.
var providerOrder = []string{
	"amazon-bedrock", "ant-ling", "anthropic", "openai", "azure", "openai-codex", "radius", "nvidia", "deepseek", "google",
	"google-vertex", "google-ai-ultra", "github-copilot", "openrouter", "vercel-ai-gateway", "xai", "groq", "cerebras", "zai",
	"zai-coding-cn", "mistral", "minimax", "minimax-cn", "moonshotai", "moonshotai-cn", "huggingface", "fireworks", "together",
	"baseten", "opencode", "opencode-go", "kimi-coding", "meta", "cloudflare-workers-ai", "cloudflare-ai-gateway",
}

// providerEnv are the variables pi reads a provider's key from when
// auth.json has none for it, beyond Provider.Env.
var providerEnv = map[string][]string{
	"anthropic":             {"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
	"amazon-bedrock":        {"AWS_BEARER_TOKEN_BEDROCK", "AWS_PROFILE", "AWS_ACCESS_KEY_ID"},
	"azure":                 {"AZURE_OPENAI_API_KEY"},
	"google-vertex":         {"GOOGLE_CLOUD_API_KEY"},
	"github-copilot":        {"COPILOT_GITHUB_TOKEN"},
	"cloudflare-workers-ai": {"CLOUDFLARE_API_KEY"}, "cloudflare-ai-gateway": {"CLOUDFLARE_API_KEY"},
	"radius": {"RADIUS_API_KEY"}, "opencode": {"OPENCODE_API_KEY"}, "opencode-go": {"OPENCODE_API_KEY"},
	"ant-ling": {"ANT_LING_API_KEY"},
}

// oauthAsKey are providers whose sign-in's access token pi sends as it
// sends a key: a bearer on the provider's API host.
var oauthAsKey = []string{"openai", "openrouter"}

var errNotReusable = harness.NotReusable("the host pi login can't be reused")

// provider is a provider agentyard can swap a key in for (nil: none).
func provider(id string) *Provider {
	for i := range providers {
		if providers[i].ID == id {
			return &providers[i]
		}
	}
	return nil
}

// agentDir is the host pi's agent dir.
func agentDir(h harness.HostEnv) string {
	if d := h.Getenv(HomeEnv); d != "" {
		return d
	}
	return filepath.Join(h.Home(), filepath.Dir(LoginFile))
}

// envOf is the variables pi reads id's key from, in its order.
func envOf(id string) []string {
	if v, ok := providerEnv[id]; ok {
		return v
	}
	if p := provider(id); p != nil {
		return []string{p.Env}
	}
	return nil
}

// FindLogin is the login the host pi would use (HostLogin.Find).
func FindLogin(ctx context.Context, h harness.HostEnv) (harness.Login, error) {
	dir := agentDir(h)
	authPath := filepath.Join(dir, AuthFile)
	stored := map[string]json.RawMessage{}
	if b, err := h.ReadFile(authPath); err == nil {
		err := json.Unmarshal(bytes.TrimSpace(b), &stored)
		clear(b)
		if err != nil {
			return harness.Login{}, fmt.Errorf("the host pi login file isn't JSON: %v", err)
		}
	}
	var st struct {
		Provider string `json:"defaultProvider"`
	}
	if b, err := h.ReadFile(filepath.Join(dir, Settings)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	has := func(id string) bool {
		if _, ok := stored[id]; ok {
			return true
		}
		return slices.ContainsFunc(envOf(id), func(k string) bool { return h.Getenv(k) != "" })
	}
	order := providerOrder
	if st.Provider != "" {
		order = append([]string{st.Provider}, providerOrder...)
	}
	// One agentyard can't give an agent is passed over for the next it can;
	// with no other, it's what the error is about.
	var cant error
	for _, id := range order {
		if !has(id) {
			continue
		}
		var l harness.Login
		var err error
		if raw, ok := stored[id]; ok {
			l, err = fromEntry(ctx, h, id, raw, authPath)
		} else {
			l, err = fromEnv(h, id)
		}
		if !errors.Is(err, errNotReusable) {
			return l, err
		}
		if cant == nil {
			cant = err
		}
	}
	if cant != nil {
		return harness.Login{}, cant
	}
	return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: pi has no login on this machine (%s, or a provider's key in your login shell): pi auth login anthropic", harness.ErrNoLogin, authPath),
		append([]harness.Place{harness.FilePlace(authPath)}, harness.EnvPlaces(keyEnvs()...)...)...)
}

// keyEnvs are the variables a provider's key is looked for in.
func keyEnvs() []string {
	var out []string
	for _, id := range providerOrder {
		for _, k := range envOf(id) {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

func notReusable(id, why string) error {
	return fmt.Errorf("%w: the host pi uses %s, which %s: set auth: { pi: { api_key: <ref> } } with a key for a provider agentyard knows (%s), or mode: login", errNotReusable, id, why, strings.Join(knownIDs(), ", "))
}

func knownIDs() []string {
	var out []string
	for _, p := range providers {
		out = append(out, p.ID)
	}
	return out
}

// fromEntry is the login an auth.json entry holds.
func fromEntry(ctx context.Context, h harness.HostEnv, id string, raw json.RawMessage, path string) (harness.Login, error) {
	var e struct {
		Type    string `json:"type"`
		Access  string `json:"access"`
		Key     string `json:"key"`
		Expires int64  `json:"expires"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return harness.Login{}, fmt.Errorf("the host pi %s login isn't the expected JSON: %v", id, err)
	}
	defer func() { e.Access, e.Key = "", "" }()
	p := provider(id)
	from := "its " + id + " entry in " + path
	switch e.Type {
	case "oauth":
		switch {
		case id == providers[0].ID:
			if renew := renewCommand(id); e.Expires > 0 && time.Until(time.UnixMilli(e.Expires)) < 45*time.Minute {
				// Refreshed in place under pi's own lock, as pi itself does
				// before a request; its output (the token) is discarded.
				out, _ := h.Shell(ctx, renew)
				clear(out)
				if b, err := h.ReadFile(path); err == nil {
					var v map[string]json.RawMessage
					if json.Unmarshal(b, &v) == nil && v[id] != nil {
						_ = json.Unmarshal(v[id], &e)
					}
					clear(b)
				}
			}
			l, err := anthropicToken(e.Access)
			l.ExpiresAt, l.From, l.AuthMethod = e.Expires, from, id
			return l, err
		case slices.Contains(oauthAsKey, id) && p != nil:
			if e.Access == "" {
				return harness.Login{}, fmt.Errorf("%w: no access token in pi's %s login", harness.ErrNoLogin, id)
			}
			exp := e.Expires
			if exp > 1<<52 { // a key that never expires (OpenRouter's)
				exp = 0
			}
			return harness.Login{AccessToken: e.Access, LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, ExpiresAt: exp, From: from, AuthMethod: id}}, nil
		}
		return harness.Login{}, notReusable(id+"'s sign-in", "needs a token exchange or a proof agentyard's placeholder can't stand in for")
	case "api_key":
		if p == nil {
			return harness.Login{}, notReusable(id, "sends to a host agentyard doesn't swap keys for")
		}
		key, err := resolveValue(ctx, h, e.Key)
		defer func() { key = "" }()
		if err != nil {
			return harness.Login{}, fmt.Errorf("the host pi %s key (%s): %w", id, path, err)
		}
		if key == "" {
			return harness.Login{}, fmt.Errorf("%w: pi's %s key is empty", harness.ErrNoLogin, id)
		}
		if id == providers[0].ID && strings.Contains(key, "sk-ant-oat") {
			l, err := anthropicToken(key) // pi sends it as a sign-in
			l.From, l.AuthMethod = from, id
			return l, err
		}
		return harness.Login{AccessToken: key, LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, From: from, AuthMethod: id}}, nil
	}
	return harness.Login{}, fmt.Errorf("%w: pi's %s entry is %q, not a login", harness.ErrNoLogin, id, e.Type)
}

// fromEnv is the login a provider's variables hold.
func fromEnv(h harness.HostEnv, id string) (harness.Login, error) {
	p := provider(id)
	if p == nil {
		return harness.Login{}, notReusable(id, "signs its requests or sends them to your own resource")
	}
	for _, k := range envOf(id) {
		v := strings.TrimSpace(h.Getenv(k))
		if v == "" {
			continue
		}
		m := harness.LoginMeta{Kind: harness.KindAPIKey, From: k + " in " + harness.EnvPlace(h.GOOS()), Env: k, AuthMethod: id}
		switch {
		case k == "ANTHROPIC_AUTH_TOKEN":
			m.Kind = harness.KindBearer
		case id == providers[0].ID && strings.Contains(v, "sk-ant-oat"):
			l, err := anthropicToken(v)
			l.From, l.Env, l.AuthMethod = m.From, k, id
			return l, err
		}
		return harness.Login{AccessToken: v, LoginMeta: m}, nil
	}
	return harness.Login{}, fmt.Errorf("%w: no %s key", harness.ErrNoLogin, id)
}

// anthropicToken is an Anthropic sign-in's token without its prefix (the
// sandbox's key template adds it back).
func anthropicToken(tok string) (harness.Login, error) {
	switch {
	case tok == "":
		return harness.Login{}, fmt.Errorf("%w: no access token in pi's Anthropic login", harness.ErrNoLogin)
	case !strings.HasPrefix(tok, TokenPrefix) || len(tok) == len(TokenPrefix):
		return harness.Login{}, fmt.Errorf("pi's Anthropic access token doesn't start %s, the shape agentyard knows; refusing it", TokenPrefix)
	}
	return harness.Login{AccessToken: tok[len(TokenPrefix):]}, nil
}

// renewCommand refreshes a provider's sign-in in place, as pi does.
func renewCommand(id string) string {
	return "pi auth print-bearer-token --provider " + id + " --min-expiry 45m"
}

// resolveValue is an auth.json key as pi reads it: "!command" is what the
// command prints; "$VAR", "${VAR}" are the environment's ("$$" a "$").
func resolveValue(ctx context.Context, h harness.HostEnv, v string) (string, error) {
	if cmd, ok := strings.CutPrefix(v, "!"); ok {
		out, err := h.Shell(ctx, cmd)
		defer clear(out)
		if err != nil {
			return "", fmt.Errorf("its command failed: %v", err)
		}
		return string(bytes.TrimSpace(out)), nil
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '$' || i+1 >= len(v) {
			b.WriteByte(v[i])
			continue
		}
		switch n := v[i+1]; {
		case n == '$' || n == '!':
			b.WriteByte(n)
			i++
		case n == '{':
			end := strings.IndexByte(v[i:], '}')
			if end < 0 {
				b.WriteString(v[i:])
				i = len(v)
				continue
			}
			b.WriteString(h.Getenv(v[i+2 : i+end]))
			i += end
		case n == '_' || n >= 'A' && n <= 'Z' || n >= 'a' && n <= 'z':
			j := i + 1
			for j < len(v) && (v[j] == '_' || v[j] >= 'A' && v[j] <= 'Z' || v[j] >= 'a' && v[j] <= 'z' || v[j] >= '0' && v[j] <= '9') {
				j++
			}
			b.WriteString(h.Getenv(v[i+1 : j]))
			i = j - 1
		default:
			b.WriteByte('$')
		}
	}
	return strings.TrimSpace(b.String()), nil
}
