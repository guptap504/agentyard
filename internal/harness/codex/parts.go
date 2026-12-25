package codex

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
)

// --- Auth ---

// Codex keeps its host login in ~/.codex/auth.json, in plain text, on
// every OS (cli_auth_credentials_store = "file", its default):
// {"auth_mode":"chatgpt","tokens":{id_token, access_token, refresh_token,
// account_id},"last_refresh"}. agentyard projects only the access token,
// into <home>/secrets/codex-access-token (0600), which a VM binds with
// --secret-file and --credential codex=…@chatgpt.com. The refresh token
// is never decoded into anything kept, stored, logged or written.
//
// Codex refreshes a login only while it runs (5 minutes before the access
// token's exp, or 8 days after last_refresh), and its refresh tokens are
// single-use, so agentyard never refreshes it: the user's own Codex does,
// and the daemon re-reads the file.

// LoginFile is Codex's own login file, under the user's home.
var LoginFile = filepath.Join(".codex", AuthFile)

// EnvLoginFile names a Codex auth.json to use instead of the user's (dev
// and tests).
const EnvLoginFile = "AGENTYARD_CODEX_LOGIN_FILE"

// Margin is how long before the access token's expiry the refresher looks
// for a newer one, and past which an unrefreshed token is stale.
const Margin = 2 * time.Hour

// Fresh is how much life a host token must have left to count as a fresh
// login for Codex's default auth (AuthMode).
const Fresh = time.Hour

func (Adapter) Auth() harness.Auth {
	return harness.Auth{
		KeyFile:   KeyFile,
		KeyHint:   "keychain:openai-key",
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		SwapHosts: []string{ChatGPTHost, APIHost},
		Pick:      AuthMode,
		Host: &harness.HostLogin{
			SignIn:     signIn,
			InAgent:    inAgent,
			Own:        ownLogin,
			Refused:    refused,
			RefreshFor: []string{harness.AuthReuse},
			Token:      TokenFile,
			File:       LoginFile,
			EnvFile:    EnvLoginFile,
			Parse:      ParseLogin,
			Find:       FindLogin,
			Margin:     Margin,
			Fresh:      Fresh,
			Text: harness.LoginText{
				Reusing:        "reusing the host Codex login",
				Renew:          "renewed only while Codex runs on the host",
				Stale:          "it expires soon and nothing has refreshed it: run codex on the host once, or set an api_key for always-on Codex agents",
				StaleIfExpired: true,
				NoReuse:        "%w; or set auth: { codex: { mode: login } } to sign in inside the agent, or an api_key",
				NoSource:       "%w: no Codex login source configured",
				FileHint:       " (sign in with codex on this machine once)",
				Login:          "login mode: nothing projected; sign in once in the agent's window (Codex shows its sign-in screen; choose the device code in a sandbox), and the login is kept in its state dir",
				Notice:         "the host Codex login expires at %s and nothing has refreshed it: run codex on the host once, or set an api_key for always-on Codex agents",
			},
			Detail: map[string]any{"harness": Name},
		},
	}
}

// jwtClaims decodes a JWT's payload into v, without checking it (the
// claims are only read, never trusted).
func jwtClaims(tok string, v any) error {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return fmt.Errorf("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return fmt.Errorf("not a JWT: %v", err)
	}
	defer clear(b)
	return json.Unmarshal(b, v)
}

