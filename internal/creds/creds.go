// Package creds reuses the host's harness logins for agents (§6), each as
// its adapter describes it (harness.Auth.Host): where the login is kept
// (a macOS Keychain item, a file) and how to read it.
//
// agentyard reads the host login and writes ONLY its access token to a
// host-only file, <home>/secrets/<harness token file> (0600). Each VM
// binds that file with `--secret-file … --credential …@<api hosts>`, so
// the guest sees a placeholder and smolvm swaps the real token in on
// egress, re-reading the file on every request. The refresh token is
// never decoded, stored, logged or written anywhere; a VM without one can
// never rotate the host's login.
package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/harness"
)

// Meta is the non-secret part of a host login (harness.LoginMeta).
type Meta = harness.LoginMeta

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

// Source reads the host's current login of a harness.
type Source interface {
	Login(ctx context.Context) (Login, error)
}

// ErrNoLogin means the host has no login to reuse (§6 mode 3, login, is
// the fallback).
var ErrNoLogin = harness.ErrNoLogin

// Store is where one harness's projected login lives on the host: the
// token file VMs bind with --secret-file, and its Meta beside it.
type Store struct {
	Harness string // the harness's name, for messages
	// Account is which of the harness's host logins it holds (StoreFor;
	// "" for its one login).
	Account string
	Token   string
	Meta    string
}

// StoreOf is the store of the harness's own host login (nil Host: none).
func StoreOf(home string, a harness.Adapter) Store {
	h := a.Auth().Host
	if h == nil {
		return Store{Harness: a.Info().Name}
	}
	tok := filepath.Join(home, "secrets", h.Token)
	return Store{Harness: a.Info().Name, Token: tok, Meta: tok + ".meta.json"}
}

// ProjectTo reads src and writes the access token to the store's token
// file and its Meta beside it, each atomically and 0600 in a 0700 dir.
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
	if err := rewriteHeader(st.Token, l.AccessToken); err != nil {
		return Meta{}, err
	}
	if err := atomicfile.Write(st.Token, []byte(l.AccessToken), 0o600); err != nil {
		return Meta{}, err
	}
	return l.Meta, nil
}

