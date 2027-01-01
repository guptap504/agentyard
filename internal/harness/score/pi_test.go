package score

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/scripts"
)

func init() { fixtures["pi"] = piInputs }

func piInputs() fixture {
	const api = "https://api.github.com/repos/earendil-works/pi/releases/latest"
	const far = 4102444800000 // 2100
	sum := strings.Repeat("ab", 32)
	page := func(tag string, assets ...m) map[string]string {
		return map[string]string{api: js(m{"tag_name": tag, "assets": assets})}
	}
	asset := func(name, digest string) m { return m{"name": name, "digest": digest, "size": 1} }
	key := func(k string) m { return m{"type": "api_key", "key": k} }
	oauth := func(access string, expires any) m {
		return m{"type": "oauth", "access": access, "refresh": "REFRESH-" + access, "expires": expires}
	}
	const token = "sk-ant-oat01-FAKEaccess"

	const auth, set = ".pi/agent/auth.json", ".pi/agent/settings.json"
	var hosts []host
	stored := func(entries m, more ...string) { // more: settings.json, then variables and their values
		h := host{files: map[string]string{auth: js(entries)}, env: map[string]string{}, helpers: map[string]string{"fake-pass openai": " sk-proj-FAKEkey\n", "fake-pass empty": " ", "fake-pass claude": token}}
		if len(more) > 0 && more[0] != "" {
			h.files[set] = more[0]
		}
		for i := 1; i+1 < len(more); i += 2 {
			h.env[more[i]] = more[i+1]
		}
		hosts = append(hosts, h)
	}
	set1 := func(k, v string) { hosts = append(hosts, host{env: map[string]string{k: v}}) }

	stored(m{"anthropic": oauth(token, far)})
	stored(m{"anthropic": oauth(token, far), "groq": key("gsk_FAKE")})
	stored(m{"anthropic": oauth(token, far), "groq": key("gsk_FAKE")}, `{"defaultProvider":"groq","defaultModel":"x"}`)
	for _, p := range []string{`{"defaultProvider":"anthropic"}`, `{"defaultProvider":"no such"}`, `{"defaultProvider":5}`, `{"DEFAULTPROVIDER":"xai"}`, `{"defaultProvider":"github-copilot"}`, `{"defaultProvider":""}`, `not JSON`} {
		stored(m{"anthropic": oauth(token, far), "xai": key("xai-FAKE"), "github-copilot": oauth("tid=x", far), "no such": key("k")}, p)
	}
	// A sign-in that ends soon is renewed.
	for _, at := range []any{1, 0, -1, nil, 1.5, "soon", 1e30} {
		stored(m{"anthropic": oauth(token, at)})
	}
	for _, t := range []string{"", "sk-ant-oat01-", "other-shape", " " + token, "sk-ant-api03-x"} {
		stored(m{"anthropic": oauth(t, far)})
		stored(m{"anthropic": key(t)})
		set1("ANTHROPIC_OAUTH_TOKEN", t)
		set1("ANTHROPIC_API_KEY", t)
		set1("ANTHROPIC_AUTH_TOKEN", t)
	}
	// A key, as pi reads one.
	for _, k := range []string{"sk-proj-FAKEkey", "$MY_KEY", "${MY_KEY}", " ${MY_KEY}\n", "$MY_KEY-x", "a${MY_KEY}b$MY_KEY", "${MY_KEY", "$$MY_KEY", "$!x", "$", "x$", "$1", "${}", "$NONE", "${NONE}", "é$MY_KEY✓", "", "  ", "!fake-pass openai", "!fake-pass empty", "!fake-pass claude", "!no such", "!", " !fake-pass openai", "$CLAUDE"} {
		stored(m{"openai": key(k)}, "", "MY_KEY", "sk-proj-FAKEkey ", "CLAUDE", token)
		stored(m{"anthropic": key(k)}, "", "MY_KEY", "sk-ant-api03-FAKEkey", "CLAUDE", token)
	}
	stored(m{"openrouter": oauth("sk-or-FAKE", 9007199254740991)})
	for _, id := range []string{"openai", "openrouter"} {
		stored(m{id: oauth("sk-FAKE", far)})
		stored(m{id: oauth("", 1)})
		stored(m{id: oauth("x", 1<<52)})
		stored(m{id: oauth("x", 1<<52+1)})
	}
	// Those that can't be reused, with and without another that can.
	for _, id := range []string{"github-copilot", "openai-codex", "azure", "google-ai-ultra", "amazon-bedrock", "groq", "custom"} {
		stored(m{id: oauth("x", far)})
		stored(m{id: key("k")})
		stored(m{id: oauth("x", far), "xai": key("xai-FAKE")})
		stored(m{id: key("k")}, `{"defaultProvider":"`+id+`"}`, "GEMINI_API_KEY", "AIzaFAKE")
	}
	for _, e := range []any{nil, 5, "x", []any{}, m{}, m{"type": "other"}, m{"type": ""}, m{"type": nil}, m{"type": 5}, m{"TYPE": "api_key", "Key": "k"}, m{"type": "api_key"}, m{"type": "api_key", "key": nil}, m{"type": "api_key", "key": 5}, m{"type": "oauth"}, m{"type": "oauth", "access": 5}, m{"type": "a\n\"b\""}} {
		stored(m{"anthropic": e})
		stored(m{"mistral": e})
	}
	// Each variable pi reads a key from.
	for _, k := range []string{"AWS_BEARER_TOKEN_BEDROCK", "AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AZURE_OPENAI_API_KEY", "GOOGLE_CLOUD_API_KEY", "COPILOT_GITHUB_TOKEN", "CLOUDFLARE_API_KEY", "RADIUS_API_KEY", "OPENCODE_API_KEY", "ANT_LING_API_KEY",
		"OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "GROQ_API_KEY", "CEREBRAS_API_KEY", "MISTRAL_API_KEY", "DEEPSEEK_API_KEY", "FIREWORKS_API_KEY", "TOGETHER_API_KEY", "HF_TOKEN", "ZAI_API_KEY", "MOONSHOT_API_KEY",
		"KIMI_API_KEY", "MINIMAX_API_KEY", "NVIDIA_API_KEY", "AI_GATEWAY_API_KEY", "BASETEN_API_KEY", "META_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		set1(k, " FAKE-"+k+"\n")
		set1(k, "  ")
		hosts = append(hosts, host{env: map[string]string{k: "FAKE", "META_API_KEY": "FAKE-meta"}})
	}
	// Another folder, which may be the home folder itself.
	for _, dir := range []string{"/srv/pi", "/srv/pi/", "/home/me", "/", "no/such", "~/x", `D:\a\pi`} {
		at := strings.TrimSuffix(dir, "/")
		hosts = append(hosts, host{env: map[string]string{"PI_CODING_AGENT_DIR": dir}, files: map[string]string{at + "/auth.json": js(m{"xai": key("xai-there"), "groq": key("gsk_there")}), at + "/settings.json": `{"defaultProvider":"groq"}`, auth: js(m{"anthropic": oauth(token, far)})}})
	}
	for _, j := range junk {
		hosts = append(hosts, host{files: map[string]string{auth: j}}, host{files: map[string]string{auth: js(m{"openai": key("k")}), set: j}})
	}

	const ours, held = `{"anthropic":{"type":"api_key","key":"sk-ant-oat01-${AGENTYARD_PI_TOKEN}"}}`, `{"openai-codex":{"type":"oauth","access":"x","refresh":"y","expires":1}}`
	both := `{"openai-codex":{"refresh":"y","type":"oauth","access":"x","expires":1.50,"<&>":"\u00e9\u2028"},"anthropic":{"type":"oauth","access":"pane","refresh":"pane-r","expires":2,"n":12345678901234567890},"xai":{"type":"api_key","key":"${XAI_API_KEY}"},"groq":{"type":"api_key","key":"gsk_pane"}}`
	files := []string{ours, held, both, "{}", "null", "[]", "not JSON", `{"a":5}`, `{"a":null}`, `{"a":{}}`, `{"a":{"type":"api_key"}}`, `{"a":{"type":"api_key","key":5}}`, `{"a":{"type":5},"b":{"type":"api_key","key":"${XAI_API_KEY}"}}`,
		`{"openai":{"type":"api_key","key":"${OPENAI_API_KEY}"}}`, `{"openai":{"type":"api_key","key":"$OPENAI_API_KEY"}}`, `{"openai":{"type":"api_key","key":"x${OPENAI_API_KEY}"}}`, `{"openai":{"type":"api_key","key":"${MY_KEY}"}}`, `{"x":{"type":"oauth","key":"${XAI_API_KEY}"}}`,
		`{"x":{"type":"api_key","key":"a ${AGENTYARD_PI_TOKEN} b"}}`, `{"x":{"TYPE":"api_key","KEY":"${HF_TOKEN}"}}`, `{"openai":{"type":"api_key","key":"${OPENAI_API_KEY}"},"groq":{"type":"other"}}`}
	many := m{} // more than there are providers, and than a script may ask different questions
	for i := range 80 {
		many[fmt.Sprint("p", i)] = key(fmt.Sprint("k", i))
	}
	files = append(files, js(many))
	var states []map[string]string
	for _, f := range append(files, "", strings.Repeat(" ", 1<<20)+"{}", strings.Repeat(" ", 1<<20-len(held))+held) {
		states = append(states, map[string]string{"pi/auth.json": f})
	}
	stored(many)
	states = append(states, map[string]string{"pi/auth.json/": ""}, map[string]string{"pi/auth.json": "->nowhere"}, map[string]string{"pi/auth.json": "->real.json", "pi/real.json": held})
	for _, dir := range []string{"--workspace--", "--work-a--", "--work-a_b.c d--", "--C--Users-me-a--", "--home-agent--", "--é--", "----"} {
		states = append(states, map[string]string{"pi/sessions/" + dir + "/2026-12-21T10-00-00_x.jsonl": "{}\n"}, map[string]string{"pi/sessions/" + dir + "/": ""}, map[string]string{"pi/sessions/" + dir + "/x.json": ""}, map[string]string{"pi/sessions/" + dir + "/x.jsonl/": ""})
	}

	logins := []string{js(m{"anthropic": oauth(token, 1797595200000), "openai": key("sk-x")}), js(m{"anthropic": key("sk-ant-api03-x")}), " \n" + js(m{"anthropic": oauth(token, far)}) + "\n", js(m{"openai": oauth("x", 1)})}
	for _, h := range hosts {
		if f := h.files[auth]; f != "" {
			logins = append(logins, f)
		}
	}
	header := "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"
	return fixture{
		pages: []map[string]string{
			page("v1.13.0", asset("pi-linux-x64.tar.gz", "sha256:"+sum), asset("pi-darwin-arm64.tar.gz", "sha256:"+sum), asset("pi-windows-x64.zip", "sha256:"+sum), asset("other.zip", "sha256:"+sum)),
			page("v1.13.0", asset("pi-linux-x64.tar.gz", "sha256:zz")), page("v1.13.0", asset("pi-linux-x64.tar.gz", "md5:"+sum)), page("v1.13.0"),
			page("1.13.0", asset("pi-linux-x64.tar.gz", "sha256:"+sum)), page("v;rm -rf /", asset("pi-linux-x64.tar.gz", "sha256:"+sum)), {api: `{"tag_name":1}`}, {api: `{"tag_name":"v1.0.0","assets":{}}`},
		},
		names: []string{"anthropic/claude-sonnet-5-5", "openai/gpt-5.5", "google/gemini", "groq/llama", "openrouter/x/y", "someone/x", "/x", "xai/", "azure/x", "a\nb/c"},
		metas: []harness.LoginMeta{
			{AuthMethod: "anthropic"}, {AuthMethod: "anthropic", ExpiresAt: far}, {AuthMethod: "anthropic", Kind: harness.KindAPIKey}, {AuthMethod: "anthropic", Kind: harness.KindBearer}, {AuthMethod: "groq", Kind: harness.KindAPIKey}, {AuthMethod: "openai", Kind: harness.KindAPIKey},
			{AuthMethod: "cerebras", Kind: harness.KindAPIKey, Via: "other-mac"}, {AuthMethod: "huggingface", Kind: harness.KindBearer}, {AuthMethod: "xai"}, {AuthMethod: "xai", Kind: "odd"}, {AuthMethod: "azure", Kind: harness.KindAPIKey},
		},
		states: states,
		hosts:  hosts,
		logins: logins,
		payload: map[string][]any{
			"hook_event_name": {"session_start", "input", "agent_settled", ""}, "reason": {"startup", "resume", "fork", "new", "quit", "manual", "auto", ""}, "text": {"do it", "[a2a · from b · task t-1]\nhi ", ""}, "source": {"interactive", ""},
			"toolName": {"bash", "read", ""}, "isError": {true, false}, "nested": {true, false}, "kind": {"confirm", "select", ""}, "aborted": {true, false, false}, "outcome": {"completed", "aborted", "error", "error", ""}, "streaming": {"steer", ""},
			"error": {"", "401 invalid x-api-key", `402 {"type":"error","error":{"type":"billing_error","message":"No credit"}}`, `{"message":"gone"}`, `x {"message":"a","error":{"message":"b"}}`, `x {"message":"a","error":{"message":""}}`, `bad {json`, `x {}`, `x {"error":"text"}`, `x {"message":5}`, `x {"error":null,"message":"m"} `, `x {"message":"m"} y`, "{"},
		},
		hook: [2]string{"input", `{"hook_event_name":"input","text":"do it","source":"interactive","streaming":""}`},
		homes: map[string][]string{
			"settings.json": {`{"defaultModel":"mine","quietStartup":false,"n":12345678901234567890,"f":1.50,"z":null,"e":[],"o":{},"apiKey":"sk-made-up-0123456789abcdef"}`, `{"selfUpdateCommand":null}`},
			"mcp.json":      {`{"mcpServers":{"old":{"command":"x","env":{"T":"sk-made-up-0123456789abcdef"}}},"other":1}`, `{"mcpServers":[]}`},
			"AGENTS.md":     {"mine", header + "old", header, " " + header, strings.TrimSpace(header)},
			"auth.json":     files,
			// "null" is left out: on it Go panics.
			"auth.json.agentyard-login-backup": {`{"anthropic":{"type":"oauth","access":"before"}}`, `{"xai":{"type":"api_key","key":"before","a":{"z":1,"b":2}}}`, "[]", "not JSON"},
		},
	}
}

