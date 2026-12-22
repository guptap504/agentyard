package pi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/screen/vt"
)

// --- Auth ---

// pi's host login is its own auth.json, a plain file on every OS (no
// Keychain), one entry per provider:
//
//	{"anthropic": {"type": "oauth", "access": "sk-ant-oat01-…", "refresh": "…", "expires": <ms>}, …}
//
// agentyard reuses only pi's own Anthropic login (never Claude Code's, nor
// another harness's). It projects the access token alone, without its
// sk-ant-oat01- prefix (the sandbox's key template adds it back), into
// <home>/secrets/pi-access-token; the refresh token is never decoded.
// Other providers' logins aren't reused: log in in the pane (login mode),
// or set an api_key.

// LoginFile is pi's login file under the user's home, on every OS.
var LoginFile = filepath.Join(".pi", "agent", "auth.json")

// EnvLoginFile names a login file in auth.json's format to use instead of
// the user's own (dev and tests).
const EnvLoginFile = "AGENTYARD_PI_LOGIN_FILE"

// Margin is how long before the token's expiry the daemon reads the host
// login again (renewing it first); Fresh how much life it needs to count
// as a fresh login for pi's default auth.
const (
	Margin = 30 * time.Minute
	Fresh  = 5 * time.Minute
)

// Renew refreshes the host's pi login in place, under pi's own lock on its
// auth.json, when it has less than 45 minutes left: what pi itself does
// before a request. The daemon runs it before it reads the login near the
// token's expiry, when the host has pi; it prints the token, which is
// discarded.
var Renew = []string{"pi", "auth", "print-bearer-token", "--provider", "anthropic", "--min-expiry", "45m"}

func (Adapter) Auth() harness.Auth {
	var swap []string
	for _, p := range providers {
		swap = append(swap, p.Host)
	}
	return harness.Auth{
		KeyFile:   KeyFile,
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		SwapHosts: swap,
		KeyHint:   "keychain:anthropic-key",
		Pick:      AuthMode,
		Host: &harness.HostLogin{
			RefreshFor: []string{harness.AuthReuse},
			Token:      TokenFile,
			File:       LoginFile,
			EnvFile:    EnvLoginFile,
			Parse:      ParseLogin,
			Find:       FindLogin,
			Renew:      Renew,
			Margin:     Margin,
			Fresh:      Fresh,
			Text: harness.LoginText{
				Reusing:     "reusing the host pi login",
				Renew:       "renewed on the host with pi auth print-bearer-token (under pi's own lock), or whenever you use pi there",
				Stale:       "it expires soon and couldn't be renewed: run pi on the host once (or pi auth login anthropic), or set an api_key",
				NoReuse:     "%w; or set auth: { pi: { mode: login } } to log in inside the agent, or an api_key",
				NoSource:    "%w: no pi login source configured",
				FileHint:    " (log in with pi on the host: pi auth login anthropic)",
				Login:       "login mode: nothing projected; log in once in the agent's pane (/login in pi), and the login is kept in its state dir",
				NoHostLogin: "no pi login to reuse here (%s): log in once in the agent's window (/login in pi)",
				Notice:      "the host pi Anthropic login expires at %s and couldn't be renewed: run pi on the host once, or set an api_key",
			},
			Detail: map[string]any{"harness": Name, "provider": providers[0].ID},
		},
	}
}

