package score

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/copilot"
)

func init() {
	fixtures["copilot"] = copilotInputs
	copilot.LookupClient = madeUpService
}

func copilotInputs() fixture {
	const api = "https://api.github.com/repos/github/copilot-cli/releases/latest"
	sum := strings.Repeat("ab", 32)
	page := func(tag string, assets ...m) map[string]string {
		return map[string]string{api: js(m{"tag_name": tag, "assets": assets})}
	}
	asset := func(name, digest string) m { return m{"name": name, "digest": digest, "size": 1} }
	every := func(digest string) []m {
		var out []m
		for _, n := range []string{"copilot-linux-x64.tar.gz", "copilot-linux-arm64.tar.gz", "copilot-darwin-arm64.tar.gz", "copilot-darwin-x64.tar.gz", "copilot-win32-x64.zip", "copilot-win32-arm64.zip", "other.zip"} {
			out = append(out, asset(n, digest))
		}
		return out
	}

	const gho, ghu, pat = "gho_FAKEoauthTOKEN0123456789", "ghu_FAKEgithubTOKEN0123", "github_pat_FAKE0123456789abcdef"
	const gh, octo = "https://github.com", "https://github.com:octo"
	user := func(host, login string) m { return m{"host": host, "login": login} }
	last := m{"lastLoggedInUser": user(gh, "octo"), "loggedInUsers": []m{user(gh, "octo")}}
	with := func(more ...m) string {
		out := maps.Clone(last)
		for _, x := range more {
			maps.Copy(out, x)
		}
		return js(out)
	}
	longName := strings.Repeat("octo-cat-", 4) + "abc" // 39, as long as GitHub lets one be
	header := "// User settings belong in settings.json.\n  // This file is Copilot's own.\n"

	logins := []string{
		gho, ghu + "\n", " " + pat + "\t", "ghp_classic0123456789abcdef", "ghs_0123456789abcdef", "gho_short", "gho_123456789", "gho_1234567890", "gho_has-a-dash0123", "github_pat_", "github_pat_123456789", "gho_é0123456789", "hello world", "gho_0123456789 gho_0123456789",
		"github_pat-0123456789", "GHO_0123456789abc", "xgho_0123456789abc",
		header + with(m{"authTokens": m{octo: m{"token": gho}, octo + ":github": m{"token": "gho_other0123456789"}}}), header + with(m{"copilotTokens": m{octo: pat}}), with(m{"authTokens": m{octo: gho}, "copilotTokens": m{octo: pat}}),
		with(m{"authTokens": m{octo: ""}, "copilotTokens": m{octo: m{"token": pat}}}), with(m{"authTokens": m{octo: nil}}), with(m{"authTokens": m{octo: 5}}), with(m{"authTokens": m{octo: m{"token": 5}}}), with(m{"authTokens": m{octo: []any{}}}), with(m{"authTokens": m{octo: m{}}}), with(m{"authTokens": m{octo: m{"Token": gho}}}),
		with(m{"authTokens": m{octo: "ghp_classic0123456789abcdef"}}), with(m{"authTokens": m{"https://github.com:else": gho}}), with(m{"authTokens": m{"https://ghe.example:me": gho}}), with(m{"authTokens": []any{}}), with(m{"authTokens": nil, "copilotTokens": nil}), with(m{"copilotTokens": "x"}),
		js(m{"authTokens": m{"https://github.com:any": m{"token": gho}}}), js(m{"lastLoggedInUser": user("https://ghe.example", "octo"), "authTokens": m{"https://ghe.example:octo": "gho_ghe0123456789", octo: gho}}), js(m{"lastLoggedInUser": nil, "authTokens": m{octo: gho}}), js(m{"lastLoggedInUser": user(gh, longName), "authTokens": m{gh + ":" + longName: gho}}),
		js(m{"LASTLOGGEDINUSER": user(gh, "octo"), "AuthTokens": m{octo: gho}}), `{"authTokens":`, "// only a comment", "/not json", header, "{}", `{"authTokens":{"` + octo + `":"` + gho + `"}} more`, `{"authTokens":{"` + octo + `":"` + gho + `","` + octo + `":"` + pat + `"}}`,
		"{\n// inside\n\"authTokens\":{\"" + octo + "\":\n  // here too\n\"" + gho + "\"}}", "{\"authTokens\": {} // after\n}",
	}

	store := func(v string, account string) map[string]string {
		return map[string]string{"keychain:copilot-cli/" + account: v, "wincred:copilot-cli/" + account: v, "secret-service:service=copilot-cli=account=" + account: v}
	}
	older := func(v string, account string) map[string]string {
		return map[string]string{"wincred:" + account + ".copilot-cli": v, "secret-service:service=copilot-cli=username=" + account: v}
	}
	conf := func(s string) map[string]string { return map[string]string{".copilot/config.json": s} }
	env := func(kv ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	askpass := func(v string) map[string]string {
		return map[string]string{"/opt/askpass": v, "'/opt/askpass'": v, `"/opt/askpass"`: v, "/opt/a b's": v, `'/opt/a b'\''s'`: v, `"/opt/a b's"`: v}
	}
	ghSays := func(v string) map[string]string { return map[string]string{"gh auth token --hostname github.com": v} }
	hosts := []host{
		{files: conf(header + with()), secrets: store(gho, octo)}, {files: conf(with()), secrets: older(gho, octo)}, {files: conf(with()), secrets: store(" ", octo)}, {files: conf(with()), secrets: store("ghp_classic0123456789abcdef", octo)}, {files: conf(with()), secrets: store("junk", octo)},
		{secrets: store(gho, octo)}, {secrets: store("junk", octo), helpers: ghSays(gho)}, {files: conf(with()), helpers: ghSays(gho)}, {helpers: ghSays(" " + pat + " ")}, {helpers: ghSays(" ")}, {helpers: ghSays("ghp_classic0123456789abcdef")}, {files: conf(with())},
		{files: conf(with(m{"authTokens": m{octo: m{"token": gho}}}))}, {files: conf(with(m{"copilotTokens": m{octo: pat}}))}, {files: conf(with(m{"authTokens": m{octo: gho}})), secrets: store(pat, octo)}, {files: conf(with(m{"authTokens": m{octo: "short"}})), helpers: ghSays(gho)},
		{files: conf(js(m{"loggedInUsers": []m{user(gh, "second"), user(gh, "octo")}})), secrets: store(gho, gh+":second")}, {files: conf(js(m{"loggedInUsers": []m{}}))}, {files: conf(js(m{"loggedInUsers": []m{user("", "octo")}})), secrets: store(gho, octo)}, {files: conf(js(m{"lastLoggedInUser": m{}, "loggedInUsers": []m{user(gh, "octo")}})), secrets: store(gho, octo)},
		{files: conf(js(m{"lastLoggedInUser": user(gh, longName)})), secrets: store(gho, gh+":"+longName)}, {files: conf(js(m{"lastLoggedInUser": user(gh, longName)}))},
		{files: conf(js(m{"lastLoggedInUser": user("https://acme.ghe.com", "octo")})), secrets: store(gho, octo)}, {files: conf(js(m{"lastLoggedInUser": user("https://api.github.com/x", "octo")})), secrets: store(gho, octo)}, {files: conf(js(m{"lastLoggedInUser": user("github.com", "octo")})), secrets: store(gho, octo)}, {files: conf(js(m{"lastLoggedInUser": user("a b%zz", "octo")}))},
		{files: conf(js(m{"lastLoggedInUser": m{"host": 5, "login": "octo"}}))}, {files: conf(js(m{"lastLoggedInUser": "octo"}))}, {files: conf(js(m{"loggedInUsers": []any{"octo"}})), helpers: ghSays(gho)}, {files: conf("{"), helpers: ghSays(gho)}, {files: conf(""), helpers: ghSays(gho)}, {files: conf("null"), helpers: ghSays(gho)}, {files: conf("[]")},
		{env: env("COPILOT_GITHUB_TOKEN", gho, "GH_TOKEN", pat, "GITHUB_TOKEN", ghu)}, {env: env("GH_TOKEN", pat, "GITHUB_TOKEN", ghu)}, {env: env("GITHUB_TOKEN", " "+ghu+"\n")}, {env: env("COPILOT_GITHUB_TOKEN", " ", "GH_TOKEN", "ghp_FAKEclassicTOKEN012345")}, {env: env("GH_TOKEN", "junk"), helpers: ghSays(gho)},
		{env: env("GITHUB_ASKPASS", "/opt/askpass"), helpers: askpass(pat)}, {env: env("GITHUB_ASKPASS", "/opt/a b's"), helpers: askpass(pat)}, {env: env("GITHUB_ASKPASS", "/opt/askpass"), helpers: askpass(" ")}, {env: env("GITHUB_ASKPASS", "/opt/askpass"), helpers: askpass("junk")}, {env: env("GITHUB_ASKPASS", "/opt/none"), helpers: ghSays(gho)}, {env: env("GITHUB_ASKPASS", " ")},
		{env: env("COPILOT_GH_HOST", "https://acme.ghe.com", "GH_TOKEN", pat)}, {env: env("GH_HOST", "acme.ghe.com", "GH_TOKEN", pat)}, {env: env("GH_HOST", "github.com", "GH_TOKEN", pat)}, {env: env("COPILOT_GH_HOST", "https://api.github.com:443/x", "GH_TOKEN", pat)}, {env: env("GH_HOST", "GitHub.com", "GH_TOKEN", pat)}, {env: env("GH_HOST", "a b%zz")}, {env: env("GH_HOST", "https://")}, {env: env("GH_HOST", "u:p@github.com", "GH_TOKEN", pat)}, {env: env("GH_HOST", "[::1]:80")},
		{env: env("COPILOT_PROVIDER_BASE_URL", "https://llm.example.test", "GH_TOKEN", pat)},
		{env: env("COPILOT_HOME", "/home/me/alt"), files: map[string]string{"/home/me/alt/config.json": with(m{"authTokens": m{octo: m{"token": pat}}})}}, {env: env("COPILOT_HOME", "/home/me/alt"), files: conf(with(m{"authTokens": m{octo: gho}})), helpers: ghSays(pat)}, {env: env("COPILOT_HOME", "alt/../x/"), files: map[string]string{"x/config.json": with(m{"authTokens": m{octo: gho}})}},
	}

	const set, cf, hk, mc, in = "settings.json", "config.json", "hooks/agentyard.json", "mcp-config.json", "copilot-instructions.md"
	own := func(s string) map[string]string { return map[string]string{"copilot/config.json": s} }
	return fixture{
		pages: []map[string]string{
			page("v1.0.131", every("sha256:"+sum)...), page("v1.0.131", asset("copilot-linux-x64.tar.gz", "sha256:"+sum)), page("v1.0.131", append(every("sha256:" + sum)[1:], asset("copilot-linux-x64.tar.gz", "sha256:zz"))...), page("v1.0.131", append(every("sha256:" + sum)[1:], asset("copilot-linux-x64.tar.gz", "md5:"+sum))...), page("v1.0.131"),
			page("1.0.131", every("sha256:"+sum)...), page("v;rm -rf /", every("sha256:"+sum)...), {api: `{"tag_name":1}`}, {api: `{"tag_name":"v1.0.0","assets":{}}`}, {api: js(m{"tag_name": "v1.0.131", "prerelease": true, "assets": every("sha256:" + sum)})},
		},
		names: []string{"claude-sonnet-4.6", "gpt-5", "auto"},
		metas: []harness.LoginMeta{
			{TokenType: "Bearer", API: "https://api.business.githubcopilot.com", SubscriptionType: "business"}, {TokenType: "Bearer", API: "https://api.enterprise.githubcopilot.com/", SubscriptionType: "enterprise"}, {TokenType: "Bearer", API: "https://evil.example.com"}, {TokenType: "Bearer", API: "HTTPS://api.githubcopilot.com"}, {TokenType: "Bearer", API: "http://api.githubcopilot.com"}, {TokenType: "Bearer", API: "https://api.githubcopilot.com?"},
		},
		states: []map[string]string{
			own(header + `{"loggedInUsers":[{"login":"me"}]}`), own(`{"authTokens":{"a":"b"}}`), own(`{"authTokens":{},"loggedInUsers":[]}`), own(`{"authTokens":[1],"loggedInUsers":{}}`), own(`{"authTokens":null,"loggedInUsers":[null]}`), own(`{"authTokens":{"a":null}}`), own("{"), own(""), own("null"), own(`{"LoggedInUsers":[1]}`), own(`{"loggedInUsers":[1]} x`),
			own(`{"loggedInUsers":[{"login":"me"}],"x":"` + strings.Repeat("y", 1<<20) + `"}`), {"copilot/config.json/": ""}, {"copilot/config.json": "->real.json", "copilot/real.json": `{"loggedInUsers":[1]}`}, {"copilot/config.json": "->nowhere"},
			{"copilot/session-state/abc/events.jsonl": "{}\n"}, {"copilot/session-state/abc/events.jsonl/": ""}, {"copilot/session-state/abc/": ""}, {"copilot/session-state/events.jsonl": "x"}, {"copilot/session-state": "x"}, {"copilot/session-state/a/events.jsonl": "->nowhere"},
		},
		hosts:  hosts,
		logins: logins,
		payload: map[string][]any{
			"sessionId": {"s1", ""}, "source": {"new", "resume", "startup", ""}, "prompt": {"do it", "[a2a · from x · task t-1] do it\n", ""}, "toolName": {"bash", "a2a_send_task", ""}, "agentId": {"", "", "a1"}, "reason": {"user_exit", "complete", ""}, "trigger": {"manual", "auto"},
			"notification_type": {"permission_prompt", "idle_prompt", "elicitation_dialog", "a_question", "asked", "x", ""}, "stopReason": {"end_turn", "cancelled", "ABORTED", "user_interrupt", "an Error", ""}, "hook_event_name": {"SessionStart", "agentStop", "sessionEnd", ""},
			"error": {"", "boom", nil, 5, []any{1}, true, m{"message": "boom"}, m{"message": ""}, m{"message": nil}, m{"message": m{"message": "deep"}}, m{"message": 5, "code": 1}, m{"code": 1}, m{"MESSAGE": "x"}, m{"message": js(m{"code": nil, "message": "You have no quota", "type": "server_error"})},
				js(m{"message": js(m{"message": "twice"})}), "{not json", "{}", js(m{"message": []any{1, m{"a": 1.50}}}), " {\"message\":\"x\"}", m{"message": "<é & \u2028>"}},
		},
		events: []string{"permissionRequest", "SessionStart"},
		hook:   [2]string{"preToolUse", `{"sessionId":"0b5e2a8e-3f0a-4a8f-9f43-7b1c6b2d9a10","timestamp":1766000000000,"cwd":"/workspace","toolName":"bash","toolArgs":{"command":"go test ./...","description":"Run tests"}}`},
		homes: map[string][]string{
			set: {`{"theme":"dark","model":"old","copilotUrl":"https://x","ide":{"autoConnect":true,"openDiffOnEdit":false},"n":12345678901234567890,"f":1.50,"z":null,"e":[],"o":{}}`, header + `{"ide":null,"memory":true}`, `{"ide":[1]}`, `{"ide":{}} trailing`},
			cf:  {header + `{"trustedFolders":["/peers/x"],"firstLaunchAt":"2026-12-01","loggedInUsers":[{"login":"me"}],"authTokens":{"` + octo + `":{"token":"` + gho + `"}}}`, `{"trustedFolders":["/workspace",5,null]}`, `{"trustedFolders":{}}`, `{"trustedFolders":null,"a":"<&>"}`, `{"trustedFolders":[]}`, `{"copilotTokens":{"` + octo + `":"` + pat + `"}} {"b":2}`},
			hk:  {"old"},
			mc:  {`{"mcpServers":{"added":{"command":"x","env":{"KEY":"sk-made-up-0123456789abcdef"}}},"other":1}`, header + `{"mcpServers":null}`},
			in:  {"mine", copilot.InstructionsHeader + "old", copilot.InstructionsHeader, "<!-- agentyard"},
		},
		urls: []string{
			"https://api.business.githubcopilot.com", "https://api.enterprise.githubcopilot.com/", "https://api.githubcopilot.com", "https://api.individual.githubcopilot.com//", "HTTPS://api.githubcopilot.com", "https://API.githubcopilot.com", "https://api.githubcopilot.com:443", "https://u@api.githubcopilot.com", "https://api.githubcopilot.com/v1",
			"https://api.githubcopilot.com?", "https://api.githubcopilot.com/?", "https://api.githubcopilot.com?a", "https://api.githubcopilot.com#", "https://api.githubcopilot.com/#a", "https://api.githubcopilot.com?#", "http://api.githubcopilot.com", "https://api.githubcopilot.com.evil.example", " https://api.githubcopilot.com", "https://api.githubcopilot.com\n", "https://api.githubcopilot.com/\n", "https://api%2egithubcopilot.com",
		},
		mcp: []string{`{"mcpServers":{"a":{"type":"http","url":"https://a.example.com","headers":{"Authorization":"Bearer x"}},"b":{"type":"local","command":"npx","args":["-y","x"],"env":{"A":"1"},"tools":["*"]}}}`},
		more: map[string]func(inputs) []one{
			"Auth.Answers[].Serve": copilotServes, "Auth.GuestAnswers[].Serve": copilotServes, "Auth.Host.Lookup": copilotLookups,
		},
	}
}

func copilotServes(inputs) []one {
	head := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Add(kv[i], kv[i+1])
		}
		return h
	}
	ok := map[string]reply{"*": {status: 200, body: `{"copilot_plan":"individual"}`, headers: head("Content-Type", "application/json", "X-Github-Request-Id", "abc")}}
	get := request{method: "GET", path: "/copilot_internal/user", headers: head("Authorization", "Bearer gho_placeholder", "Accept", "application/json")}
	change := func(f func(*request)) request { q := get; q.headers = get.headers.Clone(); f(&q); return q }
	var out []one
	for _, q := range []request{
		get, change(func(q *request) { q.query = "x=1&y=a%20b&z" }), change(func(q *request) { q.query = "?" }), change(func(q *request) { q.query = "a\x7fb" }), change(func(q *request) { q.query = "a b\n" }), change(func(q *request) { q.query = "%zz" }),
		change(func(q *request) { q.path = "/copilot/a%2Fb/%E2%9C%93" }), change(func(q *request) { q.path = "/copilot/a b" }), change(func(q *request) { q.path = "/copilot/%zz" }), change(func(q *request) { q.path = "/copilot/../repos" }), change(func(q *request) { q.path = "//evil.example.com/x" }), change(func(q *request) { q.path = "" }),
		change(func(q *request) { q.method, q.body = "POST", `{"a":1}` }), change(func(q *request) { q.method, q.body = "PUT", strings.Repeat("x", 100<<10) }), change(func(q *request) { q.method = "DELETE" }), change(func(q *request) { q.method = "HEAD" }), change(func(q *request) { q.method = "get" }), change(func(q *request) { q.method = "" }), change(func(q *request) { q.method = "G ET" }), change(func(q *request) { q.body = "a body" }),
		change(func(q *request) { q.headers = nil }), change(func(q *request) { q.headers = head("Authorization", "token gho_placeholder") }), change(func(q *request) { q.headers = head("Authorization", "TOKEN x") }), change(func(q *request) { q.headers = head("Authorization", "token") }), change(func(q *request) { q.headers = head("Authorization", "Basic eA==") }), change(func(q *request) { q.headers = head("Authorization", "") }), change(func(q *request) { q.headers = head("Authorization", "token a", "Authorization", "Bearer b") }), change(func(q *request) { q.headers = head("Authorization", "\xff x") }),
		change(func(q *request) {
			q.headers = head("Connection", "keep-alive, X-Mine", "X-Mine", "1", "Proxy-Authorization", "Basic x", "Te", "trailers", "Upgrade", "h2c", "Keep-Alive", "5", "Trailer", "X", "Transfer-Encoding", "chunked", "Proxy-Connection", "keep-alive", "Host", "x", "Cookie", "a=b", "X-Two", "1", "X-Two", "2", "User-Agent", "copilot/1")
		}),
	} {
		out = append(out, served(fmt.Sprintf("%.200q", fmt.Sprint(q)), q, ok, ""))
	}
	for _, r := range []reply{
		{status: 404, body: `{"message":"Not Found"}`}, {status: 500}, {status: 204}, {status: 304, headers: head("Etag", "x")}, {status: 401, body: "no", headers: head("Www-Authenticate", "Bearer")}, {err: "no network"}, {status: 200, body: strings.Repeat("data: x\n\n", 20<<10), headers: head("Content-Type", "text/event-stream")},
		{status: 200, body: "x", headers: head("Connection", "close", "Transfer-Encoding", "chunked", "Keep-Alive", "1", "Set-Cookie", "a=b", "Set-Cookie", "c=d", "Upgrade", "x", "Proxy-Authenticate", "x", "Trailer", "x")}, {status: 302, body: "moved"}, {status: 302, body: "moved", headers: head("Location", "://%zz")},
	} {
		out = append(out, served(fmt.Sprintf("answers %.100q", fmt.Sprint(r)), get, map[string]reply{"*": r}, ""))
	}
	// Redirects.
	const there = "https://api.github.com/copilot_internal/user"
	post := change(func(q *request) { q.method, q.body = "POST", "hi" })
	for _, to := range []string{"/copilot_internal/v2/user?a=b", "https://github.com/login", "https://api.github.com/other"} {
		for _, status := range []int{301, 303, 307} {
			for _, q := range []request{get, post} {
				out = append(out, served(fmt.Sprintf("%s: %d to %s", q.method, status, to), q, map[string]reply{there: {status: status, body: "moved", headers: head("Location", to)}, "*": {status: 200, body: "there"}}, ""))
			}
		}
	}
	out = append(out, served("a redirect without an end", get, map[string]reply{"*": {status: 302, headers: head("Location", there)}}, ""))
	for _, to := range []string{"https://elsewhere.example.com/x", "http://api.github.com/x"} {
		out = append(out, served("a redirect to "+to, get, map[string]reply{there: {status: 302, body: "moved", headers: head("Location", to)}, "*": {status: 200, body: "there"}},
			"a redirect to a host the script doesn't name is the answer, where Go follows it without the login"))
	}
	return slices.Clip(out)
}

