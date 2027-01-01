package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Isolations, as mesh.yaml spells them (config.Isolation*).
const (
	IsolationVM        = "vm"
	IsolationGVisor    = "gvisor"
	IsolationContainer = "devcontainer"
	IsolationNone      = "none"
)

// Permission modes, as mesh.yaml spells them (config.Perm*).
const (
	PermSkip    = "skip"
	PermAuto    = "auto"
	PermDefault = "default"
	PermAllow   = "allow"
)

// Auth modes (spec.Auth*).
const (
	AuthReuse  = "reuse"
	AuthAPIKey = "api_key"
	AuthLogin  = "login"
	// AuthHost is an unisolated agent's: the account's own harness.
	AuthHost = "host"
)

// Envelope is the placeholder for the first prompt, the last argument of
// a launch. The broker replaces it with the message's envelope, or drops
// it (and the prompt flag before it) when there's no message.
const Envelope = "<envelope>"

// --- Info ---

// Info is what a harness is.
type Info struct {
	Name   string // the spec's harness: lower case, one word
	Label  string // its product name, in lists and titles
	Short  string // its name in a sentence ("the host … login")
	Binary string // the command it runs as
	Detail string // one line for the harness picker
	Vendor string // whose it is, for hints
	// Rank orders the registry: the lowest is the default harness.
	Rank int
	// Version is the one agentyard is built with, which agents get until
	// a newer one has passed its checks on their machine;
	// MinVersion the oldest agentyard runs ("": any).
	Version, MinVersion string
	// Artifacts are its pinned downloads by version, then "os/arch".
	Artifacts map[string]map[string]Artifact
	// Models are what the app offers; the first is its own default.
	Models []Model
	// ListModels asks the harness itself which models it can use (nil:
	// it can't say, and Models are the answer).
	ListModels *ModelLister
	// Newest asks the publisher for the newest version out and its builds'
	// checksums (nil: only the built-in version is ever used).
	Newest func(ctx context.Context, get Fetch) (Release, error)
	// Release asks the publisher for one version, which the user chose (nil:
	// only those that were the newest here once can be).
	Release func(ctx context.Context, get Fetch, version string) (Release, error)
	// Check is how agentyard tries a version of it before agents use it.
	Check Check
	// Isolations it runs in (IsolationVM, …); HostOS are the operating
	// systems it runs on unisolated.
	Isolations []string
	HostOS     []string
	// ModelHint is a model id the CLI gives as an example.
	ModelHint string
	// PromptFlag, if any, goes right before the first prompt on its
	// command line ("-i").
	PromptFlag string
	// HomeVars are the variables that move its config home, which an agent
	// that's Input.Apart mustn't get from the account's shell.
	HomeVars []string
	// Tokens are the strings only its adapter may name (its name, binary,
	// config variables, API hosts, …): the no-names test looks for them
	// everywhere else.
	Tokens []string
	// Skills are the folders that the user's own copy of it reads skills
	// from, for `agentyard skills`.
	Skills []SkillFolder
	// AddMCP is the command line with which the user's own copy of it gets
	// agentyard's MCP server (`agentyard mcp`; "": not known).
	AddMCP string
	// Permissions says what each of mesh.yaml's permission modes makes
	// the harness do (`agentyard spec` shows it; PLAN.md §2.2's table).
	Permissions PermissionText
}

// SkillFolder is a folder coding agents read skills from: <Dir>/skills, in the
// user's home and in a project. Several harnesses may name the same one.
type SkillFolder struct {
	ID  string // its name on a command line
	Who string // who reads it, as the user knows them
	Dir string // slash-separated, under the home or the project (".agents")
	// DirVar is a variable that names another folder in place of Dir in the
	// user's home.
	DirVar string
	// Signs are folders in the user's home, besides Dir, that are there when
	// Who is installed.
	Signs []string
	// WhenNamed: a project gets a skill there only when the folder is named.
	WhenNamed bool
}

// Check is what trying a version of a harness takes that differs by harness
// (internal/selfcheck): it runs as an unisolated agent does, in a home of
// its own, and a stand-in plays its provider.
type Check struct {
	Key   string // a made-up API key of the shape it expects
	Model string // the agent's model ("": its own default)
	// Seed are files that somebody who has used it before has in their
	// home, by path, once they trust the folder project: what it asks once
	// of a new user isn't a fault.
	Seed func(project string) map[string]string
	// The stand-in (mockmodel/front) plays the harness's Auth.SwapHosts, and
	// Hosts: what else it asks, where one that starts with a dot is every
	// name under it. Models are those it offers there.
	Hosts, Models []string
	// Args go with every tool call the stand-in's model makes, for a harness
	// whose models always give them.
	Args map[string]string
	// Answer is what its service says to a request on one of those hosts that
	// isn't a question to a model (nil: nothing of its own).
	Answer func(q CheckRequest) *CheckAnswer
}

// CheckRequest is a request to the stand-in, with no login in it: Signed says
// whether it came with one that's good there. Headers are by their names in
// small letters.
type CheckRequest struct {
	Method, Host, Path string
	Signed             bool
	Headers            map[string]string
}

// CheckAnswer is an answer of the stand-in's, JSON unless Headers say another.
type CheckAnswer struct {
	Status  int // 0: 200
	Body    string
	Headers map[string]string
}

// PermissionText is what each permission mode means for one harness, a
// sentence each. Default is the same everywhere, as far as it can be:
// it asks before running a shell command or editing a file, and reads
// without asking; Allow is Default with the spec's allow list taking
// those rules' place; Auto is the harness's own mode that asks least without
// being Skip, where a model judges what's risky if it has one; Skip asks for
// nothing. A script that doesn't say what Auto is takes it for Default.
type PermissionText struct {
	Default, Allow, Auto, Skip string
}

// Of is the sentence for mode ("" for a mode it doesn't know).
func (p PermissionText) Of(mode string) string {
	switch mode {
	case PermDefault:
		return p.Default
	case PermAllow:
		return p.Allow
	case PermAuto:
		return cmp.Or(p.Auto, p.Default)
	case PermSkip:
		return p.Skip
	}
	return ""
}

