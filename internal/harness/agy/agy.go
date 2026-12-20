// Package agy is the Google Antigravity CLI (agy) harness adapter's render
// step (§2.1 step 4, P9). From the host, before agy starts, it writes the
// agent's agy home, <state>/gemini, which the template links from
// /home/agent/.gemini (agy has no config-dir variable):
//
//   - antigravity-cli/settings.json: /workspace trusted, modelProvider
//     gemini with an API key (removed otherwise), permissions.allow from
//     the spec. Every other key is kept: agy writes its own "always allow"
//     rules here.
//   - antigravity-cli/cache/onboarding.json: the first-run screens done.
//   - config/hooks.json: the named hook "agentyard"; others are kept.
//   - config/mcp_config.json: the spec owns mcpServers (agentyard with the
//     a2a tools eager, plus the spec's servers). It's validated first: agy
//     silently skips a server it can't read.
//   - antigravity-cli/antigravity-oauth-token (auth reuse): the login agy
//     sees, with the VM's credential placeholder as its access token and
//     no refresh token.
//
// The brief and the spec's instructions go in through the SessionStart
// hook's injectSteps (the broker answers the hook), not a file.
//
// Every write is atomic, confined to the agy home (os.Root: the guest can
// write there too), and 0600.
package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// VM reads values from a running VM; *smolvm.CLI implements it.
type VM interface {
	Output(ctx context.Context, name string, o smolvm.ExecOpts, argv []string) ([]byte, error)
}

// Credentials fills the host-only files a plan binds; *creds.Projector
// implements it.
type Credentials interface {
	Ensure(ctx context.Context, s *spec.Spec, p *spec.Plan) error
}

// Renderer renders agy's config for one agent at a time.
type Renderer struct {
	VM    VM
	Creds Credentials
	// Home is the agentyard home, where creds keeps the login's metadata.
	Home string
	Now  func() time.Time
}

var _ driver.Harness = (*Renderer)(nil)

// LoginBackup is where a login made in the VM is moved when an explicit
// auth reuse replaces it, so switching modes never silently loses it.
const LoginBackup = spec.AgyToken + ".agentyard-login-backup"

// placeholderRE is the shape of a smolvm credential placeholder (P6).
var placeholderRE = regexp.MustCompile(`^SMOL_PLACEHOLDER_[A-Z0-9_]+$`)

// tokenLife is the expiry written into the VM's placeholder login. It is
// far out on purpose: the real token's lifetime is the host's business.
// smolvm swaps in whatever the host file holds at each request, so the VM
// never needs to know when it changes, and an agy that believed its token
// had expired would try to refresh (it can't: no refresh token, and
// oauth2.googleapis.com is denied) instead of sending it.
const tokenLife = 365 * 24 * time.Hour

