// Package claude is the Claude Code harness adapter's render step (§2.1
// step 4): from the host, before the harness starts, it writes the agent's
// $CLAUDE_CONFIG_DIR (<state>/claude, mounted at /state/claude):
//
//   - settings.json: agentyard's hooks, permission mode, disableAutoMode
//     when permissions are skipped, and env. Other keys are kept.
//   - .claude.json: merged into what's there (session history, tips, …):
//     onboarding done, the workdir trusted, the MCP servers.
//   - CLAUDE.md: the spec's instructions.
//   - .credentials.json (auth reuse): the VM's credential placeholder as
//     the accessToken, the login's non-secret fields, no refresh token.
//
// Every write is atomic, confined to the state dir (os.Root: the guest can
// write there too, so a planted symlink must not redirect a host write),
// and 0600. Host-written files show up as the agent user in the guest
// (virtio-fs id-mapping, P5), so no chown is needed.
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

// Renderer renders Claude's config for one agent at a time.
type Renderer struct {
	VM    VM
	Creds Credentials
	// Home is the agentyard home, where creds keeps the login's metadata.
	Home string
	Now  func() time.Time
}

var _ driver.Harness = (*Renderer)(nil)

// Rendered file names in $CLAUDE_CONFIG_DIR.
const (
	settingsName    = "settings.json"
	claudeJSONName  = ".claude.json"
	instructionName = "CLAUDE.md"
	credentialsName = ".credentials.json"
)

// instructionsHeader marks a CLAUDE.md agentyard wrote, so it's removed
// again when the spec drops its instructions.
const instructionsHeader = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

// placeholderRE is the shape of a smolvm credential placeholder (P6).
var placeholderRE = regexp.MustCompile(`^SMOL_PLACEHOLDER_[A-Z0-9_]+$`)

// Render writes the agent's config. The VM must be running (the
// placeholder is read from it), and the harness must not be.
func (r *Renderer) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	_ = created // every render rewrites the placeholder, created or not
	return r.render(ctx, s, p, func() (string, error) { return r.placeholder(ctx, p) })
}

// RenderWith renders with a placeholder the caller has (a dev container's,
// from the daemon's swap proxy) instead of one read from a VM.
func (r *Renderer) RenderWith(ctx context.Context, s *spec.Spec, p *spec.Plan, ph string) error {
	return r.render(ctx, s, p, func() (string, error) { return ph, nil })
}