// Artifact is one pinned download.
type Artifact struct {
	URL  string
	Name string // its file name
	Sum  string // its publisher's SHA-256, or SHA-512, in hex
}

// Model is one choice of model.
type Model struct {
	ID     string // "" is the harness's own default
	Label  string
	Detail string
}

// ModelLister is how a harness says which models it can use: its binary
// run as the user, with their own config and login (so what it lists is
// what a login reused from them gives), and how to read what it prints.
// It's asked only when the user asks, and never caches: a login made
// since shows at the next ask.
type ModelLister struct {
	// Args are the binary's arguments that print its models and exit,
	// with nothing to answer and no service of the user's started.
	Args []string
	// Parse reads its output (stdout) into models, without the harness's
	// own default (the app offers that first).
	Parse func(out []byte) ([]Model, error)
}

// --- Install ---

// InstallInput is what an install depends on.
type InstallInput struct {
	Version string
	Arch    string // the guest's GOARCH
}

// Install says how the harness gets into a sandbox or onto a host.
type Install struct {
	// Layer is its tool layer for sandboxes.
	Layer *Layer
	// Packages are Debian packages that it needs beside its layer: part of
	// its agents' template.
	Packages []string
	// Host installs it on a host for unisolated agents (setup).
	Host *HostInstall
}

// Layer is a tool layer's recipe (internal/layer): sh run as root with $L
// the empty folder to fill and $ARCH the guest's GOARCH.
type Layer struct {
	Title   string
	Version string // a regexp an exact version matches
	// Known says which of those have a layer (nil: all).
	Known func(version string) bool
	Fill  func(version, arch string) string
	Bin   []string
	Hosts []string
}

// HostInstall is setup's install of the harness for agents that run on
// the host (isolation: none).
type HostInstall struct {
	Version string // the version setup installs when it isn't there
	// Script and WinScript install it as the user (sh with $1 the
	// version; PowerShell); Via names the installer in messages.
	Script, WinScript string
	Via, WinVia       string
	// Own is where the user's own installer of it puts it, under their
	// home, beside the PATH ("": only the PATH says).
	Own string
	// Local is where the install puts the binary: under InstallDir, in the
	// home folder the scripts run with (config.InstallHome).
	Local string
	// Link is how setup names it in runtime/bin.
	Link string
	// Probe are arguments a binary of it must take (exit 0) to be used:
	// one the user has already that fails them is replaced by the pinned
	// install (nil: any that runs --version).
	Probe []string
	// SameLine: agentyard depends on this version's release line (a hook
	// trust hash, config keys or a plugin API that may be another on the
	// next), so a binary of the user's own on a newer major.minor than
	// Version isn't used until agentyard's version, which is tried first
	// (internal/versions), is of that line too. Otherwise one at least as new
	// as Version is.
	SameLine bool
	// SignIn is what setup says about signing in once it has installed
	// it ("": log in once in an agent's window).
	SignIn string
	// Shares is what an agent running the user's own binary shares with
	// them ("its login and settings"; "": only its login, each agent
	// keeping its own settings and history).
	Shares string
	// Download is where the install downloads its package to, a glob
	// under the same folder ("": not known, as with an installer that
	// picks its own place): setup counts the bytes landing there, so the
	// install shows how far its download is.
	Download string
	// Package is the URL of the package it downloads on a platform
	// (GOOS/GOARCH; "" for none): setup asks the server for its size, so
	// the count has a total.
	Package func(platform string) string
}

// PackageURL is Package for an adapter's pinned artifacts.
func PackageURL(artifact func(version, platform string) (Artifact, bool), version string) func(string) string {
	return func(platform string) string {
		a, _ := artifact(version, platform)
		return a.URL
	}
}

// --- Configure ---

// Input is everything a plan knows that a harness's config depends on.
type Input struct {
	Name    string // the agent's name: per-agent files are named after it
	Address string
	Home    string // the agentyard home
	// StateDir is the agent's state dir on the host; GuestState where the
	// harness sees it (/state in a sandbox, StateDir unisolated).
	StateDir, GuestState string
	// Workdir is where the harness works: /workspace (or an
	// orchestrator's home) in a sandbox, the project folder unisolated.
	Workdir  string
	Project  string // the project's folder on the host
	UserHome string
	// Isolation is one of the Isolation* constants; Sandbox names it in
	// sentences ("a dev container").
	Isolation, Sandbox string
	OS                 string // the host's GOOS
	Version            string // the harness version
	Model              string
	Permissions        Permissions
	Session            string // resume or fresh
	Instructions       string
	// Agentyard is agentyard's own MCP server; MCP the spec's.
	Agentyard MCPServer
	MCP       []MCPServer
	// HookExe names agentyard in a hook command line (shell-quoted).
	HookExe string
	// HostBinary is the harness binary setup linked for unisolated agents
	// ("" when there's none: the bare binary name).
	HostBinary string
	// UnopenedProxy is the proxy for traffic that must not be opened
	// (Auth.Unopened). "" with no isolation: it's the launch's HTTPS_PROXY
	// with UnopenedUser as the user, where agentyard set one.
	UnopenedProxy string
	// Apart, with no isolation: the account isn't the user's own but
	// someone else's, or shared (config.Space). The harness gets a config
	// home of the agent's own, with none of the account's login, settings,
	// hooks, MCP servers or history, and leaves none of its own there.
	Apart bool
	// ToolsHome is the folder the unisolated harness was installed
	// under (HostInstall): UserHome, unless Apart.
	ToolsHome string
	// HasConversation: the state dir holds a conversation (spec's
	// HasConversation), so session: resume continues it.
	HasConversation bool
	Auth            AuthInput
}

// Permissions is the spec's permission policy.
type Permissions struct {
	Mode  string // PermSkip, PermAuto, PermDefault or PermAllow
	Allow []string
}

// MCPServer is one MCP server: a command, or a URL.
type MCPServer struct {
	Name    string
	Command []string
	URL     string
	Env     map[string]string
}