// Render writes the agent's agy home. The VM must be running (the
// placeholder is read from it in reuse mode), and agy must not be.
func (r *Renderer) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	files, err := planned(s, p)
	if err != nil {
		return err
	}
	if r.Creds != nil {
		if err := r.Creds.Ensure(ctx, s, p); err != nil {
			return fmt.Errorf("credentials: %w", err)
		}
		progress.From(ctx).Begin(progress.StepRender) // the rest is the render step
	}
	root, err := openHome(spec.AgyConfigDir(s.StateDir(r.Home)))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, d := range []string{"antigravity-cli/cache", "config"} {
		if err := mkdirs(root, d); err != nil {
			return err
		}
	}

	if err := mergeSettings(root, files[spec.AgySettings]); err != nil {
		return err
	}
	if err := writeFile(root, spec.AgyOnboarding, []byte(files[spec.AgyOnboarding].Content)); err != nil {
		return err
	}
	if err := mergeHooks(root, files[spec.AgyHooks]); err != nil {
		return err
	}
	if err := mergeMCP(root, files[spec.AgyMCP]); err != nil {
		return err
	}
	switch p.AuthMode {
	case spec.AuthReuse:
		ph, err := r.placeholder(ctx, p)
		if err != nil {
			return err
		}
		meta, _, err := creds.ReadMetaAt(creds.AgyStore(r.Home))
		if err != nil {
			return err
		}
		if err := r.writeToken(root, ph, meta); err != nil {
			return err
		}
	default:
		// api_key or login: a placeholder login would only fail (and in
		// api_key mode confuse which credential agy uses). A login made in
		// the VM stays.
		if tokenIsOurs(root) {
			if err := root.Remove(spec.AgyToken); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	_ = created // every render rewrites the placeholder, created or not
	return nil
}

// planned finds the plan's rendered agy files by their path in the agy home.
func planned(s *spec.Spec, p *spec.Plan) (map[string]*spec.RenderedFile, error) {
	files := map[string]*spec.RenderedFile{}
	for i := range p.Render {
		f := &p.Render[i]
		for _, name := range []string{spec.AgySettings, spec.AgyOnboarding, spec.AgyHooks, spec.AgyMCP, spec.AgyToken} {
			if strings.HasSuffix(filepath.ToSlash(f.Path), "/gemini/"+name) {
				files[name] = f
			}
		}
	}
	for _, name := range []string{spec.AgySettings, spec.AgyOnboarding, spec.AgyHooks, spec.AgyMCP} {
		if files[name] == nil {
			return nil, fmt.Errorf("the plan renders no agy %s (harness %s)", name, s.Harness)
		}
	}
	return files, nil
}

// openHome makes <state>/gemini (0700) and opens it as a root. If the
// guest replaced it with a symlink, the link is removed: the host follows
// it into its own filesystem, never the guest's.
func openHome(dir string) (*os.Root, error) {
	state := filepath.Dir(dir)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(state, 0o700); err != nil {
		return nil, err
	}
	sr, err := os.OpenRoot(state)
	if err != nil {
		return nil, err
	}
	defer sr.Close()
	name := filepath.Base(dir)
	if fi, err := sr.Lstat(name); err == nil && !fi.IsDir() {
		if err := sr.Remove(name); err != nil {
			return nil, err
		}
	}
	if err := sr.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return sr.OpenRoot(name)
}

// mkdirs makes a dir path inside root, replacing any non-dir in the way
// (a guest-planted symlink or file).
func mkdirs(root *os.Root, dir string) error {
	cur := ""
	for part := range strings.SplitSeq(dir, "/") {
		cur = path.Join(cur, part)
		if fi, err := root.Lstat(cur); err == nil && !fi.IsDir() {
			if err := root.Remove(cur); err != nil {
				return err
			}
		}
		if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

func (r *Renderer) placeholder(ctx context.Context, p *spec.Plan) (string, error) {
	if len(p.Credentials) == 0 {
		return "", errors.New("auth reuse with no credential binding in the plan")
	}
	env := p.Credentials[0].Env
	out, err := r.VM.Output(ctx, p.Instance.Name, smolvm.ExecOpts{}, []string{"sh", "-c", `printf %s "$` + env + `"`})
	if err != nil {
		return "", fmt.Errorf("reading the %s placeholder: %w", env, err)
	}
	ph := strings.TrimSpace(string(out))
	clear(out)
	if !placeholderRE.MatchString(ph) {
		// Never write (or print) whatever it is instead: if the binding
		// were missing, it could be a real secret.
		return "", fmt.Errorf("%s in %s isn't a smolvm placeholder (%d chars); is --credential bound?", env, p.Instance.Name, len(ph))
	}
	return ph, nil
}

// mergeSettings sets agentyard's keys in settings.json and keeps the rest.
// trustedWorkspaces is a union; modelProvider is ours to set or remove;
// permissions.allow is replaced only when the spec has an allow list.
func mergeSettings(root *os.Root, f *spec.RenderedFile) error {
	ours, err := parseObject(f.Content, spec.AgySettings)
	if err != nil {
		return err
	}
	cur := readObject(root, spec.AgySettings)
	trusted, _ := cur["trustedWorkspaces"].([]any)
	for _, w := range ours["trustedWorkspaces"].([]any) {
		if !slices.Contains(trusted, w) {
			trusted = append(trusted, w)
		}
	}
	cur["trustedWorkspaces"] = trusted
	if mp, ok := ours["modelProvider"]; ok {
		cur["modelProvider"] = mp
	} else {
		delete(cur, "modelProvider")
	}
	if pv, ok := ours["permissions"].(map[string]any); ok {
		perms, _ := cur["permissions"].(map[string]any)
		if perms == nil {
			perms = map[string]any{}
		}
		perms["allow"] = pv["allow"]
		cur["permissions"] = perms
	}
	return writeJSON(root, spec.AgySettings, cur)
}

// mergeHooks replaces the named hook "agentyard" and keeps the others (the
// user's own, added in the VM).
func mergeHooks(root *os.Root, f *spec.RenderedFile) error {
	ours, err := parseObject(f.Content, spec.AgyHooks)
	if err != nil {
		return err
	}
	cur := readObject(root, spec.AgyHooks)
	cur["agentyard"] = ours["agentyard"]
	return writeJSON(root, spec.AgyHooks, cur)
}

// mergeMCP writes the spec's mcpServers, keeping any other top-level keys.
func mergeMCP(root *os.Root, f *spec.RenderedFile) error {
	ours, err := parseObject(f.Content, spec.AgyMCP)
	if err != nil {
		return err
	}
	if err := ValidateMCP(ours); err != nil {
		return err
	}
	cur := readObject(root, spec.AgyMCP)
	cur["mcpServers"] = ours["mcpServers"]
	return writeJSON(root, spec.AgyMCP, cur)
}

// ValidateMCP checks what agy needs of mcp_config.json, since it skips a
// server it can't read with only a log line (P9): each server has a
// command or a serverUrl, timeoutSeconds is a positive number, and tools
// maps names to objects (a bare {"eager": true} at the tools level makes
// agy skip the whole server).
func ValidateMCP(cfg map[string]any) error {
	servers, ok := cfg["mcpServers"].(map[string]any)
	if !ok {
		return errors.New("mcp_config.json: mcpServers isn't an object")
	}
	for name, v := range servers {
		srv, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("mcp_config.json: server %s isn't an object", name)
		}
		cmd, _ := srv["command"].(string)
		url, _ := srv["serverUrl"].(string)
		if cmd == "" && url == "" {
			return fmt.Errorf("mcp_config.json: server %s has neither command nor serverUrl", name)
		}
		if t, ok := srv["timeoutSeconds"]; ok {
			if n, ok := t.(float64); !ok || n <= 0 {
				return fmt.Errorf("mcp_config.json: server %s: timeoutSeconds must be a positive number", name)
			}
		}
		if tools, ok := srv["tools"]; ok {
			tm, ok := tools.(map[string]any)
			if !ok {
				return fmt.Errorf("mcp_config.json: server %s: tools must map tool names to settings", name)
			}
			for tn, tv := range tm {
				if _, ok := tv.(map[string]any); !ok {
					return fmt.Errorf("mcp_config.json: server %s: tools.%s must be an object like {\"eager\": true}", name, tn)
				}
			}
		}
	}
	return nil
}

// writeToken writes the login agy sees in reuse mode: agy's own record
// (the Keychain item's JSON) with the placeholder as the access token, no
// refresh token, and the login's auth_method and account copied. A login
// made in the VM is moved aside first, not overwritten.
func (r *Renderer) writeToken(root *os.Root, ph string, m creds.Meta) error {
	if ph == "" {
		return errors.New("no credential placeholder to render")
	}
	if b, ok, err := atomicfile.ReadRegular(root, spec.AgyToken); err == nil && ok && len(bytes.TrimSpace(b)) > 0 && !bytes.Contains(b, []byte(`"SMOL_PLACEHOLDER_`)) {
		clear(b)
		if err := root.Rename(spec.AgyToken, LoginBackup); err != nil {
			return fmt.Errorf("moving the VM's own agy login aside: %w", err)
		}
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	tt := m.TokenType
	if tt == "" {
		tt = "Bearer"
	}
	tok := map[string]any{
		"access_token": ph,
		"token_type":   tt,
		"expiry":       now().Add(tokenLife).UTC().Format(time.RFC3339),
		"expires_in":   int(tokenLife.Seconds()),
	}
	rec := map[string]any{"token": tok}
	if m.AuthMethod != "" {
		rec["auth_method"] = m.AuthMethod
	}
	if m.Email != "" {
		rec["id_token_email"] = m.Email
	}
	return writeJSON(root, spec.AgyToken, rec)
}

// tokenIsOurs reports whether the agy home's token file is agentyard's
// placeholder login.
func tokenIsOurs(root *os.Root) bool {
	b, ok, err := atomicfile.ReadRegular(root, spec.AgyToken)
	defer clear(b)
	return err == nil && ok && bytes.Contains(b, []byte(`"SMOL_PLACEHOLDER_`))
}

func parseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not an object. Numbers stay json.Number.
func readObject(root *os.Root, name string) map[string]any {
	b, ok, err := atomicfile.ReadRegular(root, name)
	if err != nil || !ok {
		return map[string]any{}
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v map[string]any
	if d.Decode(&v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

func writeJSON(root *os.Root, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(root, name, append(b, '\n'))
}

func writeFile(root *os.Root, name string, b []byte) error {
	return atomicfile.WriteIn(root, name, b, 0o600)
}
