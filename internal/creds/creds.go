// Package creds reuses the host's harness logins for agents (§6): Claude
// Code's (P6) and agy's (P9, creds/agy.go).
//
// agentyard reads the host login (the macOS Keychain item Claude Code keeps)
// and writes ONLY its access token to a host-only file,
// <home>/secrets/claude-access-token (0600). Each VM binds that file with
// `--secret-file … --credential claude=…@api.anthropic.com`, so the guest
// sees a placeholder and smolvm swaps the real token in on egress,
// re-reading the file on every request. The refresh token is never decoded,
// stored, logged or written anywhere; a VM without one can never rotate the
// host's login.
package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
)

// Meta is the non-secret part of a Claude login, in the field names of
// Claude's own claudeAiOauth record. Times are epoch milliseconds.
type Meta struct {
	ExpiresAt              int64    `json:"expiresAt,omitempty"`
	RefreshTokenExpiresAt  int64    `json:"refreshTokenExpiresAt,omitempty"`
	Scopes                 []string `json:"scopes,omitempty"`
	SubscriptionType       string   `json:"subscriptionType,omitempty"`
	SubscriptionTypeSource string   `json:"subscriptionTypeSource,omitempty"`
	RateLimitTier          string   `json:"rateLimitTier,omitempty"`
	// agy's login (in the field names of its token record): how it was
	// made and whose it is, copied into the VM's placeholder login.
	AuthMethod string `json:"auth_method,omitempty"`
	TokenType  string `json:"token_type,omitempty"`
	Email      string `json:"id_token_email,omitempty"`
	// Via says where a login came from when it isn't this machine's own:
	// "prashants-mac" for one forwarded over the link (agentyard's own).
	Via string `json:"agentyard_via,omitempty"`
}

// Expires is when the access token expires (zero if unknown).
func (m Meta) Expires() time.Time { return msTime(m.ExpiresAt) }

// LoginEnds is the login's hard end, when the host must log in again
// (zero if unknown).
func (m Meta) LoginEnds() time.Time { return msTime(m.RefreshTokenExpiresAt) }

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// Login is a host login reduced to what an agent may use: the access
// token and the non-secret fields. It prints without the token.
type Login struct {
	AccessToken string
	Meta
}

func (l Login) String() string {
	return fmt.Sprintf("host login (token redacted, %d chars; expires %s)", len(l.AccessToken), l.Expires().Format(time.RFC3339))
}

// GoString keeps %#v from printing the token too.
func (l Login) GoString() string { return l.String() }

// Source reads the host's current Claude login.
type Source interface {
	Login(ctx context.Context) (Login, error)
}

// ErrNoLogin means the host has no Claude login to reuse (§6 mode 3, login,
// is the fallback).
var ErrNoLogin = errors.New("no host Claude login")

// File names under <home>/secrets.
const (
	tokenName = "claude-access-token"
	metaName  = "claude-access-token.meta.json"
)

// TokenFile is the host-only file holding the access token, the file
// spec.PlanSpawn binds with --secret-file.
func TokenFile(home string) string { return filepath.Join(home, "secrets", tokenName) }

// MetaFile holds the projected login's Meta (no secrets), for the harness
// renderer and the refresh loop.
func MetaFile(home string) string { return filepath.Join(home, "secrets", metaName) }

// Store is where one harness's projected login lives on the host: the
// token file VMs bind with --secret-file, and its Meta beside it.
type Store struct {
	Harness string // "claude" or "agy", for messages
	Token   string
	Meta    string
}

// ClaudeStore is the Claude login's store.
func ClaudeStore(home string) Store {
	return Store{Harness: "claude", Token: TokenFile(home), Meta: MetaFile(home)}
}

// Project reads src and writes the access token to TokenFile and its Meta
// to MetaFile, each atomically and 0600 in a 0700 dir.
func Project(ctx context.Context, src Source, home string) (Meta, error) {
	return ProjectTo(ctx, src, ClaudeStore(home))
}

// ProjectTo is Project into any store.
func ProjectTo(ctx context.Context, src Source, st Store) (Meta, error) {
	l, err := src.Login(ctx)
	if err != nil {
		return Meta{}, err
	}
	defer func() { l.AccessToken = "" }()
	if err := checkToken(l.AccessToken); err != nil {
		return Meta{}, err
	}
	dir := filepath.Dir(st.Token)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Meta{}, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return Meta{}, err
	}
	meta, err := json.Marshal(l.Meta)
	if err != nil {
		return Meta{}, err
	}
	// Meta first: a reader that sees the new token also sees its expiry.
	if err := atomicfile.Write(st.Meta, append(meta, '\n'), 0o600); err != nil {
		return Meta{}, err
	}
	if err := atomicfile.Write(st.Token, []byte(l.AccessToken), 0o600); err != nil {
		return Meta{}, err
	}
	return l.Meta, nil
}

// ReadMeta reads the projected login's Meta. ok is false if nothing has
// been projected yet.
func ReadMeta(home string) (m Meta, ok bool, err error) { return ReadMetaAt(ClaudeStore(home)) }