// AuthInput is the spec's auth for the harness.
type AuthInput struct {
	Mode    string // AuthReuse, AuthAPIKey or AuthLogin
	Default bool   // mesh.yaml names no mode, so the harness's default applies
	Forward bool   // a login forwarded from the machine you work on
	APIKey  string // the key's reference ("keychain:…"), for messages
	// OwnLogin: this account has a login of the harness's own
	// (unisolated agents use it).
	OwnLogin bool
	// HostLogin says whether the host has a fresh login of this harness
	// (asked only when a default needs it).
	HostLogin func() bool
	// HostMeta is the non-secret part of the host login agentyard last
	// projected for this harness (ok false: none known; nil: not asked),
	// for a plan's warnings.
	HostMeta func() (m LoginMeta, ok bool)
	// HostLogins lists the non-secret part of every login the host's
	// harness keeps, for a harness with one per account or provider
	// (HostLogin.Accounts): what its Configure picks the agent's from
	// (AuthMethod names the account). err says why the list couldn't be
	// read (a locked database), distinct from an empty list; nil: not
	// known here.
	HostLogins func() ([]LoginMeta, error)
	// Endpoint is the API endpoint auth.<harness>.endpoint names ("":
	// the harness's own default or lookup), checked by Auth.Endpoint.
	Endpoint string
}

// Config is the plan for one start.
type Config struct {
	Home  Home
	Files []File
	// Env is the sandbox environment the harness needs, set at create
	// after agentyard's own.
	Env    []string
	Launch Launch
	// Credentials are its secret bindings: placeholders in the sandbox.
	Credentials []Credential
	Egress      []string // hosts it needs, ahead of the spec's
	// AuthMode and AuthNote are the auth it gets and why, when that isn't
	// the spec's own.
	AuthMode, AuthNote string
	// HostUnset are variables an unisolated agent's launch unsets.
	HostUnset []string
	// Continues: the launch continues the last conversation.
	Continues bool
	// Warnings are what the plan should tell the user before a start
	// fails for it (`agentyard spec`, the app's agent settings).
	Warnings []string
}

// Home is where the harness keeps its config: Host on the host, Guest in
// the sandbox, and Env the variable that points it there ("" when the
// install links it instead).
type Home struct {
	Host, Guest string
	Env         string
}

// File is one file rendered before a start. Rel is its path under the
// config home; Merge says how it joins what's there.
type File struct {
	Path    string
	Rel     string
	Purpose string
	Content string
	Merge   string
}

// Merge rules.
const (
	MergeReplace = "replace" // written as rendered
	MergeKeys    = "keys"    // agentyard's keys replace those in the file; the rest stays
	MergeLogin   = "login"   // the placeholder login, written at spawn
	MergeOwned   = "owned"   // agentyard's own file: removed when no longer rendered
	// MergeTop: agentyard's top-level keys replace the file's, the rest
	// stays, also where no adapter merges (an unisolated agent's files).
	MergeTop = "top"
	// MergeDeep is MergeTop for objects within objects, too: only the
	// values the file names are replaced.
	MergeDeep = "deep"
)

// Launch is the harness command line.
type Launch struct {
	// Argv ends with Envelope (after PromptFlag, when it takes one).
	Argv []string
	// Continue is what continues the last conversation, appended to
	// Argv (before the envelope).
	Continue []string
	// PromptFlag goes right before the envelope: no envelope, no flag.
	PromptFlag string
	// Keep are the variables a login shell may not change for it.
	Keep []string
	// Reopen is how the launch takes up the conversation at c when Continue
	// can't, or would find another (nil: Continue always does): first, a
	// command run right before the harness (none: nil), and args, in
	// Continue's place (none: Continue does, after first). c is what hooks
	// said, so an agent may have made it up: only what's checked goes on a
	// command line.
	Reopen func(c Conversation) (first, args []string)
	// Shared: Continue looks where other agents of this harness in the same
	// folder keep theirs too, so one that isn't alone there goes by Reopen.
	Shared bool
}

// Conversation is where an agent's conversation is, as its hooks last said.
type Conversation struct {
	Session string `json:"session,omitempty"` // its window's
	// Moved is the background session it goes on in now, and Job that one's
	// own name ("": it's in the window).
	Moved string `json:"moved,omitempty"`
	Job   string `json:"job,omitempty"`
}

// ID is the session it's in.
func (c Conversation) ID() string { return cmp.Or(c.Moved, c.Session) }

// Hear follows the conversation through one event. A background session is
// it only when it was moved there: a harness can keep others.
func (c *Conversation) Hear(e Event) {
	switch {
	case e.Subagent || e.SessionID == "" || e.Kind != SessionStart && e.Kind != PromptSubmitted:
	case !e.Detached:
		*c = Conversation{Session: e.SessionID}
	case e.MovedFrom != "" && (c.Session == "" || e.MovedFrom == c.Session || e.MovedFrom == c.Moved):
		*c = Conversation{Session: e.MovedFrom, Moved: e.SessionID, Job: e.Job}
	case e.Job != "" && e.Job == c.Job: // cleared there, say
		c.Moved = e.SessionID
	case c.Session == "" && e.Kind == PromptSubmitted: // it moved before anyone listened
		*c = Conversation{Moved: e.SessionID, Job: e.Job}
	}
}

// Fill is a launch's command line argv (the plan's, whatever wraps the
// harness: a sandbox exec, agentyard's guest launch) for one start: the
// envelope replaces Envelope, or goes with the prompt flag before it when
// there's no message, and cont continues the last conversation (Continue
// before the prompt, where argv doesn't already hold it).
func (l Launch) Fill(argv []string, envelope string, cont bool) []string {
	out := slices.Clone(argv)
	flag := ""
	if n := len(out); n > 0 && out[n-1] == Envelope {
		out = out[:n-1]
		if n > 1 && l.PromptFlag != "" && out[n-2] == l.PromptFlag {
			flag, out = out[n-2], out[:n-2]
		}
	}
	if cont && !l.Continues(out) {
		out = append(out, l.Continue...)
	}
	if envelope != "" {
		if flag != "" {
			out = append(out, flag)
		}
		out = append(out, envelope)
	}
	return out
}

// Fresh is argv starting a new conversation: Continue taken out.
func (l Launch) Fresh(argv []string) []string {
	if i := l.at(argv); i >= 0 {
		return slices.Delete(slices.Clone(argv), i, i+len(l.Continue))
	}
	return argv
}

