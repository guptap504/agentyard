package opencode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/screen/vt"
)

// --- Auth ---

// Logins are per provider (login.go has where each OpenCode version keeps
// them). agentyard reuses any login the host's own OpenCode has, of every
// provider it knows (providers.go): an API key, or a sign-in (OAuth:
// ChatGPT, GitHub Copilot, OpenCode Zen, xAI, a Google AI plan). Each is
// projected on its own (<home>/secrets/opencode-access-token.<provider>:
// the access token or key only, never the refresh token), so agents of
// different providers on one machine each reuse theirs. The agent's own
// OpenCode signs in through agentyard's plugin with the same credential
// shape and a placeholder: no refresh token, an expiry far ahead, so it
// never refreshes; the daemon swaps the host's current token in on
// requests to that provider's hosts (and paths) only. The host's OpenCode
// refreshes its sign-ins when it's used, and the daemon re-reads them
// before their expiry; agentyard never refreshes one itself.
const (
	// LoginFile is the host OpenCode's data dir (its logins are in
	// opencode.db there, or auth.json for 1.x).
	LoginFile    = dataRel
	EnvLoginFile = "AGENTYARD_OPENCODE_LOGIN_FILE"
)

// Margin is how long before a sign-in's expiry the daemon reads the host's
// store again.
const Margin = 15 * time.Minute

func (Adapter) Auth() harness.Auth {
	return harness.Auth{
		KeyFile:   KeyFile,
		KeyHint:   "keychain:anthropic-key",
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		Default:   harness.AuthReuse,
		SwapHosts: allHosts(),
		Host: &harness.HostLogin{
			RefreshFor:  []string{harness.AuthReuse},
			Token:       TokenFile,
			File:        LoginFile,
			EnvFile:     EnvLoginFile,
			Parse:       parseBytes,
			Accounts:    Accounts,
			ReadAccount: ReadAccount,
			Describe:    Describe,
			Margin:      Margin,
			Text: harness.LoginText{
				Reusing:     "reusing the host OpenCode's login",
				Renew:       "renewed whenever you use opencode on the host",
				Stale:       "it expires soon and the host's OpenCode hasn't renewed it: use opencode on the host once (it renews its sign-ins as it runs), or set an api_key",
				NoReuse:     "%w; or set auth: { opencode: { api_key: keychain:<service> } }, or { mode: login } to sign in inside the agent",
				NoSource:    "%w: no OpenCode source configured",
				FileHint:    " (sign in with opencode auth login on this machine)",
				Login:       "login mode: nothing projected; sign in once in the agent's window (/connect in OpenCode), and the login is kept in its state dir",
				NoHostLogin: "no OpenCode login to reuse here (%s): sign in once in the agent's window (/connect), or set an api_key",
				Notice:      "a host OpenCode sign-in agents reuse expires at %s and the host's OpenCode hasn't renewed it: use opencode on the host once, or set an api_key",
			},
			Detail: map[string]any{"harness": Name},
		},
	}
}

// parseBytes is HostLogin.Parse: OpenCode's logins are read from its data
// dir by account (ReadAccount), never as one blob.
func parseBytes([]byte) (harness.Login, error) {
	return harness.Login{}, fmt.Errorf("%w: OpenCode keeps one login per provider: name it (an agent's model's provider)", harness.ErrNoLogin)
}

// --- Events ---

// PluginEvents are what agentyard's plugin reports (plugin.js), each as
// `agentyard guest hook --harness opencode <event>`. Each becomes a
// neutral event:
//
//	start                          → SessionStart (the plugin's setup: OpenCode is up)
//	prompt                         → PromptSubmitted, its text (delivery confirmation)
//	session.execution.started      → Busy
//	tool.before / tool.after       → ToolStart / ToolEnd
//	permission.asked               → PermissionAsked (its dialog is up)
//	permission.replied             → PermissionAnswered
//	form.created                   → Question (the question tool's form)
//	form.replied / form.cancelled  → PermissionAnswered
//	session.execution.succeeded    → TurnEnd
//	session.execution.interrupted  → Interrupted (Esc Esc)
//	session.execution.failed       → Error
//
// A child session's (a subagent's) events are a subagent's.
var PluginEvents = []string{
	"start", "prompt", "session.execution.started", "tool.before", "tool.after", "permission.asked", "permission.replied",
	"form.created", "form.replied", "form.cancelled", "session.execution.succeeded", "session.execution.interrupted", "session.execution.failed",
}

func (Adapter) Events() harness.Events {
	return harness.Events{
		Hooks: PluginEvents, Translate: Translate, Reply: Reply, Waits: []string{"start"},
		Command: HookCommand,
	}
}

// HookCommand is the guest relay for one plugin event (exe names
// agentyard, as a shell word).
func HookCommand(exe, event string) string {
	return exe + " guest hook --harness " + Name + " " + event
}

