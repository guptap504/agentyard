package agy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// --- Auth ---

// agy's host login (P9 addendum): the macOS Keychain item service
// "gemini", account "antigravity", whose value is "go-keyring-base64:" +
// base64 of {"token":{access_token, token_type, refresh_token, expiry,
// expires_in}, auth_method, id_token_email}. The access token lives an
// hour, and only a running host agy refreshes it (about 5 minutes before
// it expires).
//
// agentyard projects only the access token, into <home>/secrets/
// agy-access-token (0600), which VMs bind with --secret-file and
// --credential agy=…@daily-cloudcode-pa.googleapis.com,aicode.googleapis.com.
// The refresh token is never decoded into anything kept, stored, logged or
// written. The VM's own token file holds the placeholder (render.go).
const (
	KeychainService = "gemini"
	KeychainAccount = "antigravity"
	keyringPrefix   = "go-keyring-base64:"
)

// EnvLoginFile names an agy login file to use instead of the Keychain (dev
// and tests), in the Keychain value's format.
const EnvLoginFile = "AGENTYARD_AGY_LOGIN_FILE"

// Margin is how long before the agy token's expiry the refresher looks
// for a newer one, and past which an unrefreshed token is stale. The host
// agy refreshes 5 minutes before expiry, so a re-read inside this window
// finds its new token; if none is there, nobody is running agy on the
// host and the user is told (§11 decision 6, with agy's 1 h lifetime).
const Margin = 10 * time.Minute

// Fresh is how much life a host token must have left to count as a fresh
// login for agy's default auth (AuthMode).
const Fresh = 5 * time.Minute

func (Adapter) Auth() harness.Auth {
	return harness.Auth{
		KeyFile:   KeyFile,
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		SwapHosts: append([]string{APIKeyHost}, ReuseHosts...),
		Pick:      AuthMode,
		Host: &harness.HostLogin{
			SignIn:     signIn,
			InAgent:    inAgent,
			Own:        ownLogin,
			RefreshFor: []string{harness.AuthReuse},
			Token:      TokenFile,
			Keychain:   harness.Keychain{Service: KeychainService, Account: KeychainAccount},
			EnvFile:    EnvLoginFile,
			Parse:      ParseLogin,
			Find:       FindLogin,
			File:       filepath.ToSlash(HostTokenFile),
			EnvKeys:    []string{"GEMINI_API_KEY"},
			Margin:     Margin,
			Fresh:      Fresh,
			Text: harness.LoginText{
				Reusing:        "reusing the host agy login",
				Renew:          "renewed only while agy runs on the host",
				Stale:          "it expires soon and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents",
				StaleIfExpired: true,
				NoReuse:        "%w; or set auth: { agy: { mode: login } } to log in inside the agent, or an api_key",
				NoSource:       "%w: no agy source configured",
				KeychainHint:   " (log in with agy on the host)",
				Login:          "login mode: nothing projected; log in once in the agent's window (agy shows its sign-in screen), and the login is kept in its state dir",
				Notice:         "the host agy login expires at %s and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents",
			},
			Detail: map[string]any{"harness": Name},
		},
	}
}

