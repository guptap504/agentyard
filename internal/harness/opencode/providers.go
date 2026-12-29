package opencode

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Provider is one of OpenCode's model providers (an integration, by its
// id in OpenCode's credential store and in models.dev) whose host login
// agentyard can hand an agent as a placeholder: an API key, or one of its
// sign-ins (SignIns). Everything per provider is data here; the code
// paths are the same for each.
type Provider struct {
	ID    string // OpenCode's integration and provider id ("anthropic")
	Label string
	// Env is the variable OpenCode reads its API key from: an api_key
	// mode agent's placeholder goes there.
	Env string
	// Hosts are where its API key goes ("": it takes none agentyard
	// knows where to send).
	Hosts []string
	// Prefix starts a real key, for a placeholder that looks like one.
	Prefix string
	// SignIns are its OAuth sign-ins agentyard reuses, by OpenCode's
	// method id.
	SignIns []SignIn
	// NoSignIn says why a sign-in of a method SignIns doesn't name isn't
	// reused ("": agentyard doesn't know where its token goes).
	NoSignIn string
	// NoKey says why its API key isn't reused ("" with Hosts: it is).
	NoKey string
	// Also are other providers (models.dev ids) whose models log in with
	// this integration's login: OpenCode Go's opencode-go uses OpenCode
	// Zen's opencode credential.
	Also []string
}

// SignIn is one OpenCode sign-in method whose access token agentyard swaps
// in on egress: the agent's own copy of the sign-in holds a placeholder,
// no refresh token, and an expiry so far ahead that its OpenCode never
// refreshes it (the host's OpenCode does, and the daemon re-reads it).
type SignIn struct {
	Method string // OpenCode's method id ("chatgpt-token-sharing")
	Label  string // "ChatGPT sign-in"
	// Hosts are where its access token goes; Paths limit it on a host
	// that also serves something else (a token or account endpoint).
	Hosts []string
	Paths map[string][]string
	// Prefix starts a real token, for a placeholder shaped like one.
	Prefix string
	// Keep are the sign-in's metadata keys the agent's copy carries (its
	// account and client ids: never a secret, such as a signing key).
	Keep []string
	// TokenIsRefresh: OpenCode sends the token it keeps as the refresh
	// token (a GitHub Copilot sign-in keeps the same GitHub token as both),
	// so the agent's copy has the placeholder there too.
	TokenIsRefresh bool
	// Refresh is its token endpoint, never in an agent's egress (docs and
	// tests): "" when it has none.
	Refresh string
	// Check refuses a sign-in whose metadata sends its token somewhere
	// Hosts doesn't name (an Enterprise or self-hosted server).
	Check func(meta map[string]any) error
}

