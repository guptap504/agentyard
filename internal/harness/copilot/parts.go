package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	out := harness.Install{
		Env:  append(append([]string{}, Env...), CacheEnv+"="+GuestCache),
		Host: hostInstall(),
	}
	script, err := LayerScript(in.Version)
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// LayerScript is the init.sh part that installs Copilot: the pinned Linux
// archive for the build's architecture, sha-checked, unpacked to
// /opt/copilot, a wrapper that never updates, and its package unpacked
// once into the image (GuestCache), so an agent's first start doesn't
// unpack 381 MB. It runs as root.
func LayerScript(version string) (string, error) {
	if version == "" || version == "latest" || version == "stable" {
		version = Version
	}
	var arches []string
	for _, arch := range []string{"amd64", "arm64"} {
		if Pins[version]["linux/"+arch] != "" {
			arches = append(arches, arch)
		}
	}
	if len(arches) == 0 {
		return "", fmt.Errorf("copilot: agentyard has no pinned Linux build of the Copilot CLI %s (it knows %s)", version, strings.Join(slices.Sorted(maps.Keys(Pins)), ", "))
	}
	var b strings.Builder
	b.WriteString("# GitHub Copilot CLI " + version + " for Linux: the pinned archive for this machine's architecture, sha-checked.\n")
	b.WriteString("case \"$(uname -m)\" in\n")
	for _, arch := range arches {
		m := map[string]string{"amd64": "x86_64|amd64", "arm64": "aarch64|arm64"}[arch]
		fmt.Fprintf(&b, "%s) f=%s sha=%s ;;\n", m, tarball(arch), Pins[version]["linux/"+arch])
	}
	b.WriteString("*) echo \"agentyard has no pinned Copilot CLI " + version + " for $(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "curl -fsSL -o \"/tmp/$f\" %s\"$f\"\n", harness.ShellQuote(releases+version+"/"))
	b.WriteString("echo \"$sha  /tmp/$f\" | sha256sum -c -\n")
	fmt.Fprintf(&b, "mkdir -p %s %s\ntar -xzf \"/tmp/$f\" -C %s\nrm -f \"/tmp/$f\"\nchmod 755 %s/copilot\n", guestBin, GuestCache, guestBin, guestBin)
	fmt.Fprintf(&b, "cat > /usr/local/bin/copilot <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash, so never update; its package is unpacked in the image.\n"+
		"COPILOT_AUTO_UPDATE=false COPILOT_CACHE_HOME=\"${COPILOT_CACHE_HOME:-%s}\" exec %s/copilot \"$@\"\nAGENTYARD_EOF\n", GuestCache, guestBin)
	b.WriteString("chmod 755 /usr/local/bin/copilot\n")
	fmt.Fprintf(&b, "chown -R agent:agent %s\n", GuestCache)
	// The first run of a version unpacks its package into the cache: once,
	// here, as the agent, with a throwaway home.
	fmt.Fprintf(&b, "su - agent -c 'COPILOT_HOME=/tmp/agentyard-copilot-probe copilot --version' | grep -F %s\n", harness.ShellQuote(version))
	b.WriteString("rm -rf /tmp/agentyard-copilot-probe\n")
	return b.String(), nil
}

// --- Auth ---

// Copilot's host login (PLAN.md §6): a GitHub token (gho_ from its own
// sign-in, ghu_ or github_pat_), which never expires and has no refresh
// token. Copilot keeps it in the OS store (service copilot-cli: the macOS
// Keychain, Windows Credential Manager, Linux Secret Service), or with
// storeTokenPlaintext in its config.json's authTokens; with none it uses
// the GitHub CLI's (gh auth token). agentyard reads the same places, in
// that order, but never another harness's login.
const (
	KeychainService = "copilot-cli"
	// LoginFile is Copilot's config.json in the user's home, holding
	// authTokens when the token is stored in plaintext.
	LoginFile = ".copilot/config.json"
)

// EnvLoginFile names a Copilot login file to use instead of the
// Keychain, the config file or gh (dev and tests): a bare token, or
// config.json's form.
const EnvLoginFile = "AGENTYARD_COPILOT_LOGIN_FILE"

