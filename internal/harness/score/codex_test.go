package score

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

func init() { fixtures["codex"] = codexInputs }

// token is a JWT with claims.
func token(claims string) string {
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".c2ln"
}

func codexInputs() fixture {
	const api = "https://api.github.com/repos/openai/codex/releases/latest"
	sum := strings.Repeat("ab", 32)
	page := func(tag string, assets ...m) map[string]string {
		return map[string]string{api: js(m{"tag_name": tag, "assets": assets})}
	}
	asset := func(name, digest string) m { return m{"name": name, "digest": digest, "size": 1} }
	const linux, mac = "codex-package-x86_64-unknown-linux-musl.tar.gz", "codex-package-aarch64-apple-darwin.tar.gz"

	// A sign-in's tokens, and logins of every kind.
	const uuid = "f3c599ff-95e4-476e-9a66-1860aaf5b0d6"
	at := token(`{"exp":1797595200,"sub":"x"}`)
	id := token(`{"email":"me@example.com","https://api.openai.com/auth":{"chatgpt_plan_type":"pro","chatgpt_account_id":"` + uuid + `","chatgpt_user_id":"user-9"}}`)
	chat := func(access, id any, more m) string {
		t := m{"access_token": access, "id_token": id, "refresh_token": "rt-FAKE-REFRESH", "account_id": "acct-1"}
		for k, v := range more {
			t[k] = v
		}
		return js(m{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "tokens": t, "last_refresh": "2026-12-01T00:00:00Z"})
	}
	const key = `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-proj-FAKE-key-0123456789","tokens":null}`
	logins := []string{
		key, chat(at, id, nil), chat(at, id, m{"account_id": ""}), chat(at, id, m{"account_id": nil}), chat("fake-access", "x.e30.y", nil), chat("", id, nil), chat(nil, nil, nil), chat("a.b", "", nil), chat("x", id+"==", nil),
		chat(token(`{"exp":"soon"}`), token(`{"email":5,"https://api.openai.com/auth":{"chatgpt_plan_type":"plus"}}`), nil), chat(token(`{"exp":-1}`), token(`null`), m{"account_id": ""}), chat(token(`{"exp":9223372036854775807}`), token(`{"https://api.openai.com/auth":null}`), m{"account_id": ""}),
		chat(token(`{"exp":1.5}`), token(`[]`), nil), chat(token(`{"EXP":5}`), token(`{"email":"é\u0000"}`), m{"account_id": ""}), chat("a.%%%.c", "a.====.c", nil), chat("  padded ", id, nil),
		// An account and an e-mail address that look like tokens.
		chat(at, token(`{"email":"`+long+`","https://api.openai.com/auth":{"chatgpt_user_id":"`+long+`"}}`), nil), chat(at, id, m{"account_id": long}),
		`{"auth_mode":"apikey"}`, `{"auth_mode":"apikey","OPENAI_API_KEY":""}`, `{"auth_mode":"apikey","OPENAI_API_KEY":" \n"}`, `{"auth_mode":"apikey","OPENAI_API_KEY":" sk-x\n"}`, `{"OPENAI_API_KEY":"sk-old"}`, `{"OPENAI_API_KEY":"sk-old","tokens":{"access_token":""}}`,
		`{"OPENAI_API_KEY":"sk-old","tokens":{"access_token":"a"}}`, `{"OPENAI_API_KEY":5}`, `{"auth_mode":"personalAccessToken"}`, `{"auth_mode":"agentIdentity"}`, `{"auth_mode":"bedrockApiKey"}`, `{"auth_mode":"bedrockAccessKeys"}`, `{"auth_mode":"headers"}`, `{"auth_mode":"new"}`, `{"auth_mode":"` + long + `"}`,
		`{"AUTH_MODE":"apikey","openai_api_key":"sk-x"}`, `{"tokens":[]}`, `{"tokens":{"access_token":1}}`, `{"tokens":{"access_token":"a","id_token":{}}}`,
	}

	// The user's own Codex: where its login is, by its settings.
	conf := func(line string) map[string]string { return map[string]string{".codex/config.toml": line} }
	with := func(a, b map[string]string) map[string]string {
		out := map[string]string{}
		for _, x := range []map[string]string{a, b} {
			for k, v := range x {
				out[k] = v
			}
		}
		return out
	}
	item := func(home, v string) map[string]string {
		h := sha256.Sum256([]byte(home))
		a := "cli|" + hex.EncodeToString(h[:])[:16]
		return map[string]string{"keychain:Codex Auth/" + a: v, "secret-service:service=Codex Auth=username=" + a: v, "wincred:": v}
	}
	mine := item("/home/me/.codex", chat(at, id, nil))
	hosts := []host{
		{secrets: mine}, {files: conf(`cli_auth_credentials_store = "keyring"`), secrets: mine}, {files: conf(`cli_auth_credentials_store = "keyring"`)}, {files: conf(`cli_auth_credentials_store = "keyring"`), secrets: item("/home/me/.codex", "")},
		{files: conf(`cli_auth_credentials_store = "auto"`), secrets: mine}, {files: conf(`cli_auth_credentials_store = "auto"`)}, {files: with(conf(`cli_auth_credentials_store = "auto"`), map[string]string{".codex/auth.json": key})},
		{files: with(conf(`cli_auth_credentials_store = "auto"`), map[string]string{".codex/auth.json": `{}`}), secrets: item("/home/me/.codex", "{}")}, {files: with(conf(`cli_auth_credentials_store = "auto"`), map[string]string{".codex/auth.json": `{"auth_mode":"headers"}`})},
		{files: with(conf(`cli_auth_credentials_store = "ephemeral"`), map[string]string{".codex/auth.json": key})}, {files: with(conf(`cli_auth_credentials_store = "other"`), map[string]string{".codex/auth.json": key})},
		{files: with(conf(`cli_auth_credentials_store = 5`), map[string]string{".codex/auth.json": key})}, {files: with(conf("CLI_AUTH_CREDENTIALS_STORE = \"ephemeral\"\n[a]\nb = nan"), map[string]string{".codex/auth.json": key})},
		{env: map[string]string{"CODEX_HOME": "/home/me/alt"}, files: map[string]string{"alt/auth.json": key, ".codex/auth.json": chat(at, id, nil)}}, {env: map[string]string{"CODEX_HOME": "/home/me/alt/../alt/"}, files: map[string]string{"alt/config.toml": `cli_auth_credentials_store = "keyring"`}, secrets: item("/home/me/alt", key)},
		{env: map[string]string{"CODEX_HOME": "/home/me"}, files: map[string]string{"auth.json": key}}, {env: map[string]string{"CODEX_HOME": "."}, files: map[string]string{"auth.json": key}}, {env: map[string]string{"CODEX_HOME": "/"}, files: map[string]string{"/auth.json": key}},
		{env: map[string]string{"CODEX_ACCESS_TOKEN": "at-FAKE"}, files: map[string]string{".codex/auth.json": key}}, {env: map[string]string{"OPENAI_API_KEY": "sk-FAKE"}},
		{files: with(conf(`model_provider = "azure"`), map[string]string{".codex/auth.json": key})}, {files: with(conf(`model_provider = "openai"`), map[string]string{".codex/auth.json": key})}, {files: conf(`model_provider = "a\"b\n\u0001"`)}, {files: conf(`model_provider = "` + long + `"`)},
		{files: with(conf(`openai_base_url = "https://gateway.example.test/v1"`), map[string]string{".codex/auth.json": key})}, {files: with(conf(`openai_base_url = "https://api.openai.com/v1"`), map[string]string{".codex/auth.json": key})}, {files: with(conf(`openai_base_url = "https://chatgpt.com.evil.example.com"`), map[string]string{".codex/auth.json": key})},
		{files: conf(`openai_base_url = "https://gw.example.com/?key=sk-made-up-0123456789abcdef"`)}, {files: with(conf(`openai_base_url = "https://api.openai.com/?key=sk-made-up-0123456789abcdef"`), map[string]string{".codex/auth.json": key})},
		{files: with(conf(`forced_login_method = "api"`), map[string]string{".codex/auth.json": chat(at, id, nil)})}, {files: with(conf(`forced_login_method = "chatgpt"`), map[string]string{".codex/auth.json": key})}, {files: with(conf(`forced_login_method = "api"`), map[string]string{".codex/auth.json": key})},
		{files: with(conf(`forced_login_method = "chatgpt"`), map[string]string{".codex/auth.json": chat(at, id, nil)})}, {files: with(conf("[mcp_servers.x]\nenv = { KEY = \"sk-made-up\" }\n[model_providers.x]\nexperimental_bearer_token = \"t\""), map[string]string{".codex/auth.json": key})},
	}
	for _, l := range logins {
		hosts = append(hosts, host{files: map[string]string{".codex/auth.json": l}})
	}

	const ours, theirs = `{"auth_mode":"chatgpt","tokens":{"id_token":"x","access_token":"SMOL_PLACEHOLDER_CODEX_0","refresh_token":"","account_id":"a"}}`, `{"auth_mode":"chatgpt","tokens":{"id_token":"x.y.z","access_token":"eyJ.real.sig","refresh_token":"rt-FAKE","account_id":"a"}}`
	kept := []string{
		ours, theirs, `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-smph0123","tokens":null}`, `{"auth_mode":"chatgpt","tokens":{"access_token":"smph0123456789"}}`, `{"tokens":{"access_token":"smph0.123"}}`, `{"tokens":{"access_token":"smph0123","refresh_token":"rt"}}`, `{"OPENAI_API_KEY":"SMOL_PLACEHOLDER_A"}`,
		key, `{"OPENAI_API_KEY":"","tokens":{"access_token":"smph"}}`, `{"OPENAI_API_KEY":"sk-smph","tokens":5}`, `{"OPENAI_API_KEY":"sk-smph","last_refresh":5}`, `{"auth_mode":"apikey","tokens":{"access_token":"smph"}}`, " \n", `{"auth_mode":5,"OPENAI_API_KEY":"sk-smph"}`, `{"tokens":null}`,
	}
	states := []map[string]string{
		{"codex/auth.json/": ""}, {"codex/auth.json": "->/etc/hosts"}, {"codex/auth.json": strings.Repeat("x", 1<<20+1)}, {"codex/auth.json": strings.Repeat(" ", 1<<20)}, {"codex/auth.json": strings.Repeat("x", 1<<20)},
		{"codex/sessions/2026/12/18/rollout-1.jsonl": "{}"}, {"codex/sessions/2026/12/18/rollout-1.jsonl": "{}", "codex/auth.json": theirs}, {"codex/sessions/2026/12/18/rollout-1.json": "{}"}, {"codex/sessions/2026/12/rollout-1.jsonl": "{}"}, {"codex/sessions/a/b/c/rollout-.jsonl/": ""}, {"codex/sessions": "x"},
		{"real/sessions/2026/12/18/rollout-1.jsonl": "{}", "codex": "->real"}, {"codex": "->nowhere"},
	}
	for _, k := range kept {
		states = append(states, map[string]string{"codex/auth.json": k})
	}

	const everything = `openai_base_url = "http://127.0.0.1:1/v1"
approval_policy = "on-request"
model = "old"
n = 9007199254740993
f = 1.50
big = 1e300
odd = [nan, inf, -inf]
when = 2026-12-18T10:00:00.5+05:30
day = 2026-12-18
time = 10:00:00
local = 2026-12-18T10:00:00
none = []
mixed = [1, "a", [true], { a = 1 }]
inline = { x = { y = 1 }, l = [{ a = 1 }, { b = [] }] }
"a.b c" = "é \u0001 \" \\"

[tui]
screen_reader_detection_done = true
terminal_title = ["model"]

[projects."/elsewhere"]
trust_level = "untrusted"

[projects."/workspace"]
trust_level = "untrusted"
more = 1

[notice]
hide_full_access_warning = false

[notice.model_migrations]
"gpt-5.5" = "gpt-7"
"gpt-6-sol" = "gpt-7"

[mcp_servers.mine]
command = "x"

[hooks.state."/state/codex/hooks.json:stop:0:0"]
trusted_hash = "sha256:old"
enabled = false

[model_providers.x]
experimental_bearer_token = "made-up-token"
http_headers = { Authorization = "Bearer made-up" }

[[things]]
name = "a"

[[things.parts]]
n = 1

[[things]]
`
	return fixture{
		versions: []string{"0.99.0"},
		pages: []map[string]string{
			page("rust-v0.181.0", asset(linux, "sha256:"+sum), asset(mac, "sha256:"+sum), asset("other.tar.gz", "sha256:"+sum)), page("rust-v0.181.0", asset(linux, "sha256:zz")), page("rust-v0.181.0", asset(linux, "md5:"+sum)), page("rust-v0.181.0"),
			page("v0.181.0", asset(linux, "sha256:"+sum)), page("rust-v;rm -rf /", asset(linux, "sha256:"+sum)), page("rust-v0.181.0-alpha.1", asset(linux, "sha256:"+sum)), {api: `{"tag_name":1}`}, {api: `{"tag_name":"rust-v0.1.0","assets":{}}`},
		},
		models: []string{
			`{"models":[{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","description":"Most capable.","visibility":"list"},{"slug":"old","visibility":"hide"},{"slug":"bare","visibility":"list"}]}`, `{"models":[{"slug":"a"},null,{"slug":""},{"slug":"a","display_name":"","description":null}]}`,
			`{"models":[{"slug":"x","visibility":"hide"}]}`, `{"models":{}}`, `{"models":[{"slug":5}]}`, `{"models":[5]}`, `{"models":null}`, `{"Models":[{"SLUG":"x"}]}`, "Error: not logged in", `{"models":[{"slug":"` + long + `"}]}`,
		},
		names:  []string{"gpt-5.5-codex", "gpt-6-sol", "a\"b\nc", "--yolo"},
		metas:  []harness.LoginMeta{{SubscriptionType: "plus", AccountID: "acct-1", UserID: "user-1", Email: "me@example.com", TokenType: "Bearer", ExpiresAt: 1797595200000}, {AccountID: uuid}, {Email: "<é>&\xff@example.com"}, {Kind: harness.KindAPIKey, From: "/home/me/.codex/auth.json"}, {UserID: "user-1", SubscriptionType: "pro", Via: "studio"}},
		states: states, hosts: hosts, logins: logins,
		payload: map[string][]any{
			"hook_event_name": {"SessionStart", "Stop", "PostModelRequest"}, "session_id": {"s1", "s1", ""}, "thread_id": {"s1", "t2", ""}, "source": {"startup", "resume", ""}, "reason": {"exit", "quit", "logout", "prompt_input_exit", "user_exit", "other", ""},
			"prompt": {"do it", "[a2a · from b · task t-1] hi\n", ""}, "tool_name": {"Bash", "mcp__agentyard__a2a_list_peers", ""}, "status": {"failed", "failed", "completed", ""},
			"error": {"", "unexpected status 402", ".", "error sending request for url (https://auth.openai.com/oauth/token)", "Your access token could not be refreshed.", "Your access token could not be refreshed..", "auth.openai.com"},
		},
		hook:    [2]string{"UserPromptSubmit", `{"hook_event_name":"UserPromptSubmit","session_id":"s1","prompt":"do it"}`},
		titles:  []string{"work", "first prompt | work", "⠙ first prompt | work", "⣾ thread | work", "⠙ work", "[ ! ] Action Required | first prompt | work", "[ ! ]", "  [ ! ] x", "⠀ a | b", "⣿|b", "⣿ | ", "⟿ a | b", "⤀ a | b", "a ⠙ | b", "\xe2\xa0 | b"},
		screens: []string{"Error: account/read failed: account/read failed: workspace routing discovery una uthorized (401) (code -32603)", "Error: account/read failed: connection refused", "tool said unauthorized (401)", "ACCOUNT/READ\nFAI LED ( 4 0 1 )", "account/read failed (401", "account / read failed unauthorized"},
		homes: map[string][]string{
			"config.toml": {everything, everything, "notice = 5\nprojects = \"x\"\ntui = []\nmcp_servers = 1\n[[features]]\na = 1", "[notice]\nmodel_migrations = []", "[notice.model_migrations.\"gpt-5.5\"]\na = 1", "a = 1\na = 2", "# a comment", "[mcp_servers.x.env]\nKEY = unquoted"},
			"hooks.json":  {`{"hooks":{}}`}, "AGENTS.md": {"<!-- agentyard: the spec's instructions -->\nold\n", "<!-- agentyard: the spec's instructions -->", "the user's own", " <!-- agentyard: the spec's instructions -->\n"},
			"auth.json": append(kept, theirs, ours), "auth.json.agentyard-login-backup": {theirs},
		},
		mcp: []string{
			"model = \"x\"\n[mcp_servers.db]\ncommand = \"npx\"\nargs = [\"-y\", \"@x/db\"]\n[mcp_servers.web]\nurl = \"https://example.com/mcp\"\n", "[mcp_servers.a]\ncommand = \"x\"\nurl = \"u\"\nargs = []\n[mcp_servers.a.env]\nKEY = \"sk-made-up-0123456789\"\nB = \"\"\n[mcp_servers.b]\n[mcp_servers.b.env]\n",
			"mcp_servers = 5", "[[mcp_servers]]\na = 1", "[mcp_servers]\nx = 3", "[mcp_servers.x]\ncommand = 1", "[mcp_servers.x]\nargs = \"a\"", "[mcp_servers.x]\nargs = [1]", "[mcp_servers.x]\nenv = [\"a\"]", "[mcp_servers.x.env]\nA = 1", "[MCP_SERVERS.X]\nCommand = \"c\"\nARGS = [\"a\"]", "[mcp_servers]",
			"[mcp_servers.x.env]\nA = unquoted", "[mcp_servers.x]\nurl = unquoted", "[mcp_servers.x]\nn = 99999999999999999999", "[mcp_servers.x]\nn = 012", "[mcp_servers.x]\nn = 2026-99-99", "a = 1\na = 2", "a = \"\\q\"", "[mcp_servers.\"a b\"]\ncommand = \"c\"", "[mcp_servers." + long + "]\nurl = \"https://x.example.com/?key=" + long + "\"",
		},
	}
}