// Providers are the providers agentyard reuses a host login of, in the
// order an agent with no model picks among the host's logins.
var Providers = []Provider{
	{ID: "anthropic", Label: "Anthropic", Env: "ANTHROPIC_API_KEY", Hosts: []string{"api.anthropic.com"}, Prefix: "sk-ant-api03-",
		NoSignIn: "OpenCode " + Version + " has no Claude Pro/Max sign-in (an older OpenCode's, or a plugin's, can't be used by the agent's): add an Anthropic API key to OpenCode on the host, or set an api_key"},
	{ID: "openai", Label: "OpenAI", Env: "OPENAI_API_KEY", Hosts: []string{"api.openai.com"}, Prefix: "sk-proj-",
		SignIns: []SignIn{
			{Method: "chatgpt-token-sharing", Label: "ChatGPT sign-in", Hosts: []string{"api.openai.com"},
				Keep: []string{"clientID", "scopes", "email"}, Refresh: "https://auth.openai.com/api/accounts/oauth/token"},
			{Method: "chatgpt-browser", Label: "ChatGPT sign-in (Codex)", Hosts: []string{"chatgpt.com"},
				Paths: map[string][]string{"chatgpt.com": {"/backend-api/codex"}}, Keep: []string{"accountID"},
				Refresh: "https://auth.openai.com/oauth/token"},
			{Method: "chatgpt-headless", Label: "ChatGPT sign-in (Codex device code)", Hosts: []string{"chatgpt.com"},
				Paths: map[string][]string{"chatgpt.com": {"/backend-api/codex"}}, Keep: []string{"accountID"},
				Refresh: "https://auth.openai.com/oauth/token"},
		}},
	{ID: "github-copilot", Label: "GitHub Copilot", Hosts: copilotHosts, Prefix: "gho_",
		SignIns: []SignIn{{Method: "device", Label: "GitHub Copilot sign-in", Hosts: copilotHosts,
			// The token is a whole GitHub token: on api.github.com only
			// Copilot's own account lookup gets it.
			Paths: map[string][]string{"api.github.com": {"/copilot_internal"}}, Prefix: "gho_",
			Keep: []string{"apiEndpoint"}, TokenIsRefresh: true, Check: copilotCheck}}},
	{ID: "opencode", Label: "OpenCode Zen (and Go)", Env: "OPENCODE_API_KEY", Hosts: []string{"opencode.ai"}, Also: []string{"opencode-go"},
		SignIns: []SignIn{{Method: "device", Label: "OpenCode sign-in", Hosts: []string{"opencode.ai"},
			// The Console's token endpoint is on the same host: the token
			// goes only to inference and the Console's API.
			Paths: map[string][]string{"opencode.ai": {"/inference", "/zen", "/console/api"}},
			Keep:  []string{"orgID", "orgName"}, Refresh: "https://opencode.ai/console/auth/device/token", Check: consoleCheck}}},
	{ID: "xai", Label: "xAI", Env: "XAI_API_KEY", Hosts: []string{"api.x.ai"}, Prefix: "xai-",
		SignIns: []SignIn{
			{Method: "device", Label: "xAI sign-in", Hosts: []string{"api.x.ai"}, Refresh: "https://auth.x.ai/oauth2/token"},
			{Method: "browser", Label: "xAI sign-in", Hosts: []string{"api.x.ai"}, Refresh: "https://auth.x.ai/oauth2/token"},
		}},
	{ID: "google", Label: "Google", Env: "GOOGLE_GENERATIVE_AI_API_KEY", Hosts: []string{"generativelanguage.googleapis.com"}, Prefix: "AIza"},
	{ID: "google-ai-plan", Label: "Google AI plan", NoKey: "it has no API key",
		SignIns: []SignIn{{Method: "google", Label: "Google AI plan sign-in", Hosts: []string{"generativelanguage.googleapis.com"},
			// Its DPoP signing key stays on the host: the agent's copy never
			// refreshes.
			Keep: []string{"email", "sub"}, Refresh: "https://oauth2.googleapis.com/token"}}},
	{ID: "openrouter", Label: "OpenRouter", Env: "OPENROUTER_API_KEY", Hosts: []string{"openrouter.ai"}, Prefix: "sk-or-v1-"},
	{ID: "groq", Label: "Groq", Env: "GROQ_API_KEY", Hosts: []string{"api.groq.com"}, Prefix: "gsk_"},
	{ID: "mistral", Label: "Mistral", Env: "MISTRAL_API_KEY", Hosts: []string{"api.mistral.ai"}},
	{ID: "deepseek", Label: "DeepSeek", Env: "DEEPSEEK_API_KEY", Hosts: []string{"api.deepseek.com"}, Prefix: "sk-"},
	{ID: "togetherai", Label: "Together AI", Env: "TOGETHER_AI_API_KEY", Hosts: []string{"api.together.xyz"}},
	{ID: "fireworks", Label: "Fireworks", Env: "FIREWORKS_API_KEY", Hosts: []string{"api.fireworks.ai"}, Prefix: "fw_"},
	{ID: "cerebras", Label: "Cerebras", Env: "CEREBRAS_API_KEY", Hosts: []string{"api.cerebras.ai"}, Prefix: "csk-"},
	{ID: "moonshotai", Label: "Moonshot AI", Env: "MOONSHOT_API_KEY", Hosts: []string{"api.moonshot.ai"}, Prefix: "sk-"},
	{ID: "cohere", Label: "Cohere", Env: "COHERE_API_KEY", Hosts: []string{"api.cohere.ai"}},
	{ID: "deepinfra", Label: "DeepInfra", Env: "DEEPINFRA_API_KEY", Hosts: []string{"api.deepinfra.com"}},
	// Known, and why not.
	{ID: "amazon-bedrock", Label: "Amazon Bedrock",
		NoKey:    "Bedrock signs every request with AWS SigV4, and a placeholder can't be swapped into a signature",
		NoSignIn: "Bedrock signs every request with AWS SigV4, and a placeholder can't be swapped into a signature"},
	{ID: "azure", Label: "Azure OpenAI", NoKey: "its host is the user's own Azure resource, which agentyard doesn't know",
		NoSignIn: "its Azure CLI login stays with the Azure CLI on the host"},
	{ID: "google-vertex", Label: "Google Vertex AI", NoKey: "it signs in with Google Cloud credentials, which stay on the host",
		NoSignIn: "it signs in with Google Cloud credentials, which stay on the host"},
	{ID: "gitlab", Label: "GitLab", NoKey: "its host is the user's own GitLab instance", NoSignIn: "its host is the user's own GitLab instance"},
}