// GHCommand is Copilot's own last place for a token: the GitHub CLI's
// login.
var GHCommand = []string{"gh", "auth", "token", "--hostname", "github.com"}

func (Adapter) Auth() harness.Auth {
	return harness.Auth{
		KeyFile: KeyFile, KeyHint: "keychain:copilot-token",
		Modes:     []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin},
		SwapHosts: append(append([]string{}, APIHosts...), AnswerHost),
		Pick:      AuthMode,
		// Copilot's paths of GitHub's API, passed through (ServeGitHub).
		Answers: answers(),
		// What a VM's Copilot reads there, and only that.
		GuestAnswers: guestAnswers(),
		Endpoint:     checkEndpoint,
		Host: &harness.HostLogin{
			SignIn:   signIn,
			InAgent:  inAgent,
			Own:      ownLogin,
			Token:    TokenFile,
			Keychain: harness.Keychain{Service: KeychainService},
			File:     LoginFile,
			EnvFile:  EnvLoginFile,
			Command:  GHCommand,
			Parse:    ParseLogin,
			Find:     FindLogin,
			EnvKeys:  tokenEnvs,
			Lookup:   Lookup,
			// It never expires: any login there counts as fresh.
			Fresh: time.Minute,
			Text: harness.LoginText{
				Reusing:      "reusing the host Copilot login",
				Renew:        "a GitHub token that doesn't expire (until it's revoked)",
				NoReuse:      "%w; or set auth: { copilot: { mode: login } } to sign in inside the agent, or an api_key (a GitHub token with Copilot Requests)",
				NoSource:     "%w: no Copilot login source configured",
				KeychainHint: " (sign in with copilot on the host, or gh auth login)",
				FileHint:     " (sign in with copilot on the host, or gh auth login)",
				Login:        "login mode: nothing projected; sign in once in the agent's window (/login, the device flow), and the login is kept in its state dir",
				Notice:       "the host Copilot login was not found at %s",
			},
			Detail: map[string]any{"harness": Name},
		},
	}
}

// AuthMode is Copilot's auth mode, with a note when it was a default. A
// default is sticky: a state dir holding a login made in the pane keeps
// login. Otherwise the host's login is reused when there is one, and the
// agent signs in itself when there's none.
func AuthMode(in harness.AuthInput, stateDir string) (mode, note string) {
	if !in.Default {
		return in.Mode, ""
	}
	if ownLogin(stateDir) {
		return harness.AuthLogin, "default: the agent's own Copilot login (made in its window) is kept"
	}
	if in.HostLogin == nil || in.HostLogin() {
		return harness.AuthReuse, ""
	}
	return harness.AuthLogin, "default: no host Copilot login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { copilot: { api_key: keychain:<service> } }"
}

// ParseLogin reads a Copilot login: a bare token (the Keychain item's
// value, gh's output), or config.json's authTokens (the last logged-in
// github.com user's). It keeps only the token.
func ParseLogin(b []byte) (harness.Login, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return harness.Login{}, fmt.Errorf("%w: an empty Copilot login", harness.ErrNoLogin)
	}
	if b[0] != '{' && b[0] != '/' {
		return tokenLogin(string(b))
	}
	var v struct {
		// authTokens, or copilotTokens (1.0.63 and the legacy slot of
		// later versions), by "<host>:<login>".
		AuthTokens    tokens `json:"authTokens"`
		CopilotTokens tokens `json:"copilotTokens"`
		Last          *struct {
			Host  string `json:"host"`
			Login string `json:"login"`
		} `json:"lastLoggedInUser"`
	}
	if err := json.Unmarshal(stripComments(b), &v); err != nil {
		return harness.Login{}, fmt.Errorf("the host Copilot config isn't the expected JSON: %v", err)
	}
	for _, ts := range []tokens{v.AuthTokens, v.CopilotTokens} {
		if v.Last != nil && v.Last.Host == "https://github.com" {
			if t := ts[v.Last.Host+":"+v.Last.Login]; t != "" {
				return tokenLogin(string(t))
			}
		}
	}
	for _, ts := range []tokens{v.AuthTokens, v.CopilotTokens} {
		for k, t := range ts {
			if strings.HasPrefix(k, "https://github.com:") && t != "" {
				return tokenLogin(string(t))
			}
		}
	}
	return harness.Login{}, fmt.Errorf("%w: no github.com token in the host Copilot config (it keeps it in the OS store unless storeTokenPlaintext is on)", harness.ErrNoLogin)
}