// Resume is argv with args in Continue's place.
func (l Launch) Resume(argv, args []string) []string {
	if i := l.at(argv); i >= 0 {
		return slices.Replace(slices.Clone(argv), i, i+len(l.Continue), args...)
	}
	return argv
}

// Continues reports whether argv continues the last conversation (holds
// Continue).
func (l Launch) Continues(argv []string) bool { return l.at(argv) >= 0 }

// ContinueText is how the continuing launch is named in sentences ("with
// --continue").
func (l Launch) ContinueText() string { return strings.Join(l.Continue, " ") }

// at is where Continue starts in argv (-1: not there, or no Continue).
func (l Launch) at(argv []string) int {
	n := len(l.Continue)
	if n == 0 {
		return -1
	}
	for i := 0; i+n <= len(argv); i++ {
		if slices.Equal(argv[i:i+n], l.Continue) {
			return i
		}
	}
	return -1
}

// Credential is one secret binding (§6).
type Credential struct {
	Env     string
	Binding string // the --credential binding's name
	Hosts   []string
	Source  string
	File    string
	InVM    string
	// Prefix starts the placeholder, so it looks like the real thing to a
	// harness that checks.
	Prefix string
	// InEnvFile: a container's env file carries its placeholder (it isn't
	// rendered into a config file instead).
	InEnvFile bool
	// HostLogin: it holds the reused host login of the harness (creds
	// projects it); otherwise it's an API key.
	HostLogin bool
	// Header, in a VM, has smolvm set this request header to the whole
	// of a file creds writes beside File (HeaderFormat, %s the secret) on
	// every request to Hosts, whatever the harness sends: for a harness
	// that wants a placeholder shaped like its token (smolvm's have no
	// prefix), which then holds a fake of its own.
	Header, HeaderFormat string
	// Paths limits the secret, on a host named here, to these paths and
	// what's under them (the daemon's swap proxy refuses a placeholder
	// sent elsewhere on that host). A host not named here: any path.
	// smolvm's swap can't limit paths: in a VM the plan warns instead.
	Paths map[string][]string
	// Account names which of the harness's host logins it holds, for a
	// harness that keeps one per account or provider (HostLogin.Accounts):
	// creds projects that account's login into a token file of its own
	// (<Token>.<Account>), so agents on one machine may each reuse a
	// different one. "": the harness's one host login.
	Account string
	// Extra: another of the host's logins, beside the one the agent's model
	// needs, for a harness that holds several at once: a start goes on
	// without it.
	Extra bool
	// Login is which of the host's logins it is ("OpenRouter API key"), and
	// Rev changes when the host has another one in its place: a running
	// agent's harness then gets that one (HostLogin.Relogin). Neither holds
	// anything of the secret.
	Login, Rev string
	// Answered, in a VM: the daemon answers the harness's GuestAnswers
	// with it.
	Answered bool
}

// --- Render ---

// Dir is the harness's config home as Render writes it: every path is
// relative and stays inside (a guest-planted symlink is never followed),
// and every write is atomic and private.
type Dir interface {
	// Read reads a regular file; ok is false when there's none.
	Read(rel string) (b []byte, ok bool, err error)
	// Write writes a file, making its folders (replacing a non-folder in
	// the way).
	Write(rel string, b []byte) error
	// Remove removes a file; a missing one is no error.
	Remove(rel string) error
	Rename(from, to string) error
	// MkdirAll makes a folder path, replacing a non-folder in the way (a
	// guest-planted symlink or file).
	MkdirAll(rel string) error
}

// RenderInput is what Render needs at spawn.
type RenderInput struct {
	AuthMode    string
	Credentials int
	Workdir     string
	// Placeholder reads the credential placeholder (from the VM, or the
	// swap proxy's).
	Placeholder func() (string, error)
	// Login reads the projected host login's non-secret fields.
	Login func() (LoginMeta, error)
	// Logins are the reused host logins the agent has now, in the order of
	// the plan's credentials, for a harness that holds several at once. One
	// that couldn't be had (Credential.Extra) isn't among them.
	Logins func() ([]ReusedLogin, error)
	Now    time.Time
}

// ReusedLogin is one host login an agent reuses: its account
// (Credential.Account), its placeholder and its non-secret fields.
type ReusedLogin struct {
	Account, Placeholder string
	Meta                 LoginMeta
}