// ParseLogin reads agy's stored login: the Keychain value (with the
// go-keyring-base64: prefix) or the bare JSON. Only the access token and
// non-secret fields are kept; the struct has no refresh_token field.
func ParseLogin(b []byte) (harness.Login, error) {
	b = bytes.TrimSpace(b)
	var raw []byte
	if rest, ok := bytes.CutPrefix(b, []byte(keyringPrefix)); ok {
		raw = make([]byte, base64.StdEncoding.DecodedLen(len(rest)))
		n, err := base64.StdEncoding.Decode(raw, rest)
		if err != nil {
			clear(raw)
			return harness.Login{}, fmt.Errorf("the host agy login isn't valid base64 after %s", keyringPrefix)
		}
		raw = raw[:n]
		defer clear(raw)
	} else {
		raw = b
	}
	var v struct {
		Token *struct {
			AccessToken string    `json:"access_token"`
			TokenType   string    `json:"token_type"`
			Expiry      time.Time `json:"expiry"`
		} `json:"token"`
		AuthMethod string `json:"auth_method"`
		Email      string `json:"id_token_email"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		// json's errors quote at most a character, never the input.
		return harness.Login{}, fmt.Errorf("the host agy login isn't the expected JSON: %v", err)
	}
	if v.Token == nil || v.Token.AccessToken == "" {
		return harness.Login{}, fmt.Errorf("%w: no access token in the host agy login", harness.ErrNoLogin)
	}
	l := harness.Login{AccessToken: v.Token.AccessToken, LoginMeta: harness.LoginMeta{AuthMethod: v.AuthMethod, TokenType: v.Token.TokenType, Email: v.Email}}
	if !v.Token.Expiry.IsZero() {
		l.ExpiresAt = v.Token.Expiry.UnixMilli()
	}
	return l, nil
}

// --- Events ---

// agy (Google Antigravity CLI) hooks (P9 Results 5). agy's handlers get
// camelCase JSON and must print JSON. Each one becomes a neutral event:
//
//	SessionStart                      → SessionStart (source startup)
//	PreInvocation, invocationNum 0    → PromptSubmitted, its lastUserInput (delivery confirmation)
//	PreInvocation n>0, PostInvocation → Busy (working)
//	PreToolUse                        → ToolStart
//	PostToolUse                       → ToolEnd, with its error if any
//	Stop ERROR                        → Error
//	Stop USER_CANCELED                → Interrupted (idle)
//	Stop, fullyIdle false             → TurnEnd with background work (waiting)
//	Stop, otherwise                   → TurnEnd (idle)
//
// A hook from a conversation other than the root one (a subagent's) is a
// subagent's event. A turn a finished background task starts begins with
// PreInvocation 0 whose lastUserInput is the previous prompt: delivery
// confirmation matches it on the task header, so it confirms nothing new.

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits: []string{"SessionStart"},
		Hooks: HookEvents, Translate: Translate, Reply: Reply, Always: true,
		Command: HookCommand,
	}
}

type hookInput struct {
	Event              string `json:"hookEventName"`
	ConversationID     string `json:"conversationId"`
	RootConversationID string `json:"rootConversationId"`
	LastUserInput      string `json:"lastUserInput"`
	InvocationNum      *int   `json:"invocationNum"`
	ToolCall           *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"toolCall"`
	Error             string `json:"error"`
	TerminationReason string `json:"terminationReason"`
	FullyIdle         *bool  `json:"fullyIdle"`
}

// Translate turns one agy hook (event from the command line, "" for the
// payload's hookEventName) into neutral events. Its name and input stay
// agy's own.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, SessionID: in.ConversationID,
		Subagent: in.RootConversationID != "" && in.ConversationID != "" && in.RootConversationID != in.ConversationID}
	if in.ToolCall != nil {
		ev.Tool = in.ToolCall.Name
	}
	switch event {
	case "SessionStart":
		ev.Kind, ev.Source = harness.SessionStart, "startup"
	case "PreInvocation":
		ev.Kind = harness.Busy
		if in.InvocationNum != nil && *in.InvocationNum == 0 {
			ev.Kind, ev.Prompt = harness.PromptSubmitted, in.LastUserInput
		}
	case "PostInvocation":
		ev.Kind = harness.Busy
	case "PreToolUse":
		ev.Kind = harness.ToolStart
	case "PostToolUse":
		ev.Kind, ev.Error = harness.ToolEnd, in.Error
	case "Stop":
		switch in.TerminationReason {
		case "ERROR":
			ev.Kind, ev.Error = harness.Error, in.Error
		case "USER_CANCELED":
			ev.Kind = harness.Interrupted
		default:
			ev.Kind = harness.TurnEnd
			if in.FullyIdle != nil && !*in.FullyIdle {
				ev.Background = 1 // a background task (a long MCP call) still runs
			}
		}
	}
	return event, raw, []harness.Event{ev}
}