// tokens are config.json's tokens by "<host>:<login>": a string
// (copilotTokens, as Copilot writes it) or {"token": …}.
type tokens map[string]token

type token string

func (t *token) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = token(s)
		return nil
	}
	var o struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return errors.New("a token that is neither a string nor {\"token\": …}")
	}
	*t = token(o.Token)
	return nil
}

// tokenRE is a GitHub token Copilot takes: OAuth (gho_), a GitHub App
// user's (ghu_) or a fine-grained one (github_pat_). It refuses classic
// tokens (ghp_).
var tokenRE = regexp.MustCompile(`^(gho_|ghu_|github_pat_)[A-Za-z0-9_]{10,}$`)

func tokenLogin(t string) (harness.Login, error) {
	t = strings.TrimSpace(t)
	if strings.HasPrefix(t, "ghp_") {
		return harness.Login{}, fmt.Errorf("%w: the host GitHub token is a classic one (ghp_), which Copilot refuses", harness.ErrNoLogin)
	}
	if !tokenRE.MatchString(t) {
		return harness.Login{}, fmt.Errorf("%w: the host Copilot login isn't a GitHub token Copilot takes (%d chars)", harness.ErrNoLogin, len(t))
	}
	return harness.Login{AccessToken: t, LoginMeta: harness.LoginMeta{TokenType: "Bearer"}}, nil
}

// stripComments drops the // comment lines Copilot writes in its JSON.
func stripComments(b []byte) []byte {
	var out [][]byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(bytes.TrimSpace(l), []byte("//")) {
			out = append(out, l)
		}
	}
	return bytes.Join(out, []byte("\n"))
}

// --- Events ---

// Copilot's hooks (camelCase payloads on stdin; a JSON answer on stdout).
// Each one becomes a neutral event:
//
//	sessionStart                   → SessionStart (at the first prompt, not at launch)
//	userPromptSubmitted            → PromptSubmitted, its prompt (delivery confirmation)
//	preToolUse                     → ToolStart
//	preMcpToolCall                 → Busy (approved: running again)
//	postToolUse                    → ToolEnd
//	postToolUseFailure             → ToolEnd with its error
//	notification permission_prompt → PermissionAsked (a dialog is up)
//	notification, other            → Question or IdleNote by its type
//	agentStop                      → TurnEnd (Interrupted or Error by its stopReason)
//	preCompact                     → Compact
//	sessionEnd                     → SessionEnd
//	subagentStart/Stop, errorOccurred → Other (errorOccurred fires for
//	    errors Copilot retries, such as a policy refresh)
//
// An Esc-Esc interrupt fires no hook: the OSC status says idle.

func (Adapter) Events() harness.Events {
	return harness.Events{
		Waits: []string{"sessionStart"},
		Hooks: HookEvents, Translate: Translate, Reply: Reply,
		Command: HookCommand,
	}
}

type hookInput struct {
	SessionID string          `json:"sessionId"`
	Source    string          `json:"source"`
	Prompt    string          `json:"prompt"`
	ToolName  string          `json:"toolName"`
	Error     json.RawMessage `json:"error"`
	Type      string          `json:"notification_type"`
	Stop      string          `json:"stopReason"`
	Reason    string          `json:"reason"`
	Trigger   string          `json:"trigger"`
	AgentID   string          `json:"agentId"`
	// Claude's names, which Copilot uses on some events.
	Event string `json:"hook_event_name"`
}

// errText is an error field as text: a string, or an object's message.
func errText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if strings.HasPrefix(s, "{") && json.Valid([]byte(s)) {
			return errText(json.RawMessage(s)) // the service's answer as it came
		}
		return s
	}
	var o struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(raw, &o) == nil {
		if m := errText(o.Message); m != "" {
			return m
		}
	}
	return string(raw)
}