// LoginMeta is the non-secret part of a host login, in the field names of
// the harnesses' own records. Times are epoch milliseconds.
type LoginMeta struct {
	ExpiresAt              int64    `json:"expiresAt,omitempty"`
	RefreshTokenExpiresAt  int64    `json:"refreshTokenExpiresAt,omitempty"`
	Scopes                 []string `json:"scopes,omitempty"`
	SubscriptionType       string   `json:"subscriptionType,omitempty"`
	SubscriptionTypeSource string   `json:"subscriptionTypeSource,omitempty"`
	RateLimitTier          string   `json:"rateLimitTier,omitempty"`
	// How the login was made and whose it is.
	AuthMethod string `json:"auth_method,omitempty"`
	TokenType  string `json:"token_type,omitempty"`
	Email      string `json:"id_token_email,omitempty"`
	// The account and user a login is for, where the harness sends them
	// along (non-secret ids, not credentials).
	AccountID string `json:"account_id,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	// Via says where a login came from when it isn't this machine's own:
	// "prashants-mac" for one forwarded over the link (agentyard's own).
	Via string `json:"agentyard_via,omitempty"`
	// API is the account's own API endpoint, for a harness whose service
	// has one per account (HostLogin.Lookup finds it on the host).
	API string `json:"agentyard_api,omitempty"`
	// Kind is what the reused login is (KindOAuth, KindAPIKey,
	// KindBearer): how the agent's harness must send its placeholder.
	Kind string `json:"agentyard_kind,omitempty"`
	// From says where on the host it was found, for Activity and status
	// ("X_API_KEY in your login shell"): never any of its value.
	From string `json:"agentyard_from,omitempty"`
	// Env is the variable it came from, when the user's environment holds
	// it (the harness then doesn't read it from a store of its own).
	Env string `json:"agentyard_env,omitempty"`
	// Item is the macOS Keychain item it's in, by service.
	Item string `json:"agentyard_item,omitempty"`
	// Fields are other non-secret fields of the login that the agent's
	// own copy needs, as its adapter picks them (a sign-in's method
	// and metadata): never a token, a key or a refresh token.
	Fields map[string]any `json:"agentyard_fields,omitempty"`
}

// unusable is the field that says why agents can't use a login that's in
// the host's list (HostLogin.Accounts).
const unusable = "unusable"

// Unusable is why agents can't use the login ("": they can).
func (m LoginMeta) Unusable() string { s, _ := m.Fields[unusable].(string); return s }

// SetUnusable says why agents can't use the login.
func (m *LoginMeta) SetUnusable(why string) {
	if m.Fields == nil {
		m.Fields = map[string]any{}
	}
	m.Fields[unusable] = why
}

// Login kinds (LoginMeta.Kind).
const (
	KindOAuth  = ""        // a sign-in's access token, as the harness keeps its login
	KindAPIKey = "api_key" // a static API key, sent as the harness sends keys
	KindBearer = "bearer"  // a static bearer token (a long-lived or a gateway's)
)

// KindText names a login kind in sentences.
func KindText(kind string) string {
	switch kind {
	case KindAPIKey:
		return "API key"
	case KindBearer:
		return "bearer token"
	}
	return "sign-in"
}

// Expires is when the access token expires (zero if unknown).
func (m LoginMeta) Expires() time.Time { return msTime(m.ExpiresAt) }

// LoginEnds is the login's hard end, when the host must log in again
// (zero if unknown).
func (m LoginMeta) LoginEnds() time.Time { return msTime(m.RefreshTokenExpiresAt) }

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// --- Auth ---

// Auth is how the harness authenticates.
type Auth struct {
	Modes   []string
	Default string
	// SwapHosts are every host one of its credentials may be swapped in
	// for (the swap proxy's CA is constrained to them).
	SwapHosts []string
	// Host is where the host keeps the harness's own login; nil when it
	// can't be reused.
	Host *HostLogin
	// KeyHint is the API-key hint in the app ("keychain:my-key").
	KeyHint string
	// KeyFile is the suffix of an agent's API key file in the secrets
	// folder (secrets/<agent><KeyFile>).
	KeyFile string
	// Pick is the auth mode an agent gets (and why, when it was a
	// default), from its spec's and its state dir; nil: the spec's.
	Pick func(in AuthInput, stateDir string) (mode, note string)
	// Answers are requests the daemon's swap proxy answers itself for
	// agents it serves (a dev container, gVisor, none), so the harness's
	// credential never goes there as it is.
	Answers []Answer
	// GuestAnswers are the requests the daemon answers for an agent in a
	// VM, whose traffic smolvm carries, not the swap proxy: the harness is
	// pointed at GuestAnswerURL, on the VM's own loopback, and the daemon's
	// relay into the VM brings them here. Served only to a VM whose agent
	// has a credential marked Answered, with that credential; Host is
	// what the harness would have asked. Anything else there is refused.
	GuestAnswers []Answer
	// Unopened are hosts some of the harness's own traffic must reach with
	// its TLS unopened (a service that refuses a request otherwise): it asks
	// for that per connection (Input.UnopenedProxy), and no credential is
	// swapped in there, so it must send none. The rest of its traffic to
	// the same host goes the usual way.
	Unopened []string
	// Endpoint checks an API endpoint auth.<harness>.endpoint names (a
	// plan's own, where the harness can't look it up itself); nil: the
	// harness takes none.
	Endpoint func(url string) error
}

// UnopenedUser is the user name that asks agentyard's proxy for a tunnel
// it doesn't open (Auth.Unopened).
const UnopenedUser = "agentyard-unopened"

// GuestAnswerAddr is where a VM's relay listens, on the VM's loopback, for
// what the daemon answers (Auth.GuestAnswers); GuestAnswerURL is its URL.
const (
	GuestAnswerAddr = "127.0.0.1:47392"
	GuestAnswerURL  = "http://" + GuestAnswerAddr
)

// Answer is one host and path (and everything under it) the swap proxy
// answers itself, for requests carrying a placeholder of this harness's
// credentials; any other request there goes on untouched.
type Answer struct {
	Host, Path string
	// Serve answers r, which still holds the placeholder; secret is the
	// credential the placeholder stands for, read on the host, and client
	// reaches the internet directly (not through any proxy).
	Serve func(w http.ResponseWriter, r *http.Request, secret []byte, client *http.Client)
}

// HostLogin is the host's own login of a harness, which agents reuse.
type HostLogin struct {
	// Token is the projected access token's file name under
	// <home>/secrets (its non-secret fields go beside it, .meta.json).
	Token string
	// Keychain is the macOS Keychain item holding it.
	Keychain Keychain
	// File is the login's file under the user's home where there's no
	// Keychain (Linux, Windows): "" when it has none.
	File string
	// EnvFile names a variable that points at a login file someone else
	// keeps fresh (dev and tests).
	EnvFile string
	// Parse reads a login (the Keychain value or File's contents), never
	// decoding a refresh token.
	Parse func(b []byte) (Login, error)
	// ParseDev reads EnvFile's file at path ("" for Parse on its bytes).
	ParseDev func(path string) (Login, error)
	// ReadPath reads File itself, at path, when it isn't a file Parse can
	// take as bytes (a database the harness keeps its logins in): nil for
	// Parse on its bytes. A harness with no Keychain item reads File on
	// macOS too.
	ReadPath func(path string) (Login, error)
	// Margin is how long before expiry a refresher looks for a newer
	// token (0: the default); Fresh how much life a token needs to count
	// as a fresh login for a default (0: no default depends on it).
	Margin, Fresh time.Duration
	// Text is what users read about it.
	Text LoginText
	// Detail is added to the progress detail of a reused login.
	Detail map[string]any
	// RefreshFor are the auth modes whose agents keep the daemon's
	// refresh loop of this login running.
	RefreshFor []string
	// Renew is a host command (argv; [0] the harness's binary, found on
	// the PATH) that refreshes File's login in place under the harness's
	// own lock, run before File is read near the token's expiry; nil:
	// none (only the user's own use of the harness refreshes it). Its
	// output is discarded, and a failure only means the login is read as
	// it is.
	Renew []string
	// Command is a host command whose output is the login (Parse reads
	// it), tried when the Keychain item or File has none.
	Command []string
	// Lookup asks the harness's service about a login, on the host with
	// the real token, when it's projected; the non-secret fields it
	// returns are kept with the login's (nil: none). A failed lookup
	// leaves the login as it is.
	Lookup func(ctx context.Context, token string) (LoginMeta, error)
	// Find, when set, is the login the host harness itself would use, in
	// its own precedence: every kind it has (a sign-in, an API key it
	// keeps, one the user's environment exports for it, a key helper
	// it runs), wherever it keeps them on each OS. It replaces Keychain,
	// File and Command (EnvFile still overrides it). A backend agentyard
	// can't swap a credential for is an error saying so, and what to use
	// instead; none at all wraps ErrNoLogin.
	Find func(ctx context.Context, h HostEnv) (Login, error)
	// EnvKeys are the variables the harness reads a credential from: an
	// unisolated agent's login shell may not set them (Launch.Keep), so
	// one the user exports is reused through the swap proxy instead.
	EnvKeys []string
	// BackendKeys are variables that put the harness on a backend it
	// authenticates itself (a cloud provider's): an unisolated agent with
	// one set in the user's environment uses its own login.
	BackendKeys []string
	// Accounts lists the non-secret part of every login File holds, for a
	// harness that keeps one per account or provider, each named by its AuthMethod; nil: File holds one login.
	// A store it can't read (locked, unreadable) is an error saying so,
	// never an empty list.
	Accounts func(path string) ([]LoginMeta, error)
	// ReadAccount reads one account's login from File (or EnvFile's file)
	// at path: the one a Credential.Account names. Required with
	// Accounts. Like Parse, it never decodes a refresh token.
	ReadAccount func(path, account string) (Login, error)
	// Describe says which host login an agent reuses, from its non-secret
	// fields ("reusing the host X's sign-in to Y"), for
	// the start's progress and status; nil: Text.Reusing. Never a secret.
	Describe func(m LoginMeta) string
	// Relogin gives a running agent's harness the host logins as they are
	// now (RenderInput.Logins), in a file it looks at by itself; nil: it
	// gets them at its next start.
	Relogin func(d Dir, in RenderInput) error
	// SignIn is how the user makes this login with the harness's own
	// program (nil: agentyard can't run it).
	SignIn func(h HostEnv) SignIn
	// InAgent is a login made in one agent's own window instead, under an
	// isolation on a host OS.
	InAgent func(isolation, goos string) AgentSignIn
	// InApart is InAgent for an unisolated agent that's Input.Apart (nil:
	// the same).
	InApart func(goos string) AgentSignIn
	// Outside is what such an agent's harness keeps outside its state dir
	// once it's signed in in its window, as the commands that delete it
	// (each may fail: it isn't there). nil: nothing.
	Outside func(stateDir, goos string) [][]string
	// Refused reports whether text, a failed launch's window, says that the
	// login was refused (nil: it never ends for that).
	Refused func(text string) bool
	// Own reports whether an agent's state dir holds a login made in its
	// window (nil: this harness keeps none there).
	Own func(stateDir string) bool
	// Optional begins the names of the models that may need no login at all
	// ("provider/"); an agent whose model isn't set then needs none either.
	// With no login for such an agent, Configure plans AuthLogin with no
	// credential: it starts signed out, and nothing is asked first, unless
	// the harness (Info.ListModels) says that the model isn't one it can use
	// as it is. nil: every model needs one.
	Optional []string
}

// NoLogin reports whether an agent on model ("": not set) may need no login.
func (h *HostLogin) NoLogin(model string) bool { return OptionalFor(h.Optional, model) }

// OptionalFor is NoLogin, from HostLogin.Optional as another machine told it.
func OptionalFor(optional []string, model string) bool {
	return len(optional) > 0 && (model == "" || slices.ContainsFunc(optional, func(p string) bool { return strings.HasPrefix(model, p) }))
}

// EnvPlace is where the user's variables are on goos (HostEnv.Getenv), for
// "X in …": Windows stores them, with no login shell to set them up.
func EnvPlace(goos string) string {
	if goos == "windows" {
		return "your environment variables"
	}
	return "your login shell"
}

// HostEnv is the host as a HostLogin.Find reads it: the user's own
// account, never an agent's sandbox. Nothing it returns is logged.
type HostEnv interface {
	// GOOS is the host's operating system.
	GOOS() string
	// Home is the user's home directory.
	Home() string
	// Getenv is a variable of the user's environment as it is now: their
	// login shell's, or on Windows, which has none, what a new program
	// would get.
	Getenv(key string) string
	// ReadFile reads a file: an absolute path, or one under Home
	// (slash-separated). A missing file is an fs.ErrNotExist error.
	ReadFile(path string) ([]byte, error)
	// Secret reads an item of the OS credential store: the macOS
	// Keychain, Windows Credential Manager or the Secret Service.
	Secret(ctx context.Context, item SecretItem) ([]byte, error)
	// Shell runs a command line the user set up for the harness (a key
	// helper) as the harness would, in the user's shell, and returns what
	// it printed.
	Shell(ctx context.Context, line string) ([]byte, error)
}

// SecretItem is one item in each OS's credential store, as the harness's
// keyring library names it there.
type SecretItem struct {
	// Service and Account name it in the macOS Keychain ("" Account: any).
	Service, Account string
	// Attrs are its Secret Service attributes (Linux), key then value.
	Attrs []string
	// Target is its Windows Credential Manager target name.
	Target string
}

// Keychain is a macOS Keychain item.
type Keychain struct{ Service, Account string }

// Login is a host login reduced to what an agent may use.
type Login struct {
	AccessToken string
	LoginMeta
}

func (l Login) String() string {
	return fmt.Sprintf("host login (token redacted, %d chars; expires %s)", len(l.AccessToken), l.Expires().Format(time.RFC3339))
}

// GoString keeps %#v from printing the token too.
func (l Login) GoString() string { return l.String() }

// LoginText is what users read about a harness's host login. Each is
// printed as is, %s filled where it says.
type LoginText struct {
	Reusing string // "reusing the host … login"
	// Optional is what works with no login (HostLogin.Optional), after
	// "no … login to reuse yet: ".
	Optional string
	Renew    string // how the token is renewed
	Ending   string // the login itself ends (%s the time)
	Stale    string // nothing refreshed it
	// StaleIfExpired: an expired token is told as Stale too.
	StaleIfExpired bool
	// NoSource is the error with no source configured (%w ErrNoLogin).
	NoSource string
	// KeychainHint and FileHint follow a missing Keychain item or file.
	KeychainHint, FileHint string
	// NoReuse wraps a failed reuse's error (%w).
	NoReuse string
	// Login is an agent that logs in itself (login mode).
	Login string
	// Notice is the daemon's notice for a stale login (%s the time), and
	// NoticeEnds for a login ending (%s the time).
	Notice, NoticeEnds string
}

// --- Events ---

// EventKind is a neutral event.
type EventKind string

const (
	Ready              EventKind = "ready"         // it's up and taking prompts
	SessionStart       EventKind = "session_start" // a session started (Source says how)
	PromptSubmitted    EventKind = "prompt"        // it took a prompt (Prompt)
	ToolStart          EventKind = "tool_start"
	ToolEnd            EventKind = "tool_end"
	PermissionAsked    EventKind = "permission" // a permission prompt is up
	PermissionAnswered EventKind = "permission_answered"
	Question           EventKind = "question" // a question or form is up
	// Busy is any other sign it's working (a model call).
	Busy     EventKind = "busy"
	TurnEnd  EventKind = "turn_end" // Background: work still running
	IdleNote EventKind = "idle"     // it says it's been idle a while
	Compact  EventKind = "compact"
	// Interrupted: the turn was cut short (Esc, Ctrl-C, a denial).
	Interrupted EventKind = "interrupted"
	SessionEnd  EventKind = "session_end"
	Error       EventKind = "error" // the turn failed
	// RequestFailed: a request to the model failed (Error says why), and
	// the harness may ask again. For one that says nothing when it gives
	// up: idle after it, with no other event, is a failed turn.
	RequestFailed EventKind = "request_failed"
	// Other changes no state, but proves the harness is running.
	Other EventKind = "other"
)

// Event is one neutral event, from a harness's hook or plugin.
type Event struct {
	Kind EventKind `json:"kind"`
	// Name is the harness's own name for it, for the audit log.
	Name string `json:"name"`
	// Subagent: it's a subagent's, which never changes the main state.
	Subagent bool `json:"subagent,omitempty"`
	// Detached: it's of a session the harness keeps in the background, not
	// of the one in the agent's window (Events.Detached).
	Detached bool `json:"detached,omitempty"`
	// Of a detached one: Job is the background session's own name, and
	// MovedFrom the session whose conversation it took over from the window.
	Job       string `json:"job,omitempty"`
	MovedFrom string `json:"moved_from,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// Source is how a session started: startup, resume, clear, compact,
	// osc (by its status).
	Source string `json:"source,omitempty"`
	Prompt string `json:"prompt,omitempty"` // PromptSubmitted
	// Background is how much work keeps it busy after TurnEnd.
	Background int `json:"background,omitempty"`
	// Late: a late notice of a prompt (PermissionAsked, Question): only
	// if nothing has answered it since.
	Late bool `json:"late,omitempty"`
	// Compact: Manual (asked for), Done (finished).
	Manual bool `json:"manual,omitempty"`
	Done   bool `json:"done,omitempty"`
	// SessionEnd: Reason as the harness says it; Continues (a new session
	// follows at once), UserExit (the user quit).
	Reason    string `json:"reason,omitempty"`
	Continues bool   `json:"continues,omitempty"`
	UserExit  bool   `json:"user_exit,omitempty"`
	Error     string `json:"error,omitempty"`
	Tool      string `json:"tool,omitempty"`
}

