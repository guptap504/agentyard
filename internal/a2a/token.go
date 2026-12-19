package a2a

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/config"
)

// TokenFile is the endpoint's generated token: <agentyard home>/secrets/a2a-token.
func TokenFile(dir string) string { return filepath.Join(dir, "secrets", "a2a-token") }

// Secrets reads the secrets mesh.yaml refers to (keychain:, env:, file:).
type Secrets struct {
	Getenv func(string) string // nil: os.Getenv
	// Run runs a host command (the Keychain's security tool). nil: no
	// keychain: refs.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Resolve reads one secret, trimmed. An empty secret is an error.
func (s Secrets) Resolve(ctx context.Context, ref config.SecretRef) (string, error) {
	var b []byte
	switch ref.Scheme {
	case "env":
		getenv := s.Getenv
		if getenv == nil {
			getenv = os.Getenv
		}
		b = []byte(getenv(ref.Name))
	case "file":
		var err error
		if b, err = os.ReadFile(ref.Name); err != nil {
			return "", err
		}
	case "keychain":
		if s.Run == nil {
			return "", fmt.Errorf("keychain:%s: no Keychain access here", ref.Name)
		}
		svc, acct, _ := strings.Cut(ref.Name, "/")
		args := []string{"find-generic-password", "-s", svc, "-w"}
		if acct != "" {
			args = append(args, "-a", acct)
		}
		var err error
		if b, err = s.Run(ctx, "security", args...); err != nil {
			return "", fmt.Errorf("Keychain item %q: %v", ref.Name, err)
		}
	default:
		return "", fmt.Errorf("unknown secret scheme %q", ref.Scheme)
	}
	tok := strings.TrimSpace(string(b))
	clear(b)
	if tok == "" {
		return "", fmt.Errorf("%s is empty", ref)
	}
	return tok, nil
}

// TokenSource says where a token comes from, for people: "file ~/…",
// "env WEBTOOL_TOKEN" or "keychain agentyard-a2a". Never the value.
func TokenSource(dir, home string, ref *config.SecretRef) string {
	if ref == nil {
		return "file " + config.AbbrevPath(TokenFile(dir), home) + " (generated)"
	}
	if ref.Scheme == "file" {
		return "file " + config.AbbrevPath(ref.Name, home)
	}
	return ref.Scheme + " " + ref.Name
}

// EnsureToken is the endpoint token: a2a.token's secret, or the default
// file, which is generated (0600, in a 0700 dir) when it's missing.
// generated says this call wrote it.
func EnsureToken(ctx context.Context, dir string, a *config.A2A, sec Secrets) (tok string, generated bool, err error) {
	if a != nil && a.Token != nil {
		tok, err := sec.Resolve(ctx, *a.Token)
		return tok, false, err
	}
	path := TokenFile(dir)
	tok, err = sec.Resolve(ctx, config.SecretRef{Scheme: "file", Name: path})
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return tok, false, err
	}
	tok, err = NewToken()
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", false, err
	}
	if err := atomicfile.Write(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", false, err
	}
	return tok, true, nil
}

// NewToken makes a random bearer token (256 bits).
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "agentyard-a2a-" + base64.RawURLEncoding.EncodeToString(b), nil
}