// Reply is what an agy hook prints (agy needs JSON): for SessionStart the
// broker's brief and the spec's instructions as injectSteps system
// messages, otherwise {}.
func Reply(event, brief, instructions string) string {
	// SessionStart's brief, or a changed one with a prompt (PreInvocation
	// 0: the broker answers that only when the mesh changed).
	if event != "SessionStart" && (event != "PreInvocation" || brief == "") {
		return "{}"
	}
	var steps []any
	for _, m := range []string{brief, instructions} {
		if m = strings.TrimSpace(m); m != "" {
			steps = append(steps, map[string]any{"systemMessage": map[string]any{"systemMessage": m}})
		}
	}
	if len(steps) == 0 {
		return "{}"
	}
	b, err := json.Marshal(map[string]any{"injectSteps": steps})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// --- Status ---

func (Adapter) Status() harness.Status {
	return harness.Status{
		OSCApp:        "antigravity",
		ReadyByStatus: true,
		BlocksAlone:   true,
		StartFlash:    6 * time.Second, // 1.6.x: blocked/auth before idle, about 7 ms with an API key and 1 to 3 s while it renews a Google login
		Process:       "antigravity",   // the template's agy wrapper execs /opt/agy/antigravity
		Text: harness.StatusText{
			WaitingFor:      "its first status",
			FirstRun:        "agy is up but waiting for you: on this account it's usually its sign-in or first-run screens, answered once in its window",
			FirstRunHint:    "agentyard attach %s and finish it there; the agent is ready as soon as agy shows its prompt",
			ResumeHint:      "agy --conversation=<id>, the id agy printed when it exited",
			Asks:            "agy asks before each tool use",
			NoLoginHint:     "log in with agy on the host once (agentyard reuses that login), or set auth: { agy: { api_key: keychain:<service> } }",
			UpByStatus:      "the harness is up (by its own status: agy fires SessionStart only with the first prompt of a new conversation)",
			AuthBlocked:     "blocked: agy is at its sign-in screen (no login in its state dir yet)",
			AuthBlockedHint: "agentyard open %s and sign in once (the login is kept in its state dir); for always-on agents set auth: { agy: { api_key: keychain:<service> } }",
		},
	}
}

// --- Context ---

// toolRE finds the a2a tool names in a brief.
var toolRE = regexp.MustCompile(`\ba2a_(list_peers|send_task|get_task|check_inbox|reply|cancel_task)\b`)

// Brief is the brief in agy's terms: agy names eager MCP tools
// mcp_agentyard_<tool>, and runs a wait=true a2a_send_task as one of its
// background tasks.
func Brief(t string) string {
	t = toolRE.ReplaceAllString(t, ToolName("a2a_$1"))
	return strings.Replace(t, "It waits for the reply by default;",
		"It waits for the reply by default, as an agy background task: you can end your turn, and the reply comes back as its result in a new turn;", 1)
}

// ownSandbox: seen with 1.6.7 on macOS, where a command that couldn't work was
// tried twice each time.
func ownSandbox(mode string) string {
	if mode == harness.PermSkip || runtime.GOOS == "windows" {
		return ""
	}
	return "Your commands (run_command) start in Antigravity's own sandbox. In it they can't write to .git (commit, branch, checkout), read most other folders, or use the network, 127.0.0.1 included, so tests with a local server fail too. " +
		"Such a command can only fail there: run it with BypassSandbox from the first try, and the user's settings decide on it. Your file tools read other folders without that; to see what files there are, list the folder instead of guessing names."
}

// MetaConversation is where agy puts its conversation id in a call's
// _meta. agy sends no tool-call id, so the audit trail gets this instead,
// as "antigravity:<conversation id>".
const MetaConversation = "antigravity.google/conversation_id"

// Instructions are the MCP server instructions for agy, which names the
// tools mcp_agentyard_<tool>.
const Instructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with mcp_agentyard_a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call mcp_agentyard_a2a_reply once.`

// sendTaskWait replaces the wait paragraph of a2a_send_task's
// description: agy runs the call as a background task (Background), with
// no time limit.
const sendTaskWait = "wait=true (the default): the call runs as an agy background task until the peer replies, however long that takes: " +
	"carry on with other work or end your turn, and agy gives you the reply as the task's result in a new turn. " +
	"Don't poll and don't send the task again."

// bgID is how a description warns off agy's own background task ids.
const bgID = " Never agy's own background task id (<conversation>/task-N)."

// Tool adapts one tool description to agy: its background tasks instead
// of Claude Code's. The task_id descriptions in the schema say the same.
func Tool(name, d string, schema []byte) (string, []byte) {
	if name == "a2a_send_task" {
		d = harness.ReplaceSpan(d, "wait=true (the default)", "\n\n", sendTaskWait)
	}
	d = strings.ReplaceAll(d, " Never Claude Code's background task id.", bgID)
	d = strings.ReplaceAll(d, ", or stopping Claude Code's background task for it,", ", or stopping agy's background task for it,")
	if name == "a2a_get_task" {
		d = harness.ReplaceSpan(d, "Claude Code's own background task ids", "With no task_id", "")
	}
	return d, bytes.ReplaceAll(schema, []byte(" Never Claude Code's background task id."), []byte(bgID))
}

func (Adapter) Context() harness.Context {
	return harness.Context{
		InstructionsByHook: true,
		Brief:              Brief,
		OwnSandbox:         ownSandbox,
		ToolName:           ToolName,
		Tools:              Tool,
		MCPInstructions:    Instructions,
		BackgroundNotice:   true, // Background: a long a2a_send_task is one of agy's background tasks
		Meta:               MetaConversation, IDPrefix: "antigravity:",
		ProjectMCP: ProjectMCP,
		// Ctrl-C twice quits agy; Esc interrupts its turn.
		NeverKeys: []string{"\x03"}, Interrupt: "\x1b",
	}
}

// ProjectMCP is the workspace's own .agents/mcp_config.json, which agy
// reads once the workspace is trusted (agentyard trusts /workspace). Its
// shape is the config home's mcp_config.json (mcpServers; serverUrl for a
// remote server).
var ProjectMCP = []harness.MCPFile{{Rel: ".agents/mcp_config.json", Parse: func(b []byte) ([]harness.MCPServer, error) {
	return harness.ParseMCPServers(b, "serverUrl", "url")
}}}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{SandboxLogin: true}
}