// Events is how the harness reports what it does.
type Events struct {
	// Hooks are the events agentyard registers a hook for.
	Hooks []string
	// Translate turns one raw event (its name, "" for the input's own, and
	// its JSON input) into neutral events, and the name the audit log
	// names it by and the input sent with it. It never fails: an input it
	// can't read gives the events its name alone says; no name, no events.
	Translate func(event string, raw json.RawMessage) (name string, input json.RawMessage, evs []Event)
	// OldDialect: Translate reads the wire's old dialect, in which an
	// older guest sent every harness's hooks (OldDialect finds it).
	OldDialect bool
	// Detached reports, from a hook's environment, whether its session is
	// one the harness keeps in the background, with no window (nil: it
	// keeps none), with Event's Job and MovedFrom.
	Detached func(getenv func(string) string) (job, movedFrom string, ok bool)
	// Reply is what a hook prints, given the broker's brief and
	// instructions ("" when none); Always: it prints even when the broker
	// can't be reached (a hook that must answer).
	Reply  func(event, brief, instructions string) string
	Always bool
	// Waits are the hooks that wait for the broker's brief, so they get
	// the longer budget.
	Waits []string
	// Command is the hook command line for event (exe names agentyard).
	Command func(exe, event string) string
}

// --- Status ---

// Status is how the harness shows its state on its terminal.
type Status struct {
	// OSCApp is the app of its own OSC 7501 status record ("" for none).
	OSCApp string
	// Title reads a status from its window title (nil: none): "working",
	// "idle", or "blocked/<kind>" (permission, question, auth), as an OSC
	// 7501 record says them; ok is false for a title that says nothing.
	// A title's status is applied like its own OSC record, when it
	// changes.
	Title func(title string) (state string, ok bool)
	// ReadyByStatus: no hook fires at launch, so its first status stands
	// for SessionStart.
	ReadyByStatus bool
	// QueuesFor: for this long after it's up it may take a prompt and keep it
	// until it has loaded what it needs, with no sign of it: one that isn't
	// confirmed by then isn't lost, and typed again would be there twice.
	QueuesFor time.Duration
	// BlocksAlone: it has no blocking hook, or not for every dialog, so its
	// own status alone says blocked.
	BlocksAlone bool
	// StartFlash: while it starts, its blocked status counts only if no
	// other status follows within this long (one shows blocked/auth
	// before idle at every start, for as long as its login takes).
	StartFlash time.Duration
	// StartTimeout is how long it may take from launch to SessionStart
	// before its start is reported late (0: state.StartTimeout). A late
	// start is a warning, not an error: it's an error only past
	// state.StartGiveUp times this.
	StartTimeout time.Duration
	// Process is its process name in the sandbox.
	Process string
	// StillOpen reads, from the window of a launch that died continuing,
	// that its conversation is open in the harness's background: what to
	// tell the user, with how to get at it ("": it doesn't say that). nil:
	// it has no background.
	StillOpen func(window string) (say string)
	// Aside is a line of its screen that comes and goes beside a prompt and
	// is no part of what that asks (nil: none).
	Aside func(line string) bool
	Text  StatusText
}

