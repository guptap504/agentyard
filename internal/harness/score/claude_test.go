package score

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

func init() { fixtures["claude"] = claudeInputs }

func claudeInputs() fixture {
	const releases = "https://downloads.claude.ai/claude-code-releases/"
	sum := strings.Repeat("ab", 32)
	const one, two = "f3c599ff-95e4-476e-9a66-1860aaf5b0d6", "0b5e2a8e-3f0a-4a8f-9f43-7b1c6b2d9a10"
	full := js(m{"claudeAiOauth": m{"accessToken": "sk-ant-oat01-FAKE-signin", "refreshToken": "sk-ant-ort01-FAKE-REFRESH", "expiresAt": 1797600000000, "refreshTokenExpiresAt": 1799600000000,
		"scopes": []string{"user:inference", "user:profile"}, "subscriptionType": "max", "rateLimitTier": "default_claude_max_20x", "subscriptionTypeSource": "s"}, "organizationUuid": one})
	odd := js(m{"claudeAiOauth": m{"accessToken": "t", "scopes": nil, "agentyard_kind": "api_key", "agentyard_fields": m{"a": 1, "b": []any{"c", nil}, "d": nil}, "agentyard_from": "x", "id_token_email": "me@example.com", "account_id": "1", "token_type": "B"}})
	suffix := func(dir string) string { h := sha256.Sum256([]byte(dir)); return "-" + hex.EncodeToString(h[:])[:8] }
	const key = "sk-ant-api03-FAKE-console"
	managed := map[string]string{"/Library/Application Support/ClaudeCode/managed-settings.json": "", "/etc/claude-code/managed-settings.json": "", `C:\Program Files\ClaudeCode\managed-settings.json`: ""}
	for k := range managed {
		managed[k] = `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-FAKE-managed","X":""}}`
	}
	alt := map[string]string{"CLAUDE_CONFIG_DIR": "/home/me/alt"}
	// A state dir, as an agent's own config and as the account's (its home is
	// the same folder).
	talk := func(folder, id string) map[string]string {
		return map[string]string{"claude/projects/" + folder + "/" + id + ".jsonl": "{}"}
	}
	return fixture{
		pages: []map[string]string{
			{releases + "latest": "2.1.400\n", releases + "2.1.400/manifest.json": js(m{"platforms": m{"linux-x64": m{"checksum": sum}, "darwin-arm64": m{"checksum": sum, "size": 1}, "other": m{"checksum": "x"}, "win32-x64": nil}})},
			{releases + "latest": "2.1.400", releases + "2.1.400/manifest.json": `{"platforms":{"linux-x64":{"checksum":"zz"}}}`},
			{releases + "latest": "2.1.400", releases + "2.1.400/manifest.json": `{"platforms":{}}`},
			{releases + "latest": "2.1.400", releases + "2.1.400/manifest.json": `{"platforms":[]}`},
			{releases + "latest": "2.1.400"}, {releases + "latest": "<html>"}, {releases + "latest": strings.Repeat("1.", 50) + "1", "*": "{}"},
			{releases + "latest": "2.1.400", releases + "2.1.400/manifest.json": `{"platforms":{"linux-x64":{"checksum":1}}}`},
		},
		names: []string{"sonnet", "claude-opus-5-5", "opus[1m]"},
		metas: []harness.LoginMeta{{Kind: harness.KindAPIKey, From: "x", Env: "ANTHROPIC_API_KEY"}, {SubscriptionType: "max", SubscriptionTypeSource: "y", Scopes: []string{}}},
		states: []map[string]string{
			talk("-workspace", two), talk("-work-a", two), talk("-work-a-b-c-d", two), {"claude/projects/-workspace/": ""}, {"claude/projects/x/" + two + ".jsonl": "->/etc/hosts"},
			talk("-work-a_b.c d", one), talk("C:\\Users\\me\\a", one),
		},
		logins: []string{full, odd, `{"claudeAiOauth":{}}`, `{"claudeAiOauth":null}`, `{"claudeAiOauth":{"accessToken":""}}`, `{"claudeAiOauth":{"accessToken":"a","expiresAt":"soon"}}`, `{"claudeAiOauth":{"accessToken":"a","expiresAt":1.5}}`, `{"ClaudeAIOAuth":{"ACCESSTOKEN":"a"}}`},
		paths: []map[string]string{
			{"token": " sk-ant-oat01-FAKE \n"}, {"token": "x", "token.expiresAt": " 1797600000000\n"}, {"token": "x", "token.expiresAt": "soon"}, {"token": "x", "token.expiresAt": "99999999999999999999"},
			{"token": "x", "claude-oauth-meta.json": `{"scopes":["a"],"subscriptionType":"max","expiresAt":5}`}, {"token": "x", "claude-oauth-meta.json": `{"scopes":"a"}`}, {"token": "x", "claude-oauth-meta.json": `{`}, {"token/": ""}, {"token": "", "claude-oauth-meta.json": "null"},
		},
		hosts: []host{
			{env: map[string]string{"USER": "me"}, secrets: map[string]string{"keychain:Claude Code-credentials/me": full}}, {secrets: map[string]string{"keychain:Claude Code-credentials/other": full}},
			{env: map[string]string{"USER": "me"}, secrets: map[string]string{"keychain:Claude Code/me": key}}, {env: map[string]string{"USER": "me"}, secrets: map[string]string{"keychain:Claude Code/me": " "}, files: map[string]string{".claude/.credentials.json": full}},
			{files: map[string]string{".claude/.credentials.json": full}}, {files: map[string]string{".claude.json": `{"primaryApiKey":"` + key + `","projects":{}}`, ".claude/.credentials.json": full}},
			{files: map[string]string{".claude/.config.json": `{"primaryApiKey":""}`, ".claude.json": `{"primaryApiKey":"` + key + `"}`}}, {files: map[string]string{".claude/.config.json": `{"primaryApiKey":"old"}`}},
			{env: map[string]string{"CLAUDE_CODE_FORCE_WINDOWS_CREDMAN": "1"}, secrets: map[string]string{"wincred:Claude Code-credentials/claude-code-user": full}}, {env: map[string]string{"CLAUDE_CODE_FORCE_WINDOWS_CREDMAN": "off"}, secrets: map[string]string{"wincred:Claude Code-credentials/claude-code-user": full}},
			{env: map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api03-FAKE-env"}}, {env: map[string]string{"ANTHROPIC_API_KEY": " x\n", "ANTHROPIC_AUTH_TOKEN": "FAKE-bearer"}},
			{env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-FAKE-long"}, files: map[string]string{".claude/settings.json": `{"apiKeyHelper":"my-key-helper --fake"}`}, helpers: map[string]string{"my-key-helper --fake": "sk-ant-api03-FAKE-helper"}},
			{files: map[string]string{".claude/settings.json": `{"apiKeyHelper":"empty"}`}, helpers: map[string]string{"empty": " "}}, {files: map[string]string{".claude/settings.json": `{"apiKeyHelper":"broken"}`}},
			{env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-FAKE-long"}},
			{env: map[string]string{"ANTHROPIC_API_KEY": "shell"}, files: map[string]string{".claude/settings.json": `{"env":{"ANTHROPIC_API_KEY":"settings"}}`}}, {env: map[string]string{"ANTHROPIC_API_KEY": "shell"}, files: map[string]string{".claude/settings.json": `{"env":{"ANTHROPIC_API_KEY":""}}`}},
			{env: map[string]string{"ANTHROPIC_API_KEY": "shell"}, files: managed}, {files: map[string]string{".claude/settings.json": `{"env":{"CLAUDE_CODE_USE_VERTEX":"1","N":1}}`}}, {files: map[string]string{".claude/settings.json": `{"env":{"CLAUDE_CODE_USE_VERTEX":" TRUE "}}`}},
			{env: map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1"}}, {env: map[string]string{"CLAUDE_CODE_USE_BEDROCK": "0", "CLAUDE_CODE_USE_FOUNDRY": "yes"}}, {env: map[string]string{"CLAUDE_CODE_USE_VERTEX": " No"}},
			{env: map[string]string{"ANTHROPIC_BASE_URL": "https://gw.example.com"}}, {env: map[string]string{"ANTHROPIC_BASE_URL": "https://api.anthropic.com/", "ANTHROPIC_API_KEY": "k"}}, {env: map[string]string{"ANTHROPIC_BASE_URL": "http://a b%zz"}},
			{env: map[string]string{"ANTHROPIC_PROFILE": "work"}}, {env: map[string]string{"ANTHROPIC_FEDERATION_RULE_ID": "r"}},
			{env: alt, files: map[string]string{"/home/me/alt/.credentials.json": full, "/home/me/alt/settings.json": `{"env":{"A":"b"}}`}}, {env: alt, files: map[string]string{"/home/me/alt/.claude.json": `{"primaryApiKey":"k"}`}},
			{env: alt, secrets: map[string]string{"keychain:Claude Code-credentials" + suffix("/home/me/alt") + "/me": full, "wincred:Claude Code-credentials" + suffix("/home/me/alt") + "/claude-code-user": full}}, {env: map[string]string{"CLAUDE_CONFIG_DIR": "/home/me"}, files: map[string]string{"/home/me/.credentials.json": full}},
		},
		payload: map[string][]any{
			"hook_event_name": {"SessionStart", "Stop"}, "agent_id": {"", "", "a1"}, "session_id": {one, "", "s"}, "source": {"startup", "resume", "clear", "compact"}, "reason": {"clear", "resume", "prompt_input_exit", "other", ""},
			"trigger": {"manual", "auto"}, "notification_type": {"permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input", "idle_prompt", "x"}, "background_tasks": {[]any{}, []any{m{"id": 1}, 2, nil}, nil},
			"session_crons": {[]any{}, []any{"x"}}, "prompt": {"do it\n", "é", ""}, "tool_name": {"Bash", ""}, "error": {"", "unknown", "rate_limit"}, "last_assistant_message": {"", "API Error: 402 x"},
		},
		events: []string{"PreInvocation", "PostInvocation", "FileChanged"},
		hook:   [2]string{"PreToolUse", `{"session_id":"` + one + `","transcript_path":"/state/claude/x.jsonl","cwd":"/workspace","permission_mode":"default","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"go test ./...","description":"Run tests"}}`},
		screens: []string{
			"Your most recent conversation is running in the background (session " + two + "). Use `claude\nagents` to find it", "Your most recent conv\nersation is running i\nn the background (ses\nsion 201e2a30-b5a1-43\n3f-869d-36512f05aad4)",
			"That session is running in the background (201e2a30). Run", "a task is running in the background (session --all)", "3 agents running in the background",
		},
		env: []map[string]string{{"CLAUDE_JOB_DIR": ""}, {"CLAUDE_JOB_DIR": "/nowhere/201e2a30"}, {"CLAUDE_JOB_DIR": "/"}},
		homes: map[string][]string{
			"settings.json":     {`{"theme":"x","env":{"A":"b","ANTHROPIC_AUTH_TOKEN":"old"},"permissions":{"deny":["x"]},"apiKeyHelper":"mine","n":1.0,"e":[],"o":{}}`, `{"apiKeyHelper":"echo sk-ant-api03-smph0123456789abcdef # agentyard: the host's key, swapped in on egress","env":3}`},
			".claude.json":      {`{"theme":"light","projects":{"/workspace":{"history":[1,{"a":12345678901234567890}],"hasTrustDialogAccepted":false},"/x":{}},"customApiKeyResponses":{"approved":["` + "OLDER_0123456789ABCDE" + `"],"rejected":[]},"oauthAccount":{"emailAddress":"me@example.com"},"primaryApiKey":"` + key + `"}`, `{"projects":[],"customApiKeyResponses":{"approved":"x"},"theme":null}`, `{"projects":{"/workspace":null},"customApiKeyResponses":null}`},
			"CLAUDE.md":         {"mine\n", "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\nold", "<!-- agentyard"},
			".credentials.json": {full},
		},
		mcp: []string{`{"mcpServers":{"a":{"type":"http","url":"https://a.example.com","headers":{"Authorization":"Bearer x"}}}}`},
	}
}