// renewing is a host whose login is another once the harness has renewed it.
type renewing struct {
	*hostenvtest.Fake
	after string // "-": the file is gone
}

func (h renewing) Shell(ctx context.Context, line string) ([]byte, error) {
	out, err := h.Fake.Shell(ctx, line)
	if h.after == "-" {
		clear(h.Files)
	} else {
		h.Put(".pi/agent/auth.json", h.after)
	}
	return out, err
}

// What the login is after it was renewed, which the score's hosts can't say:
// theirs stays the same.
func TestPiLoginRenewed(t *testing.T) {
	g, ok := harness.Get("pi")
	all := scripts.All()
	l := all[slices.IndexFunc(all, func(a *luaharness.Adapter) bool { return a.Name() == "pi" })]
	if _, isLua := g.(*luaharness.Adapter); !ok || isLua {
		t.Skip("the harnesses in Go aren't registered")
	}
	find := func(a harness.Adapter, after string) (string, string) {
		h := renewing{hostenvtest.New("linux", "/home/me"), after}
		h.Put(".pi/agent/auth.json", `{"anthropic":{"type":"oauth","access":"sk-ant-oat01-OLD","refresh":"r","expires":1}}`)
		l, err := a.Auth().Host.Find(context.Background(), h)
		return fmt.Sprintf("%q %+v %v", l.AccessToken, l.LoginMeta, err), fmt.Sprint(h.Asked)
	}
	for after, token := range map[string]string{
		`{"anthropic":{"type":"oauth","access":"sk-ant-oat01-NEW","refresh":"r","expires":4102444800000}}`: "NEW",
		`{"anthropic":{"access":"sk-ant-oat01-NEW"}}`:                                                      "NEW", `{"anthropic":{"expires":5}}`: "OLD", `{"anthropic":{"access":null}}`: "OLD", `{"anthropic":{"access":5,"expires":7}}`: "OLD",
		`{"anthropic":{"expires":7,"access":5}}`: "OLD", `{"anthropic":{"access":""}}`: "", `{"anthropic":{"access":"other"}}`: "", `{"anthropic":null}`: "OLD", `{"anthropic":5}`: "OLD", `{"openai":{}}`: "OLD", `{`: "OLD", "[]": "OLD", "null": "OLD", "-": "OLD",
	} {
		want, asked := find(g, after)
		got, also := find(l, after)
		if got != want || also != asked || !strings.HasPrefix(got, `"`+token+`"`) {
			t.Errorf("%s:\n%s, asked %s\nnot\n%s, asked %s", after, got, also, want, asked)
		}
	}
}