// HooksOnly reports whether its hooks alone tell its state: it shows no
// status that a daemon could read when it starts and the agent runs on.
func (s Status) HooksOnly() bool { return s.OSCApp == "" && s.Title == nil }

// StatusText is what users read about its start.
type StatusText struct {
	WaitingFor string // "its SessionStart hook"
	UpByStatus string // the harness step when its status says it's up
	// FirstRun says an unisolated harness is waiting on its first-run
	// screens (Hint: what to do).
	FirstRun, FirstRunHint string
	// AuthBlocked is it at its sign-in screen (Hint: what to do, %s the
	// agent's address).
	AuthBlocked, AuthBlockedHint string
	// ResumeHint is how to open an older conversation.
	ResumeHint string
	// Asks is when an unisolated agent asks the user, in PermAuto.
	Asks string
	// NoLoginHint is what to do when there's no host login to reuse.
	NoLoginHint string
}

// --- Context ---

// Context is how agentyard's brief, instructions and tools reach it.
type Context struct {
	// InstructionsByHook: the spec's instructions go in through the
	// SessionStart hook's reply (Events.Reply), not a file.
	InstructionsByHook bool
	// Brief rewrites the brief in its terms (nil: as is).
	Brief func(brief string) string
	// OwnSandbox says, for a permission mode, what can't work in the sandbox
	// that the harness itself runs commands in when agentyard has none around
	// it, and how to go on ("" or nil: it has none).
	OwnSandbox func(mode string) string
	// ToolName is the name the model sees for an agentyard tool.
	ToolName func(tool string) string
	// Tools patches the agentyard tool descriptions (nil: as written).
	Tools func(name, desc string, schema []byte) (string, []byte)
	// MCPInstructions replaces the MCP server's instructions ("": keep).
	MCPInstructions string
	// WaitCap caps a2a_send_task(wait=true) (0: no cap of its own).
	WaitCap time.Duration
	// ToolUseMeta is the MCP _meta key carrying its tool-use id; Meta the
	// harness's other _meta key that identifies a call (and IDPrefix what
	// its value is given).
	ToolUseMeta      string
	Meta, IDPrefix   string
	BackgroundNotice bool // long MCP calls become background tasks
	// OwnTaskID is what it calls the id of a background task of its own,
	// which a model may take for agentyard's ("": it has none).
	OwnTaskID string
	// OwnPrompts mark a prompt that it put in by itself, such as the end of
	// a background task: one that holds any of them wasn't typed by a person.
	OwnPrompts []string
	// NeverKeys are bytes agentyard never sends to its own tab, whatever
	// state it's in (Ctrl-C on an empty prompt quits some of them). Every key agentyard writes into an agent's tab is
	// checked against them (CheckKeys).
	NeverKeys []string
	// Interrupt is the key that cuts a working turn short, as the
	// harness takes it (Esc for most; "" when it has none). agentyard
	// sends it only when the user asks for that in a chat (PLAN.md §3
	// guard 7): else it's what the app and the docs tell a person to
	// press.
	Interrupt string
	// Memory is what a new worker gets a snapshot of from its project
	// agent's state: the folder Rel inside the config home Home (both
	// relative, slash-separated; Home under the state dir).
	Memory struct{ Home, Rel string }
	// ProjectMCP are the project's own MCP config files it reads, besides
	// the spec's servers (none: it reads none). agentyard reads their
	// commands, so a server that starts with npx gets Node.
	ProjectMCP []MCPFile
}

