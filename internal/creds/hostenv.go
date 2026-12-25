package creds

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/harness"
)

// Host is the host as an adapter's HostLogin.Find reads it
// (harness.HostEnv): the user's files, environment, OS credential store
// and shell, on the host side only. What it reads goes no further than
// the projected token file.
type Host struct {
	OS      string // runtime.GOOS
	HomeDir string // the user's home
	// Env is the user's environment: their login shell's (LoginShellEnv),
	// what Windows stores (NewProgramEnv), or nil for this process's.
	Env func(string) string
	// Run runs host commands (nil: HostRunner).
	Run Runner
	// Cred reads a Windows Credential Manager item (nil: the system's).
	Cred func(target string) ([]byte, error)
}

var _ harness.HostEnv = (*Host)(nil)

func (h *Host) GOOS() string { return h.OS }
func (h *Host) Home() string { return h.HomeDir }

func (h *Host) Getenv(k string) string {
	if h.Env != nil {
		return h.Env(k)
	}
	return os.Getenv(k)
}

func (h *Host) run() Runner {
	if h.Run != nil {
		return h.Run
	}
	return HostRunner
}

// ReadFile reads path, under the home unless it's absolute (in either
// form: a slash-separated one is converted).
func (h *Host) ReadFile(path string) ([]byte, error) {
	return os.ReadFile(h.path(path))
}

func (h *Host) path(p string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) || (h.OS != "windows" && strings.HasPrefix(p, "/")) {
		return filepath.FromSlash(p)
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = rest
	}
	return filepath.Join(h.HomeDir, filepath.FromSlash(p))
}

var readCredential = osCredential // another in end-to-end tests (e2e.go)

// Secret reads an OS credential store item: `security` on macOS, the
// Credential Manager on Windows, `secret-tool` (libsecret) elsewhere. Its
// errors name the item, never a value; a missing item wraps ErrNoLogin.
func (h *Host) Secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	switch h.OS {
	case "darwin":
		if it.Service == "" {
			return nil, fmt.Errorf("%w: no Keychain item for this login", ErrNoLogin)
		}
		args := []string{"find-generic-password", "-s", it.Service}
		name := fmt.Sprintf("%q", it.Service)
		if it.Account != "" {
			args = append(args, "-a", it.Account)
			name += fmt.Sprintf("/%q", it.Account)
		}
		out, err := h.run()(ctx, "security", append(args, "-w")...)
		if err != nil {
			clear(out)
			return nil, harness.Nowhere(fmt.Errorf("%w: Keychain item %s: %v", ErrNoLogin, name, err), itemPlace("macOS Keychain", it.Service, err, 44))
		}
		return trimNewline(out), nil
	case "windows":
		if it.Target == "" {
			return nil, fmt.Errorf("%w: no Credential Manager item for this login", ErrNoLogin)
		}
		read := h.Cred
		if read == nil {
			read = readCredential
		}
		b, err := read(it.Target)
		if err != nil {
			return nil, harness.Nowhere(fmt.Errorf("%w: Credential Manager item %q: %v", ErrNoLogin, it.Target, err), itemPlace("Credential Manager", it.Target, nil, 0))
		}
		return credBlob(b), nil
	default:
		if len(it.Attrs) == 0 || len(it.Attrs)%2 != 0 {
			return nil, fmt.Errorf("%w: no Secret Service item for this login", ErrNoLogin)
		}
		out, err := h.run()(ctx, "secret-tool", append([]string{"lookup"}, it.Attrs...)...)
		if err != nil || len(out) == 0 {
			clear(out)
			why := "not found"
			if err != nil {
				why = err.Error()
			}
			return nil, harness.Nowhere(fmt.Errorf("%w: Secret Service item %s: %s", ErrNoLogin, strings.Join(it.Attrs, "="), why), itemPlace("Secret Service", it.Attrs[1], err, 1))
		}
		return trimNewline(out), nil
	}
}

// itemPlace is an OS store's item as a place that was looked in. err is
// its program's: one that ended with code none says there's no such item;
// any other end is one that couldn't look (locked, refused, not
// installed).
func itemPlace(store, name string, err error, none int) harness.Place {
	p := harness.Place{Kind: harness.PlaceItem, Name: name, Store: store}
	var exit *exec.ExitError
	switch {
	case errors.Is(err, exec.ErrNotFound):
		p.Note = "couldn't be read: its program isn't installed"
	case errors.As(err, &exit) && exit.ExitCode() != none:
		p.Note = "couldn't be read: it's locked, or refused (" + exit.Error() + ")"
	}
	return p
}

// Shell runs line in the user's shell, as a harness runs a key helper:
// sh -c, or cmd /c on Windows. Its error says how it exited, never what
// it printed.
func (h *Host) Shell(ctx context.Context, line string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if h.OS == "windows" {
		return h.run()(ctx, "cmd", "/c", line)
	}
	return h.run()(ctx, "/bin/sh", "-c", line)
}

func trimNewline(b []byte) []byte {
	n := len(b)
	for n > 0 && (b[n-1] == '\n' || b[n-1] == '\r') {
		n--
	}
	return b[:n]
}

// credBlob is a Credential Manager item's text: keyring libraries store
// it as UTF-8 or as UTF-16LE (with no byte-order mark).
func credBlob(b []byte) []byte {
	if len(b) < 2 || len(b)%2 != 0 {
		return b
	}
	for i := 1; i < len(b); i += 2 {
		if b[i] != 0 {
			return b
		}
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	out := []byte(string(utf16.Decode(u)))
	clear(b)
	return out
}

// Found is the login a harness's HostLogin.Find picks on the host.
type Found struct {
	Host harness.HostEnv
	Find func(ctx context.Context, h harness.HostEnv) (harness.Login, error)
}

// recorded is a HostEnv that keeps which OS store item was read last.
type recorded struct {
	harness.HostEnv
	item string
}

func (r *recorded) Secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	b, err := r.HostEnv.Secret(ctx, it)
	if err == nil {
		r.item = it.Service
	}
	return b, err
}

func (f Found) Login(ctx context.Context) (Login, error) {
	h := &recorded{HostEnv: f.Host}
	l, err := f.Find(ctx, h)
	if err == nil && f.Host.GOOS() == "darwin" && h.item != "" && strings.Contains(l.From, h.item) {
		l.Item = h.item
	}
	return Login{AccessToken: l.AccessToken, Meta: l.LoginMeta}, err
}

// LoginShellEnv is the user's environment, as their login shell sets it
// up, read with read (ReadLoginEnv) at most once every ttl. A failed read
// leaves this process's environment.
func LoginShellEnv(read func(ctx context.Context) (map[string]string, error), ttl time.Duration) func(string) string {
	var (
		mu  sync.Mutex
		at  time.Time
		env map[string]string
	)
	return func(k string) string {
		mu.Lock()
		defer mu.Unlock()
		if env == nil || time.Since(at) > ttl {
			at = time.Now()
			if m, err := read(context.Background()); err == nil {
				env = m
			} else if env == nil {
				env = map[string]string{}
				for _, kv := range os.Environ() {
					if k, v, ok := strings.Cut(kv, "="); ok {
						env[k] = v
					}
				}
			}
		}
		return env[k]
	}
}

// IsMissing reports whether err says only that a place holds nothing (a
// missing file, item or variable), so a Find goes on to the next place.
func IsMissing(err error) bool { return harness.IsMissing(err) }