// Translate turns one Copilot hook (event from the command line) into
// neutral events. Its name and input stay Copilot's own.
func Translate(event string, raw json.RawMessage) (string, json.RawMessage, []harness.Event) {
	var in hookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	if event == "" {
		return "", raw, nil
	}
	ev := harness.Event{Kind: harness.Other, Name: event, SessionID: in.SessionID, Tool: in.ToolName, Subagent: in.AgentID != ""}
	switch event {
	case "sessionStart":
		ev.Kind, ev.Source = harness.SessionStart, "startup"
		if in.Source == "resume" {
			ev.Source = "resume"
		}
	case "userPromptSubmitted":
		ev.Kind, ev.Prompt = harness.PromptSubmitted, in.Prompt
	case "preToolUse":
		ev.Kind = harness.ToolStart
	case "preMcpToolCall":
		ev.Kind = harness.Busy
	case "postToolUse":
		ev.Kind = harness.ToolEnd
	case "postToolUseFailure":
		ev.Kind, ev.Error = harness.ToolEnd, errText(in.Error)
		if ev.Error == "" {
			ev.Error = "the tool failed"
		}
	case "notification":
		switch t := in.Type; {
		case t == "permission_prompt":
			ev.Kind = harness.PermissionAsked
		case t == "idle_prompt":
			ev.Kind = harness.IdleNote
		case strings.Contains(t, "elicitation") || strings.Contains(t, "question") || strings.Contains(t, "ask"):
			ev.Kind = harness.Question
		}
	case "agentStop":
		switch r := strings.ToLower(in.Stop); {
		case strings.Contains(r, "cancel") || strings.Contains(r, "abort") || strings.Contains(r, "interrupt"):
			ev.Kind = harness.Interrupted
		case strings.Contains(r, "error"):
			ev.Kind, ev.Error = harness.Error, errText(in.Error)
		default:
			ev.Kind = harness.TurnEnd
		}
	case "preCompact":
		ev.Kind, ev.Manual = harness.Compact, in.Trigger == "manual"
	case "sessionEnd":
		ev.Kind, ev.Reason, ev.UserExit = harness.SessionEnd, in.Reason, in.Reason == "user_exit"
	case "subagentStart", "subagentStop":
		ev.Subagent = true
	case "errorOccurred":
		ev.Error = errText(in.Error)
	}
	return event, raw, []harness.Event{ev}
}