// CheckKeys reports the first of c.NeverKeys that data holds ("" when
// none): data must not be written to the harness's own tab then.
func (c Context) CheckKeys(data string) string {
	for _, k := range c.NeverKeys {
		if k != "" && strings.Contains(data, k) {
			return k
		}
	}
	return ""
}

// InterruptName is Interrupt as a person presses it ("Esc", "Esc twice";
// "" for none).
func (c Context) InterruptName() string {
	switch n := strings.Count(c.Interrupt, "\x1b"); {
	case c.Interrupt == "":
		return ""
	case n == len(c.Interrupt) && n == 1:
		return "Esc"
	case n == len(c.Interrupt) && n == 2:
		return "Esc twice"
	}
	return fmt.Sprintf("%q", c.Interrupt)
}

// MCPFile is a project file of MCP servers a harness reads: Rel is its
// path in the project (slash-separated), Parse reads its servers.
type MCPFile struct {
	Rel   string
	Parse func(b []byte) ([]MCPServer, error)
}

// --- UI ---

// UI is what the app and CLI show for it.
type UI struct {
	// LoginFile is its login's file under the user's home, which a probe
	// of another machine looks for ("" for none).
	LoginFile string
	// Sandboxed is its line under the harness picker when it runs only in
	// a sandbox ("": none).
	Sandboxed string
	// Where is the note on an unisolated agent of it (%s the host).
	Where string
	// ProjectSettings is the project's own settings file it reads too,
	// relative to the project ("" for none).
	ProjectSettings string
	// SandboxLogin: a login made inside a sandboxed agent is kept (in its
	// state dir), so the forms offer it.
	SandboxLogin bool
}