func copilotLookups(in inputs) []one {
	page := func(status int, body string) map[string]reply {
		return map[string]reply{"*": {status: status, body: body}}
	}
	full := js(m{"login": "me", "copilot_plan": "individual", "endpoints": m{"api": "https://api.individual.githubcopilot.com", "proxy": "x"}, "token": "gho_REALmadeup0123456789abcdef"})
	bodies := slices.Concat(junk, odd, []string{
		full, full + "\n{", full + full, js(m{"copilot_plan": "business", "endpoints": m{"api": "https://api.business.githubcopilot.com/"}}), js(m{"copilot_plan": "x", "endpoints": m{"api": "https://api.business.githubcopilot.com//"}}), js(m{"endpoints": m{"api": "https://evil.example.com"}}), js(m{"endpoints": m{"api": "http://api.githubcopilot.com"}}),
		js(m{"copilot_plan": 5}), js(m{"endpoints": []any{}}), js(m{"endpoints": nil, "copilot_plan": nil}), js(m{"endpoints": m{"api": 5}, "copilot_plan": "p"}), js(m{"Copilot_Plan": "p", "ENDPOINTS": m{"API": "https://api.githubcopilot.com"}}), js(m{"copilot_plan": long}), js(m{"copilot_plan": "a\nb é"}), `{"copilot_plan":"p","endpoints":{"api":"` + strings.Repeat("x", 1<<20) + `"}}`, `{"copilot_plan":"p"}` + strings.Repeat(" ", 2<<20),
	})
	var out []one
	for _, b := range bodies {
		out = append(out, lookedUp(name(b), page(200, b)))
	}
	for range in.n / 4 {
		b := in.broken(full)
		out = append(out, lookedUp(name(b), page(200, b)))
	}
	for _, s := range []int{201, 204, 400, 401, 403, 404, 429, 500, 503} {
		out = append(out, lookedUp(fmt.Sprint(s), page(s, full)))
	}
	return append(out, lookedUp("no network", map[string]reply{"*": {err: "no network"}}),
		lookedUp("a redirect", map[string]reply{"https://api.github.com/copilot_internal/user": {status: 302, headers: http.Header{"Location": {"/other"}}}, "*": {status: 200, body: full}}))
}