// copilotHosts are where a GitHub Copilot token goes: the Copilot API (by
// plan: individual, business, enterprise) and Copilot's account lookup on
// api.github.com (path-limited).
var copilotHosts = []string{"api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com",
	"api.enterprise.githubcopilot.com", "api.github.com"}

// copilotCheck refuses a GitHub Enterprise sign-in (its hosts are the
// user's own) and an API endpoint agentyard doesn't know.
func copilotCheck(meta map[string]any) error {
	if e, _ := meta["enterpriseUrl"].(string); e != "" {
		return fmt.Errorf("it's a GitHub Enterprise sign-in (%s), whose hosts agentyard doesn't swap tokens for", e)
	}
	if e, _ := meta["apiEndpoint"].(string); e != "" {
		u, err := url.Parse(e)
		if err != nil || u.Scheme != "https" || !slices.Contains(copilotHosts, u.Hostname()) {
			return fmt.Errorf("its Copilot API endpoint (%s) isn't one agentyard swaps tokens for", e)
		}
	}
	return nil
}

// consoleCheck refuses a sign-in to an OpenCode Console other than
// opencode.ai's.
func consoleCheck(meta map[string]any) error {
	s, _ := meta["server"].(string)
	if s == "" || s == "https://opencode.ai/console" || strings.HasPrefix(s, "https://console.opencode.ai") {
		return nil
	}
	return fmt.Errorf("it's a sign-in to another OpenCode Console (%s), whose host agentyard doesn't swap tokens for", s)
}

// providerByID is the provider with id (or whose login id's models use,
// Also), and whether agentyard knows it.
func providerByID(id string) (Provider, bool) {
	for _, p := range Providers {
		if p.ID == id || slices.Contains(p.Also, id) {
			return p, true
		}
	}
	return Provider{ID: id, Label: plainID(id)}, false
}

// plainID is a provider's id for a message: someone's plugin may have named
// it anything.
func plainID(id string) string {
	if r := []rune(id); len(r) > 40 {
		id = string(r[:40]) + "…"
	}
	if id == "" || strings.ContainsFunc(id, func(r rune) bool { return !unicode.IsGraphic(r) }) {
		return strconv.Quote(id)
	}
	return id
}

// signIn is p's sign-in of method, if agentyard reuses it.
func (p Provider) signIn(method string) (SignIn, bool) {
	for _, s := range p.SignIns {
		if s.Method == method {
			return s, true
		}
	}
	return SignIn{}, false
}

// keyReused: p's API key can be reused (agentyard knows its hosts).
func (p Provider) keyReused() bool { return len(p.Hosts) > 0 && p.NoKey == "" }

// allHosts is every host any provider's key or sign-in goes to: the swap
// proxy's CA is constrained to them.
func allHosts() []string {
	var out []string
	add := func(hs []string) {
		for _, h := range hs {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	for _, p := range Providers {
		if p.keyReused() {
			add(p.Hosts)
		}
		for _, s := range p.SignIns {
			add(s.Hosts)
		}
	}
	return out
}