func (r *Renderer) render(ctx context.Context, s *spec.Spec, p *spec.Plan, placeholder func() (string, error)) error {
	cfg, files, err := planned(p)
	if err != nil {
		return err
	}
	if r.Creds != nil {
		if err := r.Creds.Ensure(ctx, s, p); err != nil {
			return fmt.Errorf("credentials: %w", err)
		}
		progress.From(ctx).Begin(progress.StepRender) // the rest is the render step
	}
	root, err := openConfigDir(cfg)
	if err != nil {
		return err
	}
	defer root.Close()

	// The placeholder is minted per create but stable for the machine's
	// life; reading it every start (one exec, ~30 ms) also repairs a
	// state dir that was reset or a file the guest changed.
	var ph string
	if len(p.Credentials) > 0 {
		if ph, err = placeholder(); err != nil {
			return err
		}
	}

	if err := mergeSettings(root, files[settingsName]); err != nil {
		return err
	}
	if err := mergeClaudeJSON(root, files[claudeJSONName], s.Workdir(), ph, s.Auth.Mode == spec.AuthAPIKey); err != nil {
		return err
	}
	if err := writeInstructions(root, files[instructionName]); err != nil {
		return err
	}
	switch s.Auth.Mode {
	case spec.AuthReuse, spec.AuthLogin: // login in a VM: reuse (PlanSpawn says so)
		meta, _, err := creds.ReadMeta(r.Home)
		if err != nil {
			return err
		}
		if err := r.writeCredentials(root, ph, meta); err != nil {
			return err
		}
	case spec.AuthAPIKey:
		// An API key and a credentials file together: the key wins, so a
		// stale login file would only confuse (§6).
		if err := root.Remove(credentialsName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// planned finds the config dir and the plan's rendered contents by name.
func planned(p *spec.Plan) (string, map[string]*spec.RenderedFile, error) {
	files := map[string]*spec.RenderedFile{}
	cfg := ""
	for i := range p.Render {
		f := &p.Render[i]
		dir := filepath.Dir(f.Path)
		if cfg == "" {
			cfg = dir
		} else if dir != cfg {
			return "", nil, fmt.Errorf("rendered files in two dirs: %s and %s", cfg, dir)
		}
		files[filepath.Base(f.Path)] = f
	}
	if cfg == "" || files[settingsName] == nil || files[claudeJSONName] == nil {
		return "", nil, errors.New("the plan renders no Claude settings")
	}
	return cfg, files, nil
}

// openConfigDir makes <state>/claude (0700) and opens it as a root. If the
// guest replaced it with a symlink, the link is removed: the host follows
// it into its own filesystem, never the guest's.
func openConfigDir(cfg string) (*os.Root, error) {
	state := filepath.Dir(cfg)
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
	name := filepath.Base(cfg)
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

func (r *Renderer) placeholder(ctx context.Context, p *spec.Plan) (string, error) {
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

// mergeSettings replaces agentyard's keys in settings.json and keeps the
// rest (the user may have changed settings in the VM).
func mergeSettings(root *os.Root, f *spec.RenderedFile) error {
	var ours map[string]any
	if err := json.Unmarshal([]byte(f.Content), &ours); err != nil {
		return fmt.Errorf("planned settings.json: %w", err)
	}
	cur := readObject(root, settingsName)
	for k, v := range ours {
		cur[k] = v
	}
	return writeJSON(root, settingsName, cur)
}

// mergeClaudeJSON merges the seed into .claude.json, keeping Claude's own
// state (projects' history, tips, caches). theme is only a default.
func mergeClaudeJSON(root *os.Root, f *spec.RenderedFile, workdir, ph string, apiKey bool) error {
	var seed map[string]any
	if err := json.Unmarshal([]byte(f.Content), &seed); err != nil {
		return fmt.Errorf("planned .claude.json: %w", err)
	}
	cur := readObject(root, claudeJSONName)
	for k, v := range seed {
		switch k {
		case "theme":
			if _, ok := cur[k]; !ok {
				cur[k] = v
			}
		case "projects":
			projects, _ := cur[k].(map[string]any)
			if projects == nil {
				projects = map[string]any{}
			}
			for dir, pv := range v.(map[string]any) {
				p, _ := projects[dir].(map[string]any)
				if p == nil {
					p = map[string]any{}
				}
				for pk, pvv := range pv.(map[string]any) {
					p[pk] = pvv
				}
				projects[dir] = p
			}
			cur[k] = projects
		case "customApiKeyResponses":
			// Claude asks once to approve a custom key, keyed on its last
			// 20 characters: the placeholder's, new at every create.
			if apiKey && ph != "" {
				resp, _ := cur[k].(map[string]any)
				if resp == nil {
					resp = map[string]any{}
				}
				approved, _ := resp["approved"].([]any)
				last := ph[max(0, len(ph)-20):]
				if !containsAny(approved, last) {
					approved = append(approved, last)
				}
				resp["approved"] = approved
				cur[k] = resp
			}
		default:
			cur[k] = v
		}
	}
	return writeJSON(root, claudeJSONName, cur)
}

func writeInstructions(root *os.Root, f *spec.RenderedFile) error {
	if f != nil && f.Content != "" {
		return atomicfile.WriteIn(root, instructionName, []byte(instructionsHeader+f.Content), 0o600)
	}
	b, ok, err := atomicfile.ReadRegular(root, instructionName)
	if err != nil || !ok || !bytes.HasPrefix(b, []byte(instructionsHeader)) {
		return err // not ours: leave it
	}
	return root.Remove(instructionName)
}

// writeCredentials writes the login Claude sees: the placeholder as the
// access token, no refresh token (so Claude never tries to refresh: P6),
// and expiresAt a year out (the real expiry is the host's business).
func (r *Renderer) writeCredentials(root *os.Root, ph string, m creds.Meta) error {
	if ph == "" {
		return errors.New("no credential placeholder to render")
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	oauth := map[string]any{
		"accessToken": ph,
		"expiresAt":   now().Add(365 * 24 * time.Hour).UnixMilli(),
		"scopes":      m.Scopes,
	}
	if len(m.Scopes) == 0 {
		oauth["scopes"] = []string{"user:inference", "user:profile"}
	}
	for k, v := range map[string]string{"subscriptionType": m.SubscriptionType, "subscriptionTypeSource": m.SubscriptionTypeSource, "rateLimitTier": m.RateLimitTier} {
		if v != "" {
			oauth[k] = v
		}
	}
	return writeJSON(root, credentialsName, map[string]any{"claudeAiOauth": oauth})
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not an object (Claude rewrites a broken file anyway).
// Numbers stay json.Number.
func readObject(root *os.Root, name string) map[string]any {
	b, ok, err := atomicfile.ReadRegular(root, name)
	if err != nil || !ok {
		return map[string]any{}
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // keep Claude's numbers (ms timestamps, counters) exact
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
	return atomicfile.WriteIn(root, name, append(b, '\n'), 0o600)
}

func containsAny(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
