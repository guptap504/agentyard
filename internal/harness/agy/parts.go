package agy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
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
			RefreshFor: []string{harness.AuthReuse},
			Token:      TokenFile,
			Keychain:   harness.Keychain{Service: KeychainService, Account: KeychainAccount},
			EnvFile:    EnvLoginFile,
			Parse:      ParseLogin,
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
				Login:          "login mode: nothing projected; log in once in the agent's pane (agy shows its sign-in screen), and the login is kept in its state dir",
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
// camelCase JSON and must print JSON; its events aren't Claude's. The
// relay translates each one into the wire's old dialect, Claude Code's
// event names and snake_case inputs (harness.Legacy), which has always
// carried agy's hooks and which its neutral events are read from:
//
//	SessionStart                      → SessionStart (source startup)
//	PreInvocation, invocationNum 0    → UserPromptSubmit, prompt = lastUserInput (delivery confirmation)
//	PreInvocation n>0, PostInvocation → PreInvocation, PostInvocation (working)
//	PreToolUse                        → PreToolUse
//	PostToolUse                       → PostToolUse, or PostToolUseFailure with its error
//	Stop ERROR                        → StopFailure (error)
//	Stop USER_CANCELED                → Interrupt (idle)
//	Stop, fullyIdle false             → Stop with one background task (waiting)
//	Stop, otherwise                   → Stop (idle)
//
// A hook from a conversation other than the root one (a subagent's) gets
// agent_id, so it's a subagent's event, as for Claude's subagents. Every
// translated input keeps harness "agy" and the original event name.

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits: []string{"SessionStart"},
		Hooks: HookEvents, Translate: Translate, Reply: Reply, Always: true,
		Command: HookCommand,
	}
}

// Translate is TranslateHook, then the old dialect's neutral events.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	ev, in := TranslateHook(event, raw)
	if ev == "" {
		return "", in, nil
	}
	return ev, in, harness.Legacy(ev, in)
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
	ModelName         string `json:"modelName"`
	Cwd               string `json:"cwd"`
}

// TranslateHook turns one agy hook (event from the command line, ""
// for the payload's hookEventName) into the wire's old dialect: its event
// and input.
func TranslateHook(event string, raw json.RawMessage) (string, json.RawMessage) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	out := map[string]any{"harness": Name, "agy_event": event}
	if in.ConversationID != "" {
		out["session_id"] = in.ConversationID
	}
	if in.RootConversationID != "" && in.ConversationID != "" && in.RootConversationID != in.ConversationID {
		out["agent_id"] = in.ConversationID
	}
	if in.ModelName != "" {
		out["model"] = in.ModelName
	}
	if in.Cwd != "" {
		out["cwd"] = in.Cwd
	}
	ev := event
	switch event {
	case "SessionStart":
		out["source"] = "startup"
	case "PreInvocation":
		if in.InvocationNum != nil {
			out["invocation"] = *in.InvocationNum
		}
		if in.InvocationNum != nil && *in.InvocationNum == 0 {
			ev = "UserPromptSubmit"
			out["prompt"] = in.LastUserInput
		}
	case "PostInvocation":
		if in.InvocationNum != nil {
			out["invocation"] = *in.InvocationNum
		}
	case "PreToolUse", "PostToolUse":
		if in.ToolCall != nil {
			out["tool_name"], out["tool_use_id"] = in.ToolCall.Name, in.ToolCall.ID
		}
		if event == "PostToolUse" && in.Error != "" {
			ev = "PostToolUseFailure"
			out["error"] = in.Error
		}
	case "Stop":
		out["termination_reason"] = in.TerminationReason
		switch {
		case in.TerminationReason == "ERROR":
			ev = "StopFailure"
			out["error"] = in.Error
		case in.TerminationReason == "USER_CANCELED":
			ev = "Interrupt"
		default:
			bg := []any{}
			if in.FullyIdle != nil && !*in.FullyIdle {
				bg = append(bg, map[string]any{"source": "agy", "why": "not fully idle"})
			}
			out["background_tasks"] = bg
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ev, raw
	}
	return ev, b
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
		Prompt:        harness.Prompt{Mark: ">", CursorCol: 3}, // agy 1.5.32's (seen in the agy IT)
		ReadyByStatus: true,
		BlocksAlone:   true,
		Process:       "antigravity", // the template's agy wrapper execs /opt/agy/antigravity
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
// mcp_agentyard_<tool>, and a wait=true call returns at about 2 minutes,
// after which the reply is typed in.
func Brief(t string) string {
	t = toolRE.ReplaceAllString(t, ToolName("a2a_$1"))
	return strings.Replace(t, "It waits for the reply by default;",
		"It waits up to about 2 minutes for the reply by default (a longer one is typed in later as an `[a2a reply · …]` message);", 1)
}

// MetaConversation is where agy puts its conversation id in a call's
// _meta. agy sends no tool-call id, so the audit trail gets this instead,
// as "antigravity:<conversation id>".
const MetaConversation = "antigravity.google/conversation_id"

// Instructions are the MCP server instructions for agy, which names the
// tools mcp_agentyard_<tool> and has no background hand-off.
const Instructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with mcp_agentyard_a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call mcp_agentyard_a2a_reply once.`

// sendTaskWait replaces the wait paragraph of a2a_send_task's
// description: agy cancels MCP calls at 3 minutes and can't move one to
// the background, so agentyard returns a long wait at about 2 minutes.
const sendTaskWait = "wait=true (the default): the call waits for the reply and returns it as its result, for up to about 2 minutes. " +
	"If the peer takes longer, the call returns status working with the task id, and the reply is typed into your conversation later as a message " +
	"starting [a2a reply · from <peer> · task t-N]: carry on with other work or end your turn; don't poll and don't send the task again."

// Tool adapts one tool description to agy: no Claude Code background
// tasks, and the wait cap above. The task_id descriptions in the schema
// say the same.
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

func (Adapter) Context() harness.Context {
	return harness.Context{
		InstructionsByHook: true,
		Brief:              Brief,
		ToolName:           ToolName,
		Tools:              Tool,
		MCPInstructions:    Instructions,
		WaitCap:            WaitCapSeconds * time.Second,
		Meta:               MetaConversation, IDPrefix: "antigravity:",
	}
}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{Sandboxed: "in a microVM only", SandboxLogin: true}
}
