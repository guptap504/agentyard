package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// --- Auth ---

// KeychainService is the macOS Keychain item Claude Code keeps its login in.
const KeychainService = "Claude Code-credentials"

// LoginFile is Claude Code's own credentials file where there's no
// Keychain (Linux), under the user's home.
var LoginFile = filepath.Join(".claude", ".credentials.json")

// EnvTokenFile names a token file to use instead of the Keychain (dev and
// tests).
const EnvTokenFile = "AGENTYARD_CLAUDE_TOKEN_FILE"

func (Adapter) Auth() harness.Auth {
	return harness.Auth{
		KeyFile:   KeyFile,
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		Default:   harness.AuthReuse,
		Forward:   true,
		SwapHosts: []string{APIHost},
		KeyHint:   "keychain:anthropic-key",
		Host: &harness.HostLogin{
			RefreshFor:  []string{harness.AuthReuse, harness.AuthLogin},
			Token:       TokenFile,
			Keychain:    harness.Keychain{Service: KeychainService},
			File:        LoginFile,
			EnvFile:     EnvTokenFile,
			Parse:       ParseLogin,
			ParseDev:    readTokenFile,
			Find:        FindLogin,
			EnvKeys:     envKeys,
			BackendKeys: cloudKeys,
			Text: harness.LoginText{
				Reusing:     "reusing the host Claude login",
				Renew:       "renewed whenever you use claude on the host",
				Forwarded:   "a short-lived Claude token forwarded by %s (never its refresh token)",
				RenewVia:    "renewed from %s while it's linked",
				Ending:      "the host login itself ends at %s: log in to claude on the host again before then",
				StaleVia:    "it expires soon and %s has nothing newer: run claude there once",
				Stale:       "it expires soon and nothing has refreshed it: run claude on the host once",
				NoReuse:     "%w",
				NoSource:    "%w: no Claude login source configured",
				FileHint:    " (log in with claude once on this machine)",
				NoHostLogin: "no Claude login to reuse here, and none forwarded (%s): Claude asks you to log in once in its window",
				Notice:      "the host Claude login expires at %s and nothing has refreshed it: run claude on the host once",
				NoticeEnds:  "the host Claude login ends at %s: log in to claude on the host again",
			},
		},
	}
}

// ParseLogin reads Claude's {"claudeAiOauth":{…}} record. The struct has
// no refreshToken field, so the refresh token is never decoded.
func ParseLogin(b []byte) (harness.Login, error) {
	var v struct {
		OAuth *struct {
			AccessToken string `json:"accessToken"`
			harness.LoginMeta
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		// json's syntax errors quote at most a character, never the input.
		return harness.Login{}, fmt.Errorf("the host Claude login isn't JSON: %v", err)
	}
	if v.OAuth == nil || v.OAuth.AccessToken == "" {
		return harness.Login{}, fmt.Errorf("%w: no claudeAiOauth access token in the Keychain item", harness.ErrNoLogin)
	}
	return harness.Login{AccessToken: v.OAuth.AccessToken, LoginMeta: v.OAuth.LoginMeta}, nil
}

// readTokenFile reads a bare token from a file someone else keeps fresh
// (AGENTYARD_CLAUDE_TOKEN_FILE). Optional files beside it give the
// metadata: <path>.expiresAt (epoch ms) and claude-oauth-meta.json.
func readTokenFile(path string) (harness.Login, error) {
	tok, err := os.ReadFile(path)
	if err != nil {
		return harness.Login{}, fmt.Errorf("%w: %v", harness.ErrNoLogin, err)
	}
	defer clear(tok)
	l := harness.Login{AccessToken: strings.TrimSpace(string(tok))}
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "claude-oauth-meta.json")); err == nil {
		if err := json.Unmarshal(b, &l.LoginMeta); err != nil {
			return harness.Login{}, fmt.Errorf("claude-oauth-meta.json: %w", err)
		}
	}
	if b, err := os.ReadFile(path + ".expiresAt"); err == nil {
		ms, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			return harness.Login{}, fmt.Errorf("%s.expiresAt: %w", path, err)
		}
		l.ExpiresAt = ms
	}
	return l, nil
}

// --- Events ---

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits:     []string{"SessionStart"},
		Hooks:     Hooks,
		Translate: Translate,
		Reply:     func(_, brief, _ string) string { return brief },
		Command:   hookCommand,
		// Claude's hooks are the wire's old dialect as they are: an older
		// guest sent every harness's hooks in it.
		OldDialect: true,
	}
}

// hookInput is the part of Claude's hook stdin the state rules read.
type hookInput struct {
	Event            string            `json:"hook_event_name"`
	AgentID          string            `json:"agent_id"`
	SessionID        string            `json:"session_id"`
	Source           string            `json:"source"`
	Reason           string            `json:"reason"`
	Trigger          string            `json:"trigger"`
	NotificationType string            `json:"notification_type"`
	BackgroundTasks  []json.RawMessage `json:"background_tasks"`
	SessionCrons     []json.RawMessage `json:"session_crons"`
	Prompt           string            `json:"prompt"`
	ToolName         string            `json:"tool_name"`
	Error            string            `json:"error"`
	LastMessage      string            `json:"last_assistant_message"`
}

