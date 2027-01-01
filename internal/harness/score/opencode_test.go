package score

import (
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

func init() { fixtures["opencode"] = opencodeInputs }

// openDB are the statements of OpenCode 2.x's table of logins, with rows of
// {integration_id, label, value, active}.
func openDB(rows ...[4]any) string {
	s := "sql:DROP TABLE IF EXISTS credential;\nCREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)"
	for i, r := range rows {
		lit := func(v any) string {
			switch v := v.(type) {
			case nil:
				return "NULL"
			case string:
				return "'" + strings.ReplaceAll(v, "'", "''") + "'"
			}
			return fmt.Sprint(v)
		}
		s += fmt.Sprintf(";\nINSERT INTO credential VALUES ('crd_%d', %s, %s, %s, NULL, NULL, %s, %d, %d)", i, lit(r[0]), lit(r[1]), lit(r[2]), lit(r[3]), i/2, i)
	}
	return s
}

func openSignIn(method, access string, expires any, meta m) string {
	v := m{"type": "oauth", "methodID": method, "refresh": "REFRESH-" + access, "access": access, "expires": expires}
	if meta != nil {
		v["metadata"] = meta
	}
	return js(v)
}

func opencodeInputs() fixture {
	const api = "https://api.github.com/repos/anomalyco/opencode/releases/latest"
	sum := strings.Repeat("ab", 32)
	page := func(tag string, assets ...m) map[string]string {
		return map[string]string{api: js(m{"tag_name": tag, "assets": assets})}
	}
	asset := func(name, digest string) m { return m{"name": name, "digest": digest, "size": 1} }
	key := func(k string) string { return js(m{"type": "key", "key": k}) }
	oauth := func(id, method string, fields m) harness.LoginMeta {
		f := map[string]any{"method": method, "store": "opencode.db"}
		for k, v := range fields {
			f[k] = v
		}
		return harness.LoginMeta{AuthMethod: id, TokenType: "oauth", Fields: f}
	}
	later := func(m harness.LoginMeta, at int64, via string) harness.LoginMeta {
		m.ExpiresAt, m.Via = at, via
		return m
	}
	const far = 4102444800000 // 2100

	// Every kind of login there is, and what agents can't use.
	rows := [][4]any{
		{"anthropic", "x", key("sk-ant-old"), 0}, {"anthropic", "x", key("sk-ant-active"), 1}, {"anthropic", "x", key("sk-ant-other"), nil},
		{"openai", "x", openSignIn("chatgpt-token-sharing", "eyJchatgpt", far, m{"clientID": "cl-1", "scopes": []string{"openid"}, "email": "me@example.com", "models": []any{m{"id": "gpt"}}, "secret": "s"}), 1},
		{"github-copilot", "x", openSignIn("device", "gho_copilot", 0, m{"apiEndpoint": "https://api.individual.githubcopilot.com"}), 1},
		{"opencode", "x", openSignIn("device", "zen-access", far, m{"orgID": "org_1", "orgName": nil, "server": "https://opencode.ai/console"}), 1},
		{"google-ai-plan", "x", openSignIn("google", "ya29.access", far, m{"email": "me@example.com", "sub": "1", "dpopKey": m{"d": "PRIVATE"}}), 1},
		{"groq", "x", js(m{"type": "key", "key": "gsk_old", "configuration": m{"x": "y"}}), 1},
		{"xai", "x", openSignIn("browser", "", 1, nil), 1}, {"mistral", "x", key(""), 1},
		{"amazon-bedrock", "x", key("AKIA"), 1}, {"azure", "x", js(m{"type": "external", "methodID": "azure-cli"}), 1}, {"google-vertex", "x", openSignIn("adc", "y", 1, nil), 1},
		{"custom-llm", "x", key("ck-1"), 1}, {"custom-2", "x", openSignIn("pkce", "t", 1, nil), 1}, {"gitlab", "x", openSignIn("pkce", "glpat", far, nil), 1},
		{nil, "x", key("none"), 1}, {"", "x", key("empty"), 1}, {"two\nlines", "x", key("k"), 1}, {strings.Repeat("a name ", 9), "x", key("k"), 1},
		{"cohere", "x", js(m{"type": "odd"}), 1}, {"deepseek", "x", "null", 1}, {"deepinfra", "x", "{", 1}, {"cerebras", "x", `{"type":"key","key":5}`, 1}, {"fireworks", "x", `[]`, 1},
		{"togetherai", "x", `{"TYPE":"key","Key":"k"}`, 1}, {"moonshotai", "x", `{"type":"key","key":"k","metadata":[]}`, 1}, {"openrouter", "x", ` {"type":"key","key":"sk-or-v1-FAKE"}`, 1},
	}
	// Sign-ins whose token would go elsewhere, one in each store.
	var paths []map[string]string
	for _, c := range []struct {
		id, method, access string
		meta               m
	}{
		{"github-copilot", "device", "gho_x", m{"enterpriseUrl": "company.ghe.com"}}, {"github-copilot", "device", "gho_x", m{"apiEndpoint": "https://evil.example.com"}},
		{"github-copilot", "device", "gho_x", m{"apiEndpoint": "http://api.githubcopilot.com"}}, {"github-copilot", "device", "gho_x", m{"apiEndpoint": "https://api.githubcopilot.com:8443/x?y#z"}},
		{"github-copilot", "device", "gho_x", m{"apiEndpoint": "://%zz"}}, {"github-copilot", "device", "gho_x", m{"apiEndpoint": 5, "enterpriseUrl": ""}}, {"github-copilot", "device", "gho_x", m{"apiEndpoint": []any{nil, 1.5, m{}}}},
		{"opencode", "device", "z", m{"server": "https://console.example.com"}}, {"opencode", "device", "z", m{"server": "https://console.opencode.ai/x"}}, {"opencode", "device", "z", m{"server": "", "orgID": "o", "orgName": "An Org"}},
		{"anthropic", "oauth", "sk-ant-oat01-x", nil}, {"openai", "chatgpt-new", "x", m{}}, {"openai", "chatgpt-browser", "x", m{"accountID": "f3c599ff-95e4-476e-9a66-1860aaf5b0d6"}}, {"openai", "", "x", nil},
		{"google-ai-plan", "google", "x", m{"email": nil, "sub": 12345678901}}, {"google-ai-plan", "google", "x", m{"email": ""}},
	} {
		paths = append(paths, map[string]string{"opencode.db": openDB([4]any{c.id, "x", openSignIn(c.method, c.access, far, c.meta), 1})})
	}
	v1 := js(m{
		"anthropic": m{"type": "api", "key": "sk-ant-v1"}, "groq": m{"type": "api", "key": "gsk_v1", "metadata": m{"a": 1}},
		"openai":         m{"type": "oauth", "refresh": "REFRESH", "access": "eyJv1", "expires": 99, "accountId": "acc-1"},
		"github-copilot": m{"type": "oauth", "refresh": "gho_REFRESH", "access": "tid=copilot", "expires": 99, "enterpriseUrl": "ghe.example.com"},
		"xai":            m{"type": "oauth", "access": "x", "expires": 1}, "google-ai-plan": m{"type": "oauth", "access": "x", "expires": 1}, "opencode": m{"type": "oauth", "access": "x", "expires": 1, "metadata": m{"orgID": "o"}},
		"https://wellknown.example.com/": m{"type": "wellknown", "key": "K", "token": "t"}, "mistral/": m{"type": "wellknown", "token": "t"}, "cohere": 5, "": m{"type": "api", "key": "k"},
	})
	paths = append(paths,
		map[string]string{"data/": "", "data/opencode.db": openDB(rows...)}, map[string]string{"data/": "", "data/auth.json": v1}, map[string]string{"data/": "", "data/auth.json": v1, "data/opencode.db": openDB(rows[1])},
		map[string]string{"data/": "", "data/auth.json": v1, "data/opencode.db": "sql:CREATE TABLE IF NOT EXISTS session (id text)"}, map[string]string{"data/": "", "data/opencode.db": "sql:CREATE TABLE IF NOT EXISTS session (id text)"},
		map[string]string{"data/": "", "data/opencode.db": openDB()}, map[string]string{"data/": "", "data/opencode.db": openDB([4]any{nil, "x", key("k"), 1})}, map[string]string{"data/": "", "data/other": "x"},
		map[string]string{"data/": "", "data/opencode.db": "not a database, but long enough to be read as one"}, map[string]string{"data/": "", "data/opencode.db": ""}, map[string]string{"data/": "", "data/opencode.db/": ""},
		map[string]string{"data/": "", "data/auth.json/": ""}, map[string]string{"dev.json": " \n" + v1}, map[string]string{"data/": "", "data/opencode.db": "->nowhere", "data/auth.json": "->nowhere.json"},
		map[string]string{"dev.db": "sql:CREATE TABLE IF NOT EXISTS credential (id text, integration_id text, value text, time_created integer)"},
		// A name that looks like a token: nothing of it is shown.
		map[string]string{"auth.json": js(m{long: m{"type": "api", "key": "k"}})},
	)
	for _, j := range junk {
		paths = append(paths, map[string]string{"auth.json": j})
	}

	session := "sql:CREATE TABLE session_v2 (id text PRIMARY KEY)"
	mine := openSignIn("device", "gho_mine", 0, nil)
	const db = "opencode/data/opencode/opencode.db"
	const cf, pl, ag, lo, old = "config/opencode.json", "config/plugins/agentyard.js", "config/AGENTS.md", "config/agentyard-logins.json", "config/agentyard-login.json"
	return fixture{
		pages: []map[string]string{
			page("v2.8.0", asset("opencode-linux-x64.tar.gz", "sha256:"+sum), asset("opencode-darwin-arm64.zip", "sha256:"+sum), asset("other.zip", "sha256:"+sum)),
			page("v2.8.0", asset("opencode-linux-x64.tar.gz", "sha256:zz")), page("v2.8.0", asset("opencode-linux-x64.tar.gz", "md5:"+sum)), page("v2.8.0"),
			page("2.8.0", asset("opencode-linux-x64.tar.gz", "sha256:"+sum)), page("v;rm -rf /", asset("opencode-linux-x64.tar.gz", "sha256:"+sum)), {api: `{"tag_name":1}`}, {api: `{"tag_name":"v1.0.0","assets":{}}`},
		},
		models: []string{"anthropic/claude-sonnet-5-5\nopencode/free-model\r\nopencode-go/x\n\nsomeone/a/b\n  xai/grok  \nINFO 12:00 models/loaded ok\n/x\ny/\nplain\n", "two\twords/x\n", long + "/m\n", "é/✓\n"},
		names:  []string{"anthropic/claude-opus-5-5", "claude-opus-5-5", "github-copilot/gpt-5", "openai/gpt-5.5", "opencode/any-model", "opencode-go/deepseek-v4-pro", "groq/llama", "someone/x", "google-ai-plan/gemini", "amazon-bedrock/x", "azure/x", "/x", "xai/", "a\nb/c", "openrouter/x/y", strings.Repeat("long", 20) + "/x"},
		metas: []harness.LoginMeta{
			{AuthMethod: "anthropic", TokenType: "key"}, {AuthMethod: "groq", TokenType: "key", Fields: map[string]any{"id": "crd_1", "store": "opencode.db"}}, {AuthMethod: "opencode", TokenType: "key"}, {AuthMethod: "openrouter", TokenType: "key", Via: "studio"},
			{AuthMethod: "amazon-bedrock", TokenType: "key", Fields: map[string]any{"unusable": "it signs each request"}}, {AuthMethod: "azure", TokenType: "external", Fields: map[string]any{"unusable": "it's kept by another tool"}},
			{AuthMethod: "two\nlines", TokenType: "key", Fields: map[string]any{"unusable": "agentyard doesn't know where it goes"}}, {AuthMethod: "opencode", TokenType: "wellknown", Fields: map[string]any{"unusable": 5, "method": 5}},
			{AuthMethod: "anthropic", TokenType: "oauth", Fields: map[string]any{"method": "oauth", "unusable": "no Pro/Max sign-in"}},
			later(oauth("openai", "chatgpt-token-sharing", m{"id": "crd_2", "metadata": map[string]any{"clientID": "cl-1", "scopes": []any{"openid", 1.0}, "email": "me@example.com", "secret": "no"}}), far, ""),
			later(oauth("openai", "chatgpt-browser", m{"metadata": map[string]any{"accountID": nil, "x": 1.5}}), 1, ""), later(oauth("opencode", "device", m{"metadata": map[string]any{}}), far, "studio"),
			oauth("github-copilot", "device", m{"metadata": map[string]any{"apiEndpoint": "https://api.individual.githubcopilot.com"}}), later(oauth("xai", "browser", nil), 1, "studio"), later(oauth("xai", "device", m{"metadata": []any{1}}), far, ""),
			{AuthMethod: "google-ai-plan", TokenType: "oauth", Email: "me@example.com", ExpiresAt: far, Fields: map[string]any{"method": "google", "metadata": map[string]any{"email": "me@example.com", "sub": map[string]any{"a": nil, "b": []any{}}}}},
		},
		states: []map[string]string{
			{db: session}, {db: session + ";\nINSERT INTO session_v2 VALUES ('ses_x')"}, {db: "sql:CREATE TABLE IF NOT EXISTS session (id text)"}, {db: ""}, {db: "not a database"}, {db + "/": ""}, {db: "->nowhere"},
			{db: openDB([4]any{"xai", "agentyard", mine, 1})}, {db: openDB([4]any{"xai", "agentyard", mine, 1}, [4]any{"groq", "mine", key("k"), 1})}, {db: openDB([4]any{nil, "mine", key("k"), 1})}, {db: openDB()},
			{db: "not a database", db + "-wal": "not a log"}, {db: "not a database", db + "-wal": ""}, {db: "not a database", db + "-wal/": ""},
		},
		hosts:    []host{{env: map[string]string{"XDG_DATA_HOME": "/home/me/data"}}},
		logins:   []string{key("k"), openSignIn("device", "x", 1, nil)},
		paths:    paths,
		accounts: []string{"anthropic", "openai", "github-copilot", "opencode", "opencode-go", "google-ai-plan", "groq", "xai", "mistral", "amazon-bedrock", "azure", "google-vertex", "custom-llm", "custom-2", "gitlab", "two\nlines", "cohere", "deepseek", "togetherai", "openrouter", "https://wellknown.example.com"},
		payload: map[string][]any{
			"event": {"start", "prompt", "tool.after", ""}, "sessionID": {"ses_4b2f9c1d7ffeXyZ", ""}, "sub": {true, false, false}, "text": {"do it", "[a2a · from b · task t-1]\nhi ", ""}, "tool": {"shell", ""},
			"status": {"error", "failed", "completed", ""}, "error": {"", "ProviderAuthError", "APIError: HTTP 401: x", "APIError: rate limited", "TOKEN gone"}, "reused": {true, false}, "login": {"", "ok", "failed: OpenCode didn't take the login", "failed"},
		},
		hook:  [2]string{"prompt", `{"event":"prompt","sessionID":"ses_4b2f9c1d7ffeXyZ","sub":false,"text":"do it"}`},
		lines: []string{"Press ctrl+b to move running work to the background", "  Press ⌘B to move running work to the background \t", "Press a b to move running work to the background", "x Press y to move running work to the background"},
		homes: map[string][]string{
			cf:  {`{"theme":"x","update":"auto","model":"openai/old","providers":{"anthropic":{"settings":{"baseURL":"http://127.0.0.1:9/v1","apiKey":"sk-made-up-0123456789abcdef"}}},"n":12345678901234567890,"f":1.50,"z":null,"e":[],"o":{}}`, `{"mcp":{"servers":{"mine":{"type":"local"}}},"plugins":["x"],"permissions":null}`, "{\n  // a comment\n}"},
			pl:  {"old"},
			ag:  {"old instructions"},
			lo:  {`{"logins":[{"integrationID":"groq","type":"key","key":"SMOL_PLACEHOLDER_0"}]}`},
			old: {`{"key":"SMOL_PLACEHOLDER_0"}`},
		},
		mcp: []string{
			`{"mcp":{"servers":{"b":{"type":"remote","url":"https://x.example.com/mcp"},"a":{"type":"local","command":["npx","-y","x"],"environment":{"A":"1","KEY":"sk-made-up-0123456789"}},"c":{},"d":null}}}`,
			`{"mcp":{"servers":{"x":{"command":"npx"}}}}`, `{"mcp":{"servers":{"x":{"command":["a",null],"environment":{"A":null},"url":null}}}}`, `{"mcp":{"servers":[]}}`, `{"mcp":{"servers":{"x":3}}}`, `{"mcp":null}`, `{"MCP":{"Servers":{"x":{"COMMAND":[],"environment":{}}}}}`, `{"mcp":{"servers":{"x":{"environment":{"A":1}}}}}`,
			`{"mcp":{"servers":{"` + long + `":{"url":"https://x.example.com/?key=` + long + `"}}}}`,
		},
	}
}
