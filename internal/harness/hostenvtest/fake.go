// Package hostenvtest is a fake harness.HostEnv for adapters' tests: a
// host with fake files, variables, OS store items and helpers, on any
// GOOS, that never touches the real machine.
package hostenvtest

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// Fake is a host. Files are keyed by slash path under Home ("~/" is
// optional) or absolute; Secrets by the item's key on its OS (Key).
type Fake struct {
	OS, HomeDir string
	Env         map[string]string
	Files       map[string]string
	Secrets     map[string]string
	// Helpers are a key helper's output by command line.
	Helpers map[string]string
	// Asked records each Secret and Shell call, in order.
	Asked []string
}

var _ harness.HostEnv = (*Fake)(nil)

// New is a fake host on goos with its home at home.
func New(goos, home string) *Fake {
	return &Fake{OS: goos, HomeDir: home, Env: map[string]string{}, Files: map[string]string{}, Secrets: map[string]string{}, Helpers: map[string]string{}}
}

func (f *Fake) GOOS() string           { return f.OS }
func (f *Fake) Home() string           { return f.HomeDir }
func (f *Fake) Getenv(k string) string { return f.Env[k] }

// Abs is p as ReadFile looks it up.
func (f *Fake) Abs(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	p = strings.TrimPrefix(p, "~/")
	if strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':') {
		return path.Clean(p)
	}
	return path.Join(strings.ReplaceAll(f.HomeDir, `\`, "/"), p)
}

func (f *Fake) ReadFile(p string) ([]byte, error) {
	if v, ok := f.Files[f.Abs(p)]; ok {
		return []byte(v), nil
	}
	return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
}

// Put adds a file (relative to the home, or absolute).
func (f *Fake) Put(p, content string) { f.Files[f.Abs(p)] = content }

// Key is how an item is found on goos: the Keychain's service/account,
// the Credential Manager's target, the Secret Service's attributes.
func Key(goos string, it harness.SecretItem) string {
	switch goos {
	case "darwin":
		return "keychain:" + it.Service + "/" + it.Account
	case "windows":
		return "wincred:" + it.Target
	}
	return "secret-service:" + strings.Join(it.Attrs, "=")
}

func (f *Fake) Secret(_ context.Context, it harness.SecretItem) ([]byte, error) {
	k := Key(f.OS, it)
	f.Asked = append(f.Asked, k)
	if v, ok := f.Secrets[k]; ok {
		return []byte(v), nil
	}
	if f.OS == "darwin" && it.Account == "" {
		// The Keychain finds an item by service alone.
		for sk, v := range f.Secrets {
			if strings.HasPrefix(sk, "keychain:"+it.Service+"/") {
				return []byte(v), nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %s", harness.ErrNoLogin, k)
}

func (f *Fake) Shell(_ context.Context, line string) ([]byte, error) {
	f.Asked = append(f.Asked, "shell:"+line)
	if v, ok := f.Helpers[line]; ok {
		return []byte(v + "\n"), nil
	}
	return nil, fmt.Errorf("exit status 1")
}