// failure is why a turn failed: Claude's kind of error (which is "unknown"
// for many: a 402) and what its window says of it.
func (in hookInput) failure() string {
	switch {
	case in.LastMessage == "":
		return in.Error
	case in.Error == "" || in.Error == "unknown":
		return in.LastMessage
	}
	return in.Error + ": " + in.LastMessage
}

// Translate is the P3 event map for Claude Code 2.1.351 (spike P3, "Event
// → state"). Hooks carrying agent_id come from subagents. Claude's hooks
// are the wire's old dialect as they are, so it also reads what an older
// guest sent in that dialect for another harness: model calls as
// PreInvocation and PostInvocation (busy). Kept for one release.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input just has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, Subagent: in.AgentID != "", SessionID: in.SessionID, Source: in.Source, Reason: in.Reason, Tool: in.ToolName}
	switch event {
	case "SessionStart":
		ev.Kind = harness.SessionStart
	case "UserPromptSubmit":
		ev.Kind, ev.Prompt = harness.PromptSubmitted, in.Prompt
	case "PreToolUse":
		ev.Kind = harness.ToolStart
	case "PostToolUse", "PostToolBatch":
		ev.Kind = harness.ToolEnd
	case "PostToolUseFailure":
		ev.Kind, ev.Error = harness.ToolEnd, in.Error
	case "PermissionDenied", "ElicitationResult":
		ev.Kind = harness.PermissionAnswered
	case "PreInvocation", "PostInvocation": // an older guest's, for another harness
		ev.Kind = harness.Busy
	case "PermissionRequest":
		ev.Kind = harness.PermissionAsked // same frame as the dialog; also covers AskUserQuestion
	case "Elicitation":
		ev.Kind = harness.Question
	case "Notification":
		switch in.NotificationType {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			// A backup that arrives 6 s after PermissionRequest.
			ev.Kind, ev.Late = harness.PermissionAsked, true
		case "idle_prompt":
			ev.Kind = harness.IdleNote // 60 s after Stop
		}
	case "Stop":
		ev.Kind, ev.Background = harness.TurnEnd, len(in.BackgroundTasks)+len(in.SessionCrons)
	case "Interrupt":
		ev.Kind = harness.Interrupted // Esc, Ctrl-C, deny and Esc at a dialog fire this, never Stop
	case "StopFailure":
		ev.Kind, ev.Error = harness.Error, in.failure()
	case "PreCompact", "PostCompact":
		ev.Kind, ev.Manual, ev.Done = harness.Compact, in.Trigger == "manual", event == "PostCompact"
	case "SessionEnd":
		// clear and resume are followed by a SessionStart at once; /exit
		// is prompt_input_exit.
		ev.Kind = harness.SessionEnd
		ev.Continues = in.Reason == "clear" || in.Reason == "resume"
		ev.UserExit = in.Reason == "prompt_input_exit"
	}
	return event, raw, []harness.Event{ev}
}

// --- Status ---

func (Adapter) Status() harness.Status {
	return harness.Status{
		OSCApp:  "claude-code",
		Process: "claude",
		Text: harness.StatusText{
			WaitingFor:   "its SessionStart hook",
			FirstRun:     "claude is up but waiting for you: on this account it's usually Claude's first-run setup or login, answered once in its window",
			FirstRunHint: "agentyard attach %s and finish it there; the agent is ready as soon as Claude starts its session",
			ResumeHint:   "claude --resume",
			Asks:         "Claude asks before each tool use",
			NoLoginHint:  "log in to claude on the host once (agentyard reuses that login; it never logs in itself)",
		},
	}
}

// --- Context ---

// ToolUseMeta is the MCP _meta key Claude Code puts its tool-use id in.
const ToolUseMeta = "claudecode/toolUseId"

func (Adapter) Context() harness.Context {
	c := harness.Context{ToolUseMeta: ToolUseMeta, BackgroundNotice: true, ProjectMCP: ProjectMCP,
		// Ctrl-C twice quits Claude; Esc interrupts (Esc-Esc opens Rewind).
		NeverKeys: []string{"\x03"}, Interrupt: "\x1b"}
	c.Memory.Home, c.Memory.Rel = "claude", "projects/-workspace/memory"
	return c
}

// ProjectMCP is the project's own .mcp.json (its project-scoped servers),
// which Claude Code reads in the project folder.
var ProjectMCP = []harness.MCPFile{{Rel: ".mcp.json", Parse: func(b []byte) ([]harness.MCPServer, error) {
	return harness.ParseMCPServers(b, "url")
}}}

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{LoginFile: filepath.ToSlash(LoginFile), ProjectSettings: ".claude/settings.json"}
}