// Reply is what a Copilot hook prints: for sessionStart (and a prompt's
// userPromptSubmitted when the mesh changed) the broker's brief and the
// spec's instructions as additionalContext, which Copilot adds to the
// conversation; otherwise nothing (Copilot goes on).
func Reply(event, brief, instructions string) string {
	if event != "sessionStart" && event != "userPromptSubmitted" {
		return ""
	}
	var parts []string
	for _, m := range []string{brief, instructions} {
		if m = strings.TrimSpace(m); m != "" {
			parts = append(parts, m)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	b, err := json.Marshal(map[string]string{"additionalContext": strings.Join(parts, "\n\n")})
	if err != nil {
		return ""
	}
	return string(b)
}

// --- Status ---

func (Adapter) Status() harness.Status {
	return harness.Status{
		OSCApp:        Name,
		ReadyByStatus: true,
		QueuesFor:     20 * time.Second, // for the account's managed policy; 1.0.129 gives up on GitHub after 12 s
		BlocksAlone:   true,             // its offer of another model after a 429 fires no event; its status says blocked
		Process:       "copilot",
		Text: harness.StatusText{
			WaitingFor:      "its first status",
			UpByStatus:      "the harness is up (by its own status: Copilot fires sessionStart only with the first prompt)",
			FirstRun:        "Copilot is up but waiting for you: on this account it's usually its sign-in (/login) or a folder-trust question, answered once in its window",
			FirstRunHint:    "agentyard attach %s and finish it there; the agent is ready as soon as Copilot shows its prompt",
			ResumeHint:      "copilot --resume, which lists the sessions in the agent's Copilot home",
			Asks:            "Copilot asks before each tool use (agentyard's own tools are allowed)",
			NoLoginHint:     "sign in with copilot (or gh auth login) on the host once: agentyard reuses that login; or set auth: { copilot: { api_key: keychain:<service> } }",
			AuthBlocked:     "blocked: Copilot asks to sign in (no login in its state dir yet)",
			AuthBlockedHint: "agentyard open %s and sign in once with /login (the login is kept in its state dir)",
		},
	}
}

// --- Context ---

// ToolName is the name Copilot gives an MCP tool: <server>-<tool>.
func ToolName(tool string) string { return "agentyard-" + tool }

// toolRE finds agentyard's tool names in a brief or a description.
var toolRE = regexp.MustCompile(`\b(a2a_(?:list_peers|send_task|get_task|check_inbox|reply|cancel_task)|agentyard_[a-z_]+|canvas_(?:read|write))\b`)

// toolNames is t with agentyard's tool names as Copilot shows them.
func toolNames(t string) string { return toolRE.ReplaceAllString(t, "agentyard-$1") }

// Brief is the brief in Copilot's terms: its MCP tools are
// agentyard-<tool>.
func Brief(t string) string { return toolNames(t) }

// Instructions are the MCP server instructions for Copilot (which shows
// them only when told to; the brief says the same).
const Instructions = `agentyard links you to peer agents, each working in its own project in its own sandbox. ` +
	`Delegate changes in a peer's project with agentyard-a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call agentyard-a2a_reply once.`

// sendTaskWait replaces the backgrounding sentence of a2a_send_task's
// wait paragraph: Copilot keeps the call open while agentyard reports
// progress, up to the call's timeout.
const sendTaskWait = "The call stays open until the reply comes or its timeout passes (Copilot keeps it open while agentyard reports progress): " +
	"don't poll and don't send the task again."

// Tool adapts one tool description to Copilot: no Claude Code background
// tasks, and the tool names Copilot shows.
func Tool(name, d string, schema []byte) (string, []byte) {
	if a := strings.Index(d, "If the peer takes longer than about 2 minutes"); a >= 0 {
		if e := strings.Index(d[a:], "\n\n"); e >= 0 {
			d = d[:a] + sendTaskWait + d[a+e:]
		}
	}
	d = strings.ReplaceAll(d, "(Esc, stopping the background task, the timeout)", "(Esc Esc, the timeout)")
	d = strings.ReplaceAll(d, " Never Claude Code's background task id.", "")
	d = strings.ReplaceAll(d, ", or stopping Claude Code's background task for it,", "")
	if a := strings.Index(d, "Claude Code's own background task ids"); a >= 0 {
		if e := strings.Index(d[a:], "With no task_id"); e >= 0 {
			d = d[:a] + d[a+e:]
		}
	}
	schema = bytes.ReplaceAll(schema, []byte(" Never Claude Code's background task id."), nil)
	return toolNames(d), []byte(toolNames(string(schema)))
}

func (Adapter) Context() harness.Context {
	return harness.Context{
		Brief:           Brief,
		ToolName:        ToolName,
		Tools:           Tool,
		MCPInstructions: Instructions,
		ProjectMCP:      ProjectMCP,
		// Ctrl-C twice on an empty prompt quits Copilot, and Ctrl-D does;
		// Esc Esc within half a second interrupts its turn.
		NeverKeys: []string{"\x03", "\x04"},
		Interrupt: "\x1b\x1b",
	}
}

// ProjectMCP are the project's own MCP files Copilot reads in a trusted
// folder (agentyard trusts the workdir): .mcp.json and .github/mcp.json.
var ProjectMCP = []harness.MCPFile{
	{Rel: ".mcp.json", Parse: parseMCP},
	{Rel: ".github/mcp.json", Parse: parseMCP},
}

func parseMCP(b []byte) ([]harness.MCPServer, error) { return harness.ParseMCPServers(b, "url") }

// --- UI ---

func (Adapter) UI() harness.UI {
	return harness.UI{SandboxLogin: true, ProjectSettings: ".github/copilot/settings.json"}
}

// answers passes AnswerHost's Copilot paths through to GitHub.
func answers() []harness.Answer {
	var out []harness.Answer
	for _, p := range Paths {
		out = append(out, harness.Answer{Host: AnswerHost, Path: p, Serve: ServeGitHub})
	}
	return out
}