// ParseLogin reads pi's auth.json and keeps its Anthropic OAuth login's
// access token (without its prefix) and expiry. The struct has no refresh
// field, so the refresh token is never decoded.
func ParseLogin(b []byte) (harness.Login, error) {
	var v map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(b), &v); err != nil {
		// json's errors quote at most a character, never the input.
		return harness.Login{}, fmt.Errorf("the host pi login file isn't JSON: %v", err)
	}
	raw, ok := v[providers[0].ID]
	if !ok {
		return harness.Login{}, fmt.Errorf("%w: pi has no Anthropic login (pi auth login anthropic)", harness.ErrNoLogin)
	}
	var e struct {
		Type    string `json:"type"`
		Access  string `json:"access"`
		Expires int64  `json:"expires"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return harness.Login{}, fmt.Errorf("the host pi Anthropic login isn't the expected JSON: %v", err)
	}
	defer func() { e.Access = "" }()
	switch {
	case e.Type != "oauth":
		return harness.Login{}, fmt.Errorf("%w: pi's Anthropic entry is %q, not a login (an API key in pi's auth.json isn't reused: name it as auth: { pi: { api_key: … } })", harness.ErrNoLogin, e.Type)
	case e.Access == "":
		return harness.Login{}, fmt.Errorf("%w: no access token in pi's Anthropic login", harness.ErrNoLogin)
	case !strings.HasPrefix(e.Access, TokenPrefix) || len(e.Access) == len(TokenPrefix):
		return harness.Login{}, fmt.Errorf("pi's Anthropic access token doesn't start %s, the shape agentyard knows; refusing it", TokenPrefix)
	}
	l := harness.Login{AccessToken: e.Access[len(TokenPrefix):], LoginMeta: harness.LoginMeta{ExpiresAt: e.Expires}}
	return l, nil
}

// --- Events ---

// HookEvents are the pi extension events agentyard's extension reports
// (extension.ts), each a neutral event:
//
//	session_start              → SessionStart (startup, resume, clear)
//	input                      → PromptSubmitted, its text (delivery confirmation)
//	agent_start                → Busy (working)
//	tool_execution_start/_end  → ToolStart / ToolEnd (a nested call's: a subagent's)
//	ui_prompt_start            → PermissionAsked (a confirm) or Question (any other dialog)
//	ui_prompt_end              → PermissionAnswered (working)
//	agent_settled              → TurnEnd; Interrupted when aborted (Esc); Error when its turn failed
//	session_compact            → Compact (done)
//	session_shutdown           → SessionEnd (quit: the user's; otherwise a new session follows)
//
// agent_settled, not agent_end, is the end of a turn: pi may still retry,
// compact or take a queued follow-up after agent_end.
var HookEvents = []string{
	"session_start", "input", "agent_start", "tool_execution_start", "tool_execution_end",
	"ui_prompt_start", "ui_prompt_end", "agent_settled", "session_compact", "session_shutdown",
}

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits:     []string{"session_start"},
		Hooks:     HookEvents,
		Translate: Translate,
		Reply:     Reply,
		Command:   HookCommand,
	}
}

// HookCommand is the guest relay for one pi event (exe names agentyard,
// as a shell word). The extension runs it without a shell.
func HookCommand(exe, event string) string { return exe + " guest hook --harness pi " + event }

type hookInput struct {
	Event     string `json:"hook_event_name"`
	Reason    string `json:"reason"`
	Text      string `json:"text"`
	Source    string `json:"source"`
	ToolName  string `json:"toolName"`
	IsError   bool   `json:"isError"`
	Nested    bool   `json:"nested"`
	Kind      string `json:"kind"`
	Aborted   bool   `json:"aborted"`
	Outcome   string `json:"outcome"`
	Error     string `json:"error"`
	Streaming string `json:"streaming"`
}

// Translate turns one pi event (event from the command line, "" for the
// input's hook_event_name) into neutral events.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, Tool: in.ToolName, Reason: in.Reason}
	switch event {
	case "session_start":
		ev.Kind = harness.SessionStart
		switch in.Reason {
		case "resume", "fork":
			ev.Source = "resume"
		case "new":
			ev.Source = "clear"
		default:
			ev.Source = "startup"
		}
	case "input":
		ev.Kind, ev.Prompt = harness.PromptSubmitted, in.Text
	case "agent_start":
		ev.Kind = harness.Busy
	case "tool_execution_start":
		ev.Kind, ev.Subagent = harness.ToolStart, in.Nested
	case "tool_execution_end":
		ev.Kind, ev.Subagent = harness.ToolEnd, in.Nested
		if in.IsError {
			ev.Error = "the tool failed"
		}
	case "ui_prompt_start":
		ev.Kind = harness.Question
		if in.Kind == "confirm" {
			ev.Kind = harness.PermissionAsked
		}
	case "ui_prompt_end":
		ev.Kind = harness.PermissionAnswered
	case "agent_settled":
		switch {
		case in.Aborted || in.Outcome == "aborted":
			ev.Kind = harness.Interrupted
		case in.Outcome == "error":
			ev.Kind, ev.Error = harness.Error, in.Error
		default:
			ev.Kind = harness.TurnEnd
		}
	case "session_compact":
		ev.Kind, ev.Manual, ev.Done = harness.Compact, in.Reason == "manual", true
	case "session_shutdown":
		ev.Kind = harness.SessionEnd
		ev.UserExit = in.Reason == "quit"
		ev.Continues = in.Reason != "" && in.Reason != "quit"
	}
	return event, raw, []harness.Event{ev}
}

// Reply is what a hook prints for the extension: the broker's brief at
// session_start, and a changed one with a prompt; the extension adds it to
// the conversation with the next prompt.
func Reply(event, brief, _ string) string {
	if event == "session_start" || event == "input" {
		return brief
	}
	return ""
}

// --- Status ---

// ReadBox reads pi's input box from a capture (harness.Status.Screen):
// the line between the last two full-width rules is the input itself,
// with no mark, and the cursor is at column 1 when it's empty. pi draws
// its dialogs between the same rules, so more than one line there (a
// dialog, or a multi-line prompt) is never an empty box.
func ReadBox(capture string, rows, cursorRow, cursorCol int) harness.Box {
	lines := vt.Lines(capture, rows)
	var rules []int
	for i, l := range lines {
		if isRule(l.Text) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return harness.Box{State: harness.BoxNone, Reason: "no input box (a dialog or menu is up)"}
	}
	top, bot := rules[len(rules)-2], rules[len(rules)-1]
	if bot == top+1 {
		return harness.Box{State: harness.BoxNone, Reason: "the last two rules don't frame an input line"}
	}
	if bot-top > 2 {
		var parts []string
		for _, l := range lines[top+1 : bot] {
			parts = append(parts, strings.TrimSpace(l.Text))
		}
		return harness.Box{State: harness.BoxText, Text: strings.Join(parts, " / ")}
	}
	in := lines[top+1]
	if strings.TrimSpace(in.Typed) != "" {
		return harness.Box{State: harness.BoxText, Text: strings.TrimSpace(in.Text)}
	}
	// The capture starts at the top of the screen, so line i is row i+1.
	if cursorRow != 0 && (cursorRow != top+2 || cursorCol != 1) {
		return harness.Box{State: harness.BoxNone, Reason: "the cursor isn't at the start of the input line (pi is redrawing, or focus left it)"}
	}
	return harness.Box{State: harness.BoxEmpty, Hint: strings.TrimSpace(in.Text)}
}

// isRule says whether a line is one of the box's rules: ─ across, with
// pi's working label ("── ⠋ Working ───") in the top one while it works.
func isRule(t string) bool {
	if len([]rune(t)) < 20 || !strings.HasPrefix(t, "──") || !strings.HasSuffix(t, "─") {
		return false
	}
	label := strings.Trim(t, "─")
	return label == "" || strings.HasPrefix(label, " ") && strings.HasSuffix(label, " ") && !strings.ContainsAny(label, "─│┼╭╮╰╯")
}

func (Adapter) Status() harness.Status {
	return harness.Status{
		OSCApp: "pi",
		// pi's input box has no mark: the line between its two rules is the
		// input, the cursor at its start when it's empty.
		Prompt:      harness.Prompt{CursorCol: 1},
		Screen:      ReadBox,
		BlocksAlone: true, // its dialogs (the trust selector, /login, a picker) fire no event; its status says blocked
		Process:     "pi",
		Text: harness.StatusText{
			WaitingFor:      "its session_start event (from agentyard's extension)",
			FirstRun:        "pi is up but waiting for you: on this account it's usually its project trust question or a sign-in, answered once in its window",
			FirstRunHint:    "agentyard attach %s and answer it there; the agent is ready as soon as pi shows its input box",
			ResumeHint:      "pi --resume (a picker), or pi --session <id>",
			Asks:            "pi asks (through agentyard's extension) before each tool that writes or runs",
			NoLoginHint:     "log in with pi on the host once (pi auth login anthropic; agentyard reuses that login), or set auth: { pi: { api_key: keychain:<service> } }",
			AuthBlocked:     "blocked: pi is at a sign-in screen",
			AuthBlockedHint: "agentyard open %s and sign in once (/login; the login is kept in its state dir); or set auth: { pi: { api_key: keychain:<service> } }",
		},
	}
}

// --- Context ---

// MCPInstructions are the MCP server instructions for pi: the default ones
// without Claude Code's background tasks.
const MCPInstructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.`

// sendTaskWait replaces Claude Code's background-task sentence in
// a2a_send_task's description: pi keeps the call open, however long.
const sendTaskWait = "The call stays open until the peer replies (up to the timeout), however long that takes; pi shows it as a running tool, and Esc ends the wait. "

// Tool adapts one tool description to pi: no Claude Code background
// tasks. The task_id descriptions in the schema say the same.
func Tool(name, d string, schema []byte) (string, []byte) {
	if name == "a2a_send_task" {
		if a := strings.Index(d, "If the peer takes longer than about 2 minutes, Claude Code"); a >= 0 {
			if e := strings.Index(d[a:], "\n\n"); e >= 0 {
				d = d[:a] + strings.TrimSuffix(sendTaskWait, " ") + d[a+e:]
			}
		}
		d = strings.ReplaceAll(d, "(Esc, stopping the background task, the timeout)", "(Esc, the timeout)")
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
		ToolName:        ToolName,
		Tools:           Tool,
		MCPInstructions: MCPInstructions,
		ProjectMCP:      ProjectMCP,
		// Ctrl-C twice quits pi; Esc interrupts its turn.
		NeverKeys: []string{"\x03"},
		Interrupt: "\x1b",
	}
}

// ProjectMCP is the project's own .pi/mcp.json, which pi reads once the
// project is trusted (agentyard trusts a sandbox's workspace).
var ProjectMCP = []harness.MCPFile{{Rel: ".pi/mcp.json", Parse: func(b []byte) ([]harness.MCPServer, error) {
	return harness.ParseMCPServers(b, "url")
}}}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{LoginFile: filepath.ToSlash(LoginFile), SandboxLogin: true}
}