// ReadMetaAt is ReadMeta for any store.
func ReadMetaAt(st Store) (m Meta, ok bool, err error) {
	if _, err := os.Stat(st.Token); errors.Is(err, os.ErrNotExist) {
		return Meta{}, false, nil
	}
	b, err := os.ReadFile(st.Meta)
	if errors.Is(err, os.ErrNotExist) {
		return Meta{}, true, nil
	}
	if err != nil {
		return Meta{}, false, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, false, fmt.Errorf("%s: %w", st.Meta, err)
	}
	return m, true, nil
}

// checkToken rejects what can't be a token, without saying what it was.
func checkToken(tok string) error {
	switch {
	case tok == "":
		return fmt.Errorf("%w: empty access token", ErrNoLogin)
	case strings.ContainsAny(tok, " \t\r\n\"'"):
		return errors.New("the access token has whitespace or quotes in it; refusing it")
	case strings.HasPrefix(tok, "SMOL_PLACEHOLDER_"):
		return errors.New("the access token is a smolvm placeholder, not a real token")
	}
	return nil
}

// --- Sources ---

// KeychainService is the macOS Keychain item Claude Code keeps its login in.
const KeychainService = "Claude Code-credentials"

// Runner runs a host command and returns its stdout. Tests pass a fake;
// the real one is exec.CommandContext.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Keychain reads the host login from the macOS Keychain with
// `security find-generic-password -s "Claude Code-credentials" -w`.
// The first read may make macOS ask the user to allow it.
type Keychain struct {
	Run Runner
}

func (k Keychain) Login(ctx context.Context) (Login, error) {
	out, err := k.Run(ctx, "security", "find-generic-password", "-s", KeychainService, "-w")
	defer clear(out)
	if err != nil {
		// security's own message names the item, never its value.
		return Login{}, fmt.Errorf("%w: Keychain item %q: %v", ErrNoLogin, KeychainService, err)
	}
	return parseClaudeCredentials(out)
}

// parseClaudeCredentials reads Claude's {"claudeAiOauth":{…}} record. The
// struct has no refreshToken field, so the refresh token is never decoded.
func parseClaudeCredentials(b []byte) (Login, error) {
	var v struct {
		OAuth *struct {
			AccessToken string `json:"accessToken"`
			Meta
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		// json's syntax errors quote at most a character, never the input.
		return Login{}, fmt.Errorf("the host Claude login isn't JSON: %v", err)
	}
	if v.OAuth == nil || v.OAuth.AccessToken == "" {
		return Login{}, fmt.Errorf("%w: no claudeAiOauth access token in the Keychain item", ErrNoLogin)
	}
	return Login{AccessToken: v.OAuth.AccessToken, Meta: v.OAuth.Meta}, nil
}

// File reads a token from a file someone else keeps fresh: a dev and test
// source (AGENTYARD_CLAUDE_TOKEN_FILE). Optional files beside it give the
// metadata: <Path>.expiresAt (epoch ms) and claude-oauth-meta.json (Meta).
type File struct {
	Path string
}

func (f File) Login(context.Context) (Login, error) {
	tok, err := os.ReadFile(f.Path)
	if err != nil {
		return Login{}, fmt.Errorf("%w: %v", ErrNoLogin, err)
	}
	defer clear(tok)
	l := Login{AccessToken: strings.TrimSpace(string(tok))}
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(f.Path), "claude-oauth-meta.json")); err == nil {
		if err := json.Unmarshal(b, &l.Meta); err != nil {
			return Login{}, fmt.Errorf("claude-oauth-meta.json: %w", err)
		}
	}
	if b, err := os.ReadFile(f.Path + ".expiresAt"); err == nil {
		ms, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			return Login{}, fmt.Errorf("%s.expiresAt: %w", f.Path, err)
		}
		l.ExpiresAt = ms
	}
	return l, nil
}

// EnvTokenFile names a token file to use instead of the Keychain.
const EnvTokenFile = "AGENTYARD_CLAUDE_TOKEN_FILE"

// FromEnv picks the source: a File if AGENTYARD_CLAUDE_TOKEN_FILE is set,
// else the Keychain via run.
func FromEnv(getenv func(string) string, run Runner) Source {
	if p := getenv(EnvTokenFile); p != "" {
		return File{Path: p}
	}
	return Keychain{Run: run}
}

// ClaudeFile is Claude Code's own credentials file on Linux
// (~/.claude/.credentials.json, the Keychain item's JSON): this account's
// login, reused like the Keychain one on macOS. The refresh token in it is
// never decoded.
type ClaudeFile struct{ Path string }

func (f ClaudeFile) Login(context.Context) (Login, error) {
	b, err := os.ReadFile(f.Path)
	defer clear(b)
	if errors.Is(err, fs.ErrNotExist) {
		return Login{}, fmt.Errorf("%w: no %s (log in with claude once on this machine)", ErrNoLogin, f.Path)
	}
	if err != nil {
		return Login{}, err
	}
	return parseClaudeCredentials(b)
}

// SourceFunc is a Source from a function (a login forwarded over a link).
type SourceFunc func(ctx context.Context) (Login, error)

func (f SourceFunc) Login(ctx context.Context) (Login, error) { return f(ctx) }

// Fallback tries each source in turn: the first login wins, and when none
// has one, the error says why for each.
type Fallback []Source

func (fb Fallback) Login(ctx context.Context) (Login, error) {
	var errs []error
	for _, s := range fb {
		l, err := s.Login(ctx)
		if err == nil {
			return l, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return Login{}, ErrNoLogin
	}
	return Login{}, errors.Join(errs...)
}
