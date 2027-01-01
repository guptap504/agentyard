package score

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

var fixtures = map[string]func() fixture{"agy": agyInputs}

// database makes one from its statements.
func database(t *testing.T, path, statements string) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range strings.Split(statements, ";\n") {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func js(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

type m = map[string]any

const sum512 = "3b9749fb83e1b10b22aa168449467d417b216a1dac595d574453f86c7f8022c46004381f9d5bf8898b44dd5bbc6cbacc9abc3c4b338dbcafb02f4962f36bb1f8"

func agyInputs() fixture {
	const manifests = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"
	const bucket = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"
	files := map[string]string{"linux/amd64": "linux-x64/cli_linux_x64.tar.gz", "linux/arm64": "linux-arm/cli_linux_arm64.tar.gz", "darwin/arm64": "darwin-arm/cli_mac_arm64.tar.gz", "darwin/amd64": "darwin-x64/cli_mac_x64.tar.gz"}
	page := func(platform, version, build, url, sum string) map[string]string {
		if url == "" {
			url = bucket + version + "-" + build + "/" + files[platform]
		}
		return map[string]string{manifests + strings.ReplaceAll(platform, "/", "_") + ".json": js(m{"version": version, "url": url, "sha512": sum})}
	}
	both := func(a, b map[string]string) map[string]string {
		out := map[string]string{}
		for _, x := range []map[string]string{a, b} {
			for k, v := range x {
				out[k] = v
			}
		}
		return out
	}
	here, box := runtime.GOOS+"/"+runtime.GOARCH, "linux/"+runtime.GOARCH
	record := js(m{"token": m{"access_token": "ya29.FAKE-access", "token_type": "Bearer", "refresh_token": "1//FAKE-REFRESH", "expiry": "2026-12-22T12:00:00.123Z"}, "auth_method": "consumer", "id_token_email": "me@example.com"})
	coded := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(record))
	tok := ".gemini/antigravity-cli/antigravity-oauth-token"
	items := func(account, v string) map[string]string {
		mac := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(v))
		return map[string]string{"keychain:gemini/" + account: mac, "wincred:gemini:" + account: v, "secret-service:service=gemini=username=" + account: v}
	}
	const ours, theirs = `{"token":{"access_token":"SMOL_PLACEHOLDER_OLD"}}`, `{"token":{"access_token":"ya29.vm","refresh_token":"1//vm"},"auth_method":"consumer"}`
	const set, ob, hk, mc, t = "antigravity-cli/settings.json", "antigravity-cli/cache/onboarding.json", "config/hooks.json", "config/mcp_config.json", "antigravity-cli/antigravity-oauth-token"
	return fixture{
		pages: []map[string]string{
			both(page(here, "1.7.0", "123", "", sum512), page(box, "1.7.0", "123", "", sum512)),
			both(page(here, "1.7.0", "123", "", sum512), page(box, "1.7.1", "124", "", sum512)),
			both(page(here, "1.7.0", "123", "", "zz"), page(box, "1.7.0", "123", "", sum512)),
			both(page(here, "1.7.0", "123", "https://evil.example.com/x", sum512), page(box, "1.7.0", "123", "", sum512)),
			both(page(here, "x;y", "123", "", sum512), page(box, "x;y", "123", "", sum512)),
			page(here, "1.7.0", "123", "", sum512),
			{"*": `{"version":1}`}, {"*": `{"VERSION":"1.7.0","Url":"` + bucket + `"}`},
		},
		models: []string{"gemini-4-neon-high\tGemini Neon (High)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\nbare-id\n\nFetching available models...\n", "a\tb\tc\r\n\tx\n  y  \t  z  ", "Sign in first\n"},
		names:  []string{"gemini-3.6-flash-low"},
		states: []map[string]string{
			{"gemini/" + t: ours}, {"gemini/" + t: `{"token":{"access_token":"ya29.smph0123"}}`}, {"gemini/" + t: theirs}, {"gemini/" + t: " \n"}, {"gemini/" + t + "/": ""},
			{"gemini/" + t: "->/etc/hosts"}, {"gemini/" + t: strings.Repeat("x", 1<<20+1)}, {"gemini/antigravity-cli/brain/abc/": ""}, {"gemini/antigravity-cli/brain/abc/x": "1", "gemini/" + t: theirs}, {"gemini/antigravity-cli/brain/": ""},
		},
		logins: []string{record, coded, "  " + coded + "\n", "go-keyring-base64:%%%", "go-keyring-base64:", `{"token":{}}`, `{"token":null}`, `{"token":{"access_token":"a"}}`, `{"token":{"access_token":"a","expiry":"soon"}}`, `{"token":{"access_token":"a","expiry":"0001-01-01T00:00:00Z"}}`, `{"token":{"access_token":" "},"auth_method":"gcp"}`, `{"Token":{"ACCESS_TOKEN":"a"}}`},
		hosts: []host{
			{secrets: items("antigravity", record)}, {secrets: items("antigravity-unified", record)}, {files: map[string]string{tok: record}}, {files: map[string]string{tok + "-unified": record}},
			{secrets: items("antigravity", ""), files: map[string]string{tok: record}},
			{env: map[string]string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "1"}, files: map[string]string{tok: record}, secrets: items("antigravity", strings.Replace(record, "FAKE-access", "other", 1))},
			{env: map[string]string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "false"}, files: map[string]string{tok: record}},
			{env: map[string]string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "1"}},
			{env: map[string]string{"GEMINI_API_KEY": "AIzaFAKEkey"}, files: map[string]string{tok: record}},
			{env: map[string]string{"GEMINI_API_KEY": " AIzaFAKEkey\n"}, files: map[string]string{".gemini/antigravity-cli/settings.json": `{"modelProvider":"gemini"}`}},
			{env: map[string]string{"GEMINI_API_KEY": "  "}, files: map[string]string{".gemini/antigravity-cli/settings.json": `{"modelProvider":"gemini"}`}},
			{files: map[string]string{".gemini/antigravity-cli/settings.json": `{"modelProvider":"gemini"}`}},
			{files: map[string]string{".gemini/antigravity-cli/settings.json": `{"modelProvider":"vertex"}`}},
			{env: map[string]string{"AGY_ADC_AUTH": "true"}}, {env: map[string]string{"AGY_ADC_AUTH": "0", "AGY_LLM_GATEWAY_URL": "https://gw.example.com"}}, {env: map[string]string{"AGY_ADC_AUTH": "false"}},
			{files: map[string]string{".gemini/oauth_creds.json": `{"access_token":"ya29.GEMINI-CLI"}`}, secrets: map[string]string{"keychain:gemini-cli-oauth/main-account": record}},
		},
		payload: map[string][]any{
			"hookEventName": {"SessionStart", "Stop", "PreInvocation"}, "conversationId": {"c1", "c2", ""}, "rootConversationId": {"c1", "c1", ""}, "lastUserInput": {"do it", "[a2a · from b · task t-1] hi\n", ""},
			"invocationNum": {0, 0, 1, 7}, "toolCall": {m{"id": "1", "name": "run_command"}, m{"name": "x"}, nil}, "error": {"", "it broke"}, "terminationReason": {"ERROR", "USER_CANCELED", "DONE", ""}, "fullyIdle": {true, false},
		},
		hook: [2]string{"PreInvocation", `{"conversationId":"c1","rootConversationId":"c1","lastUserInput":"do it","invocationNum":0}`},
		homes: map[string][]string{
			set: {`{"trustedWorkspaces":["/peers/x"],"permissions":{"allow":["mcp(agentyard/*)"],"deny":["x"]},"colorScheme":"dark","modelProvider":"vertex","n":12345678901234567890,"f":1.50,"z":null,"e":[],"o":{}}`, `{"trustedWorkspaces":["/workspace"],"permissions":[]}`, `{"trustedWorkspaces":{},"permissions":null}`, `{"trustedWorkspaces":[1,null,{"a":[]}]}`},
			ob:  {`{"x":1}`},
			hk:  {`{"mine":{"Stop":[{"type":"command","command":"say done"}]},"agentyard":{"Stop":[]}}`},
			mc:  {`{"mcpServers":{"added-in-vm":{"command":"x"}},"other":1,"apiKey":"sk-made-up-0123456789abcdef"}`},
			t:   {ours, theirs, `{"token":{"access_token":"ya29.smph0123"}}`},
		},
	}
}