// ParseLogin reads Codex's auth.json: only the access token, its expiry
// and the id_token's non-secret claims (email, plan, account and user)
// are kept; the struct has no refresh_token field. A login that is an
// API key (auth_mode apikey, OPENAI_API_KEY) is reused as a key; a
// personal access token, an agent identity or Bedrock keys aren't.
func ParseLogin(b []byte) (harness.Login, error) {
	var v struct {
		AuthMode string  `json:"auth_mode"`
		APIKey   *string `json:"OPENAI_API_KEY"`
		Tokens   *struct {
			IDToken     string `json:"id_token"`
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		// json's errors quote at most a character, never the input.
		return harness.Login{}, fmt.Errorf("the host Codex login isn't the expected JSON: %v", err)
	}
	defer func() {
		if v.APIKey != nil {
			*v.APIKey = ""
		}
	}()
	switch v.AuthMode {
	case "personalAccessToken", "agentIdentity", "bedrockApiKey", "bedrockAccessKeys", "headers":
		return harness.Login{}, fmt.Errorf("%w: the host Codex is signed in with %s, which agentyard can't swap in for an agent: set auth: { codex: { api_key: <ref> } } with an OpenAI API key, or mode: login", errNotReusable, v.AuthMode)
	}
	key := v.APIKey != nil && *v.APIKey != ""
	if v.AuthMode == "apikey" || (v.AuthMode == "" && key && (v.Tokens == nil || v.Tokens.AccessToken == "")) {
		if !key {
			return harness.Login{}, fmt.Errorf("%w: the host Codex's API key login has no key", harness.ErrNoLogin)
		}
		return harness.Login{AccessToken: strings.TrimSpace(*v.APIKey), LoginMeta: harness.LoginMeta{Kind: harness.KindAPIKey, TokenType: "Bearer"}}, nil
	}
	if v.Tokens == nil || v.Tokens.AccessToken == "" {
		return harness.Login{}, fmt.Errorf("%w: no ChatGPT access token in the host Codex login", harness.ErrNoLogin)
	}
	l := harness.Login{AccessToken: v.Tokens.AccessToken, LoginMeta: harness.LoginMeta{AccountID: v.Tokens.AccountID, TokenType: "Bearer"}}
	var at struct {
		Exp int64 `json:"exp"`
	}
	if jwtClaims(v.Tokens.AccessToken, &at) == nil && at.Exp > 0 {
		l.ExpiresAt = at.Exp * 1000
	}
	var id struct {
		Email string `json:"email"`
		Auth  struct {
			Plan    string `json:"chatgpt_plan_type"`
			Account string `json:"chatgpt_account_id"`
			User    string `json:"chatgpt_user_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if jwtClaims(v.Tokens.IDToken, &id) == nil {
		l.Email, l.SubscriptionType, l.UserID = id.Email, id.Auth.Plan, id.Auth.User
		if l.AccountID == "" {
			l.AccountID = id.Auth.Account
		}
	}
	return l, nil
}

// AuthMode is Codex's effective auth mode in a sandbox, with a note when
// it was picked by default. A default is sticky: a state dir holding a
// login made in the pane keeps login, and one holding agentyard's
// placeholder keeps reuse. Only a first start asks the host
// (in.HostLogin).
func AuthMode(in harness.AuthInput, stateDir string) (mode, note string) {
	if !in.Default {
		return in.Mode, ""
	}
	switch loginState(stateDir) {
	case loginSandbox:
		return harness.AuthLogin, "default: the agent's own Codex login (made in its window) is kept"
	case loginOurs:
		return harness.AuthReuse, "default: reusing the host's Codex login, as at the first start (run codex on the host to keep it fresh)"
	}
	if in.HostLogin != nil && in.HostLogin() {
		return harness.AuthReuse, "default: the host's Codex login is fresh, so it's reused"
	}
	return harness.AuthLogin, "default: no fresh host Codex login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { codex: { api_key: keychain:<service> } }"
}

type loginKind int

const (
	loginNone    loginKind = iota
	loginOurs              // agentyard's placeholder for reuse
	loginSandbox           // a login made in the sandbox (login)
)

// loginState looks at the agent's auth.json without keeping a token.
func loginState(stateDir string) loginKind {
	f := filepath.Join(ConfigDir(stateDir), AuthFile)
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return loginNone
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return loginNone
	}
	defer clear(b)
	switch {
	case len(bytes.TrimSpace(b)) == 0:
		return loginNone
	case isOurs(b):
		// An API key's placeholder says nothing about the default (the
		// key is no longer named).
		var v authJSON
		if json.Unmarshal(b, &v) == nil && v.AuthMode == "apikey" {
			return loginNone
		}
		return loginOurs
	}
	return loginSandbox
}

// --- Events ---

// Codex hooks (0.179), each a neutral event:
//
//	SessionStart       → SessionStart (its source: startup, resume, …)
//	UserPromptSubmit   → PromptSubmitted, its prompt (delivery confirmation)
//	PreToolUse         → ToolStart
//	PostToolUse        → ToolEnd (none fires for a failed or timed-out MCP call)
//	PermissionRequest  → PermissionAsked (an approval dialog is up)
//	PostModelRequest   → RequestFailed with its error, when it failed (one
//	                     per attempt; a turn Codex gives up on fires no
//	                     Stop, and its title goes idle)
//	Stop               → TurnEnd (idle)
//	Interrupt          → Interrupted (Esc; no Stop follows)
//	SessionEnd         → SessionEnd
//
// SessionStart fires at the first prompt, not at launch: until then the
// window title says the state.

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits: []string{"SessionStart"},
		Hooks: HookEvents, Translate: Translate, Reply: Reply,
		Command: HookCommand,
	}
}

type hookInput struct {
	Event     string `json:"hook_event_name"`
	SessionID string `json:"session_id"`
	Source    string `json:"source"`
	Reason    string `json:"reason"`
	Prompt    string `json:"prompt"`
	ToolName  string `json:"tool_name"`
	// PostModelRequest's: ThreadID differs from SessionID in a subagent.
	ThreadID string `json:"thread_id"`
	Status   string `json:"status"`
	Error    string `json:"error"`
}

// Refused is added to a failed request's error when OpenAI refused the login:
// Codex says only that it couldn't renew it, or in a sandbox that it can't
// reach auth.openai.com, which it never may.
const Refused = "OpenAI refused the host login this agent reuses, which agentyard never renews itself: use codex on the host (it renews its own sign-in), or codex login there, then restart the agent"

func loginRefused(e string) bool {
	return slices.ContainsFunc([]string{"auth.openai.com/oauth/token", "access token could not be refreshed"}, func(w string) bool { return strings.Contains(e, w) })
}

// userExits are SessionEnd reasons that mean the user quit.
var userExits = []string{"exit", "quit", "logout", "prompt_input_exit", "user_exit"}

// Translate turns one Codex hook (event from the command line, "" for the
// payload's hook_event_name) into neutral events. Its name and input stay
// Codex's own.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, SessionID: in.SessionID, Source: in.Source, Reason: in.Reason, Tool: in.ToolName}
	switch event {
	case "SessionStart":
		ev.Kind = harness.SessionStart
		if ev.Source == "" {
			ev.Source = "startup"
		}
	case "UserPromptSubmit":
		ev.Kind, ev.Prompt = harness.PromptSubmitted, in.Prompt
	case "PreToolUse":
		ev.Kind = harness.ToolStart
	case "PostToolUse":
		ev.Kind = harness.ToolEnd
	case "PermissionRequest":
		ev.Kind = harness.PermissionAsked
	case "PostModelRequest":
		ev.Subagent = in.ThreadID != "" && in.SessionID != "" && in.ThreadID != in.SessionID
		if in.Status == "failed" {
			ev.Kind, ev.Error = harness.RequestFailed, in.Error
			if ev.Error == "" {
				ev.Error = "a model request failed"
			}
			if loginRefused(ev.Error) {
				ev.Error = strings.TrimSuffix(ev.Error, ".") + ": " + Refused
			}
		}
	case "Stop":
		ev.Kind = harness.TurnEnd
	case "Interrupt":
		ev.Kind = harness.Interrupted
	case "SessionEnd":
		ev.Kind = harness.SessionEnd
		ev.UserExit = slices.Contains(userExits, in.Reason)
	}
	return event, raw, []harness.Event{ev}
}

// Reply is what a Codex hook prints: for SessionStart the broker's brief,
// and for UserPromptSubmit a changed one, as additionalContext (a
// developer message); otherwise nothing.
func Reply(event, brief, _ string) string {
	if brief = strings.TrimSpace(brief); brief == "" || (event != "SessionStart" && event != "UserPromptSubmit") {
		return ""
	}
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": brief}})
	if err != nil {
		return ""
	}
	return string(b)
}

// --- Status ---

// titleSep separates the title's items (config: tui.terminal_title is
// activity, thread name, project).
const titleSep = " | "

// actionRequired starts Codex's window title while an approval dialog is
// up.
const actionRequired = "[ ! ]"

// Title reads Codex's state from its window title (OSC 0): its terminal
// title items are activity, thread name and project. A braille spinner
// first is working (once there's a thread: at the start Codex spins while
// its MCP servers come up); "[ ! ] Action Required" is blocked on an
// approval; any other title is idle.
func Title(t string) (string, bool) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", false
	}
	if strings.HasPrefix(t, actionRequired) {
		return "blocked/permission", true
	}
	if r, _ := utf8.DecodeRuneInString(t); r >= 0x2800 && r <= 0x28ff {
		if !strings.Contains(t, titleSep) {
			// A spinner and the project alone: Codex starting its MCP
			// servers (no thread yet), or the first instant of a first
			// prompt, whose hooks say working anyway.
			return "", false
		}
		return "working", true
	}
	return "idle", true
}

func (Adapter) Status() harness.Status {
	return harness.Status{
		Title:         Title,
		ReadyByStatus: true,
		Process:       "codex",
		Text: harness.StatusText{
			WaitingFor:      "its window title",
			UpByStatus:      "the harness is up (by its window title: Codex fires SessionStart only with the first prompt)",
			FirstRun:        "codex is up but waiting for you: on this account it's usually its sign-in screen, or a review of a project's own hooks, answered once in its window",
			FirstRunHint:    "agentyard attach %s and finish it there; the agent is ready as soon as Codex shows its input box",
			ResumeHint:      "codex resume (a picker of this folder's sessions)",
			Asks:            "Codex asks when a command needs more than its own sandbox gives",
			NoLoginHint:     "sign in with codex on the host once (agentyard reuses that login), or set auth: { codex: { api_key: keychain:<service> } }",
			AuthBlocked:     "blocked: Codex is at its sign-in screen (no login in its state dir yet)",
			AuthBlockedHint: "agentyard open %s and sign in once with the device code (the login is kept in its state dir); for always-on agents set auth: { codex: { api_key: keychain:<service> } }",
		},
	}
}

// --- Context ---

// Instructions are the MCP server instructions for Codex, which has no
// background tasks of its own.
const Instructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.`

// sendTaskWait replaces the wait paragraph of a2a_send_task's
// description: Codex runs the call in the turn, with a timeout past the
// longest wait.
const sendTaskWait = "wait=true (the default): the call waits for the reply, up to its timeout, and returns it as its result. " +
	"Use it when your next step depends on the reply. If it times out, the reply still comes, typed into your conversation: " +
	"don't poll and don't send the task again."

// Tool adapts one tool description to Codex: no Claude Code background
// tasks.
func Tool(name, d string, schema []byte) (string, []byte) {
	if name == "a2a_send_task" {
		if a := strings.Index(d, "wait=true (the default)"); a >= 0 {
			if e := strings.Index(d[a:], "\n\n"); e >= 0 {
				d = d[:a] + sendTaskWait + d[a+e:]
			}
		}
		d = strings.ReplaceAll(d, "Ending a wait (Esc, stopping the background task, the timeout)", "Ending a wait (Esc, the timeout)")
	}
	d = strings.ReplaceAll(d, " Never Claude Code's background task id.", "")
	d = strings.ReplaceAll(d, ", or stopping Claude Code's background task for it,", "")
	if name == "a2a_get_task" {
		if a := strings.Index(d, "Claude Code's own background task ids"); a >= 0 {
			if e := strings.Index(d[a:], "With no task_id"); e >= 0 {
				d = d[:a] + d[a+e:]
			}
		}
	}
	return d, bytes.ReplaceAll(schema, []byte(" Never Claude Code's background task id."), nil)
}

// ToolUseMeta is the MCP _meta key Codex puts its tool call's id in.
const ToolUseMeta = "callId"

func (Adapter) Context() harness.Context {
	return harness.Context{
		Tools:           Tool,
		MCPInstructions: Instructions,
		ToolUseMeta:     ToolUseMeta,
		// Ctrl-C on an idle Codex quits it at the first press; Esc
		// interrupts its turn.
		NeverKeys:  []string{"\x03"},
		Interrupt:  "\x1b",
		ProjectMCP: ProjectMCP,
	}
}

// ProjectMCP is the project's own .codex/config.toml, whose mcp_servers
// Codex reads once the project is trusted (agentyard trusts the workdir).
var ProjectMCP = []harness.MCPFile{{Rel: ".codex/config.toml", Parse: parseProjectMCP}}

func parseProjectMCP(b []byte) ([]harness.MCPServer, error) {
	var f struct {
		Servers map[string]struct {
			Command string            `toml:"command"`
			Args    []string          `toml:"args"`
			Env     map[string]string `toml:"env"`
			URL     string            `toml:"url"`
		} `toml:"mcp_servers"`
	}
	if _, err := toml.Decode(string(b), &f); err != nil {
		return nil, err
	}
	var out []harness.MCPServer
	for name, s := range f.Servers {
		srv := harness.MCPServer{Name: name, URL: s.URL, Env: s.Env}
		if s.Command != "" {
			srv.Command, srv.URL = append([]string{s.Command}, s.Args...), ""
		}
		out = append(out, srv)
	}
	slices.SortFunc(out, func(a, b harness.MCPServer) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{LoginFile: filepath.ToSlash(LoginFile), ProjectSettings: ".codex/config.toml", SandboxLogin: true}
}