// ReadMetaAt reads the projected login's Meta. ok is false if nothing has
// been projected yet.
func ReadMetaAt(st Store) (m Meta, ok bool, err error) {
	if _, err := os.Stat(st.Token); errors.Is(err, os.ErrNotExist) {
		return Meta{}, false, nil
	}
	b, err := atomicfile.Read(st.Meta)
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

// Runner runs a host command and returns its stdout. Tests pass a fake;
// the real one is exec.CommandContext.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Keychain reads a harness's host login from the macOS Keychain with
// `security find-generic-password -s <service> [-a <account>] -w`. The
// first read may make macOS ask the user to allow it.
type Keychain struct {
	Run  Runner
	Host *harness.HostLogin
}

func (k Keychain) Login(ctx context.Context) (Login, error) {
	kc := k.Host.Keychain
	args := []string{"find-generic-password", "-s", kc.Service}
	item := fmt.Sprintf("%q", kc.Service)
	if kc.Account != "" {
		args = append(args, "-a", kc.Account)
		item += fmt.Sprintf("/%q", kc.Account)
	}
	out, err := k.Run(ctx, "security", append(args, "-w")...)
	defer clear(out)
	if err != nil {
		// security's own message names the item, never its value.
		return Login{}, fmt.Errorf("%w: Keychain item %s%s: %v", ErrNoLogin, item, k.Host.Text.KeychainHint, err)
	}
	return parse(k.Host, out)
}

func parse(h *harness.HostLogin, b []byte) (Login, error) {
	l, err := h.Parse(b)
	return Login{AccessToken: l.AccessToken, Meta: l.LoginMeta}, err
}

// File reads a login from a file someone else keeps fresh: a dev and test
// source (the harness's EnvFile variable names it), in the form its
// adapter reads (ParseDev, else the Keychain value's).
type File struct {
	Path string
	Host *harness.HostLogin
}

func (f File) Login(ctx context.Context) (Login, error) {
	if l, ok, err := readAccount(ctx, f.Host, f.Path); ok {
		return l, err
	}
	if f.Host.ParseDev != nil {
		l, err := f.Host.ParseDev(f.Path)
		return Login{AccessToken: l.AccessToken, Meta: l.LoginMeta}, err
	}
	b, err := os.ReadFile(f.Path)
	if err != nil {
		return Login{}, fmt.Errorf("%w: %v", ErrNoLogin, err)
	}
	defer clear(b)
	return parse(f.Host, b)
}

// FromEnv picks a harness's source: a File if its EnvFile variable is
// set, else the Keychain via run.
func FromEnv(h *harness.HostLogin, getenv func(string) string, run Runner) Source {
	if p := getenv(h.EnvFile); h.EnvFile != "" && p != "" {
		return File{Path: p, Host: h}
	}
	return Keychain{Run: run, Host: h}
}

// HostFile is the harness's own login file in the user's home (Claude
// Code's ~/.claude/.credentials.json on Linux, the Keychain item's JSON):
// this account's login, reused like the Keychain one on macOS. The
// refresh token in it is never decoded.
type HostFile struct {
	Path string
	Host *harness.HostLogin
	// Run runs the harness's Renew command first, when it has one (nil:
	// never).
	Run Runner
}

func (f HostFile) Login(ctx context.Context) (Login, error) {
	if r := f.Host.Renew; len(r) > 0 && f.Run != nil {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		out, _ := f.Run(rctx, r[0], r[1:]...) // failed: the login is read as it is
		cancel()
		clear(out)
	}
	if l, ok, err := readAccount(ctx, f.Host, f.Path); ok { // one of its accounts
		return l, err
	}
	if f.Host.ReadPath != nil { // a file it opens itself (a database)
		if _, err := os.Stat(f.Path); errors.Is(err, fs.ErrNotExist) {
			return Login{}, fmt.Errorf("%w: no %s%s", ErrNoLogin, f.Path, f.Host.Text.FileHint)
		}
		l, err := f.Host.ReadPath(f.Path)
		return Login{AccessToken: l.AccessToken, Meta: l.LoginMeta}, err
	}
	b, err := os.ReadFile(f.Path)
	defer clear(b)
	if errors.Is(err, fs.ErrNotExist) {
		return Login{}, fmt.Errorf("%w: no %s%s", ErrNoLogin, f.Path, f.Host.Text.FileHint)
	}
	if err != nil {
		return Login{}, err
	}
	return parse(f.Host, b)
}

// Own is this account's own login of a harness: its EnvFile's file if
// set; else, off macOS (or on it, for a harness with no Keychain item),
// its login file in userHome if it has one; else its Keychain item.
//
// A harness with a Command (one more place its own CLI looks, such as
// another tool's login it borrows) has it tried last; one with a Lookup
// has each login looked up on the host as it's read.
func Own(h *harness.HostLogin, getenv func(string) string, run Runner, goos, userHome string) Source {
	return OwnOn(h, getenv, run, &Host{OS: goos, HomeDir: userHome, Env: getenv, Run: run})
}

// OwnOn is Own reading the host through host (its OS, home and the
// user's environment): a harness with a Find has its login found there,
// in the harness's own precedence, unless its EnvFile variable is set.
func OwnOn(h *harness.HostLogin, getenv func(string) string, run Runner, host harness.HostEnv) Source {
	goos, userHome := host.GOOS(), host.Home()
	var src Source
	switch {
	case h.Find != nil && (h.EnvFile == "" || getenv(h.EnvFile) == ""):
		src = Found{Host: host, Find: h.Find}
		if h.Lookup != nil {
			src = lookedUp{src: src, h: h}
		}
		return src
	case (goos != "darwin" || h.Keychain.Service == "") && h.File != "" && getenv(h.EnvFile) == "":
		src = HostFile{Path: filepath.Join(userHome, filepath.FromSlash(h.File)), Host: h, Run: run}
	default:
		src = FromEnv(h, getenv, run)
	}
	if len(h.Command) > 0 && (h.EnvFile == "" || getenv(h.EnvFile) == "") {
		src = Fallback{src, Command{Run: run, Host: h}}
	}
	if h.Lookup != nil {
		src = lookedUp{src: src, h: h}
	}
	return src
}

// Command reads a login from a host command's output (HostLogin.Command),
// in the form its adapter's Parse reads.
type Command struct {
	Run  Runner
	Host *harness.HostLogin
}

func (c Command) Login(ctx context.Context) (Login, error) {
	cmd := c.Host.Command
	out, err := c.Run(ctx, cmd[0], cmd[1:]...)
	defer clear(out)
	if err != nil {
		// Its error says how it exited, never what it printed.
		return Login{}, fmt.Errorf("%w: %s: %v", ErrNoLogin, strings.Join(cmd, " "), err)
	}
	return parse(c.Host, out)
}

// lookedUp is a source whose logins its harness's service is asked about
// (HostLogin.Lookup): what it says joins the login's non-secret fields.
type lookedUp struct {
	src Source
	h   *harness.HostLogin
}

func (s lookedUp) Login(ctx context.Context) (Login, error) {
	l, err := s.src.Login(ctx)
	if err != nil || l.AccessToken == "" {
		return l, err
	}
	m, err := s.h.Lookup(ctx, l.AccessToken)
	if err != nil {
		return l, nil // the login stands without it
	}
	if m.API != "" {
		l.API = m.API
	}
	if m.SubscriptionType != "" {
		l.SubscriptionType = m.SubscriptionType
	}
	return l, nil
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