type hookInput struct {
	Event     string `json:"event"`
	SessionID string `json:"sessionID"`
	Sub       bool   `json:"sub"`
	Text      string `json:"text"`
	Tool      string `json:"tool"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	Reused    bool   `json:"reused"` // the turn used the host login agentyard's plugin gave OpenCode
	Login     string `json:"login"`  // start: how the plugin's sign-in went ("ok", "failed: …", "")
}

// Refused is added to a failed turn's error when the provider refused the
// reused host login: the agent can't renew it (it has no refresh token,
// and any refresh OpenCode tries fails without touching the host's).
const Refused = "the provider refused the host login this agent reuses; agentyard never refreshes it here: use opencode on the host (it renews its own sign-in), or sign in there again"

// authError reports whether a failed turn's error is about the login.
func authError(e string) bool {
	e = strings.ToLower(e)
	for _, w := range []string{"auth", "401", "403", "unauthori", "forbidden", "refresh", "token", "credential", "expired"} {
		if strings.Contains(e, w) {
			return true
		}
	}
	return false
}

// Translate turns one plugin event (event from the command line, "" for
// the payload's own) into neutral events.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, SessionID: in.SessionID, Subagent: in.Sub, Tool: in.Tool}
	switch event {
	case "start":
		ev.Kind, ev.Source = harness.SessionStart, "startup"
		if strings.HasPrefix(in.Login, "failed") {
			// (Reason too: the broker audits a start's and an error's.)
			ev.Error = "agentyard's plugin couldn't sign OpenCode in with the reused host login (" + in.Login + ")"
			ev.Reason = ev.Error
		}
	case "prompt":
		ev.Kind, ev.Prompt = harness.PromptSubmitted, in.Text
	case "session.execution.started":
		ev.Kind = harness.Busy
	case "tool.before":
		ev.Kind = harness.ToolStart
	case "tool.after":
		ev.Kind = harness.ToolEnd
		if in.Status == "error" || in.Status == "failed" {
			ev.Error = in.Status
		}
	case "permission.asked":
		ev.Kind = harness.PermissionAsked
	case "permission.replied", "form.replied", "form.cancelled":
		ev.Kind = harness.PermissionAnswered
	case "form.created":
		ev.Kind = harness.Question
	case "session.execution.succeeded":
		ev.Kind = harness.TurnEnd
	case "session.execution.interrupted":
		ev.Kind = harness.Interrupted
	case "session.execution.failed":
		ev.Kind, ev.Error = harness.Error, in.Error
		if in.Reused && authError(in.Error) {
			ev.Error += ": " + Refused
			ev.Reason = ev.Error
		}
	}
	return event, raw, []harness.Event{ev}
}

// Reply is what the hook prints for the plugin: the brief, at the start
// and with a prompt when the peers changed (the plugin puts it into the
// session's instructions); nothing otherwise.
func Reply(event, brief, _ string) string {
	if event == "start" || event == "prompt" {
		return strings.TrimSpace(brief)
	}
	return ""
}

// --- Status ---

// OpenCode sets no status of its own on its terminal (its title is "OC |
// <session title>" busy or idle), so its state comes from the plugin's
// events, and its input box from the screen (ReadBox).
func (Adapter) Status() harness.Status {
	return harness.Status{
		Prompt:  harness.Prompt{Mark: boxMark, CursorCol: 6},
		Screen:  ReadBox,
		Process: "opencode",
		// Its plugin's start event comes once the in-process server and
		// its database are up: about 5 s, but 18 s was seen on a loaded
		// host (unisolated), so 30 s before a start is called late.
		StartTimeout: 30 * time.Second,
		Text: harness.StatusText{
			WaitingFor:      "its plugin's start event",
			FirstRun:        "OpenCode is up but waiting for you: usually a sign-in (/connect) or a dialog, answered once in its window",
			FirstRunHint:    "agentyard attach %s and finish it there; the agent is ready as soon as OpenCode shows its input box",
			ResumeHint:      "opencode --session <id> (the agent's own is " + SessionID + "), or /sessions in its window",
			Asks:            "OpenCode asks before shell commands and edits",
			NoLoginHint:     "sign in to the model's provider in OpenCode on the host, with a key or an account (opencode auth login; agentyard reuses it), set auth: { opencode: { api_key: keychain:<service> } }, or sign in inside the agent (/connect)",
			AuthBlocked:     "blocked: OpenCode has no login for its provider yet",
			AuthBlockedHint: "agentyard open %s and sign in once with /connect (the login is kept in its state dir), or set auth: { opencode: { api_key: keychain:<service> } }",
		},
	}
}

// OpenCode's input box (2.6.6, seen on wtt): a left bar, the input rows,
// a line naming the agent and model, and a bottom edge of half blocks;
// the footer under it. An empty box of a new session shows a faint
// placeholder ("Ask anything…"), and the cursor sits two columns after
// the bar.
//
//	┃
//	┃  <input>
//	┃
//	┃  Build · Claude Sonnet 5.5 Anthropic
//	╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀
//	/workspace        …  ctrl+p commands
//
// A permission prompt or a question draws in the same bar with no edge
// under it.
const (
	boxMark = "┃"
	boxEdge = "╹▀"
)

// ReadBox reads OpenCode's input box from a capture (harness.Status.Screen).
func ReadBox(capture string, rows, cursorRow, cursorCol int) harness.Box {
	lines := vt.Lines(capture, rows)
	edge := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i].Text), boxEdge) {
			edge = i
			break
		}
	}
	if edge < 2 {
		return harness.Box{State: harness.BoxNone, Reason: "no input box (a dialog or menu is up)"}
	}
	col := strings.Index(lines[edge].Text, "╹")
	col = len([]rune(lines[edge].Text[:col])) // the bar's column, 0-based
	bar := func(l vt.Line) (string, bool) {
		r := []rune(l.Typed)
		t := []rune(l.Text)
		if len(t) <= col || string(t[col]) != boxMark {
			return "", false
		}
		if len(r) <= col+1 {
			return "", true
		}
		return strings.TrimSpace(string(r[col+1:])), true
	}
	top := edge - 1
	if _, ok := bar(lines[top]); !ok {
		return harness.Box{State: harness.BoxNone, Reason: "the bottom edge doesn't close the input box"}
	}
	for top > 0 {
		if _, ok := bar(lines[top-1]); !ok {
			break
		}
		top--
	}
	for i := top; i < edge; i++ {
		if strings.Contains(lines[i].Text, "Permission required") {
			return harness.Box{State: harness.BoxNone, Reason: "a permission prompt is up"}
		}
	}
	// The last bar line names the agent and model; the rest is the input.
	var typed []string
	for _, l := range lines[top : edge-1] {
		if t, _ := bar(l); t != "" {
			typed = append(typed, t)
		}
	}
	if len(typed) > 0 {
		return harness.Box{State: harness.BoxText, Text: strings.Join(typed, " / ")}
	}
	if cursorRow != 0 && (cursorRow-1 < top || cursorRow-1 >= edge-1 || cursorCol != col+4) {
		return harness.Box{State: harness.BoxNone, Reason: "the cursor isn't in the input box (OpenCode is redrawing, or focus left it)"}
	}
	hint := ""
	for _, l := range lines[top : edge-1] {
		if r := []rune(l.Text); len(r) > col+1 {
			if h := strings.TrimSpace(string(r[col+1:])); h != "" {
				hint = h
				break
			}
		}
	}
	return harness.Box{State: harness.BoxEmpty, Hint: hint}
}

// --- Context ---

// toolRE finds the a2a tool names in a brief.
var toolRE = regexp.MustCompile(`\ba2a_(list_peers|send_task|get_task|check_inbox|reply|cancel_task)\b`)

// Brief is the brief in OpenCode's terms: it names MCP tools
// <server>_<tool>.
func Brief(t string) string { return toolRE.ReplaceAllString(t, ToolName("a2a_$1")) }

// MetaSession is where OpenCode puts its session id in a call's _meta. It
// sends no tool-call id, so the audit trail gets this instead, as
// "opencode:<session id>".
const MetaSession = "ai.opencode/sessionID"

// Instructions are the MCP server instructions for OpenCode, which names
// the tools agentyard_<tool>.
const Instructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with agentyard_a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call agentyard_a2a_reply once.`

// sendTaskWait replaces the wait paragraph of a2a_send_task's
// description: OpenCode lets an MCP call run for up to 12 hours.
const sendTaskWait = "wait=true (the default): the call waits for the reply and returns it as its result, however long the peer takes (up to its timeout). " +
	"Use it when your next step depends on the reply. Don't poll and don't send the task again."

// Tool adapts one tool description to OpenCode: its calls simply wait,
// with no background tasks of Claude Code's to mention.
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
		Brief:           Brief,
		ToolName:        ToolName,
		Tools:           Tool,
		MCPInstructions: Instructions,
		Meta:            MetaSession, IDPrefix: Name + ":",
		ProjectMCP: ProjectMCP,
		// Ctrl-C on an empty prompt quits OpenCode at the first press;
		// Esc, then a second Esc, interrupts its turn.
		NeverKeys: []string{"\x03"},
		Interrupt: "\x1b\x1b",
	}
}

// ProjectMCP are the project's own OpenCode configs, which OpenCode reads
// from the folder up: mcp.servers, each {type: local, command: [argv…],
// environment} or {type: remote, url}.
var ProjectMCP = []harness.MCPFile{{Rel: "opencode.json", Parse: parseProjectMCP}, {Rel: ".opencode/opencode.json", Parse: parseProjectMCP}}

func parseProjectMCP(b []byte) ([]harness.MCPServer, error) {
	var f struct {
		MCP struct {
			Servers map[string]struct {
				Command     []string          `json:"command"`
				Environment map[string]string `json:"environment"`
				URL         string            `json:"url"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	var out []harness.MCPServer
	for name, s := range f.MCP.Servers {
		out = append(out, harness.MCPServer{Name: name, Command: s.Command, Env: s.Environment, URL: s.URL})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{LoginFile: LoginFile, SandboxLogin: true, ProjectSettings: "opencode.json"}
}
