// Package render is the spawn-time writer of every harness's config (§2.1
// step 4): from the host, before the harness starts, it projects the
// credentials the plan binds, opens the harness's config home in the
// agent's state dir, reads the credential placeholder (from the VM, or
// the swap proxy's for a dev container), and has the agent's harness
// adapter merge its planned files into what's there.
//
// Every write is atomic, confined to the config home (os.Root: the guest
// can write there too, so a planted symlink must not redirect a host
// write), and 0600. Host-written files show up as the agent user in the
// guest (virtio-fs id-mapping, P5), so no chown is needed.
package render

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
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

// Renderer renders one agent's harness config at a time, whichever its
// harness.
type Renderer struct {
	VM    VM
	Creds Credentials
	// Home is the agentyard home, where creds keeps the logins' metadata.
	Home string
	Now  func() time.Time
}

var (
	_ driver.Harness  = (*Renderer)(nil)
	_ driver.Relogger = (*Renderer)(nil)
)

// placeholderRE is the shape of a smolvm credential placeholder (P6).
var placeholderRE = regexp.MustCompile(`^SMOL_PLACEHOLDER_[A-Z0-9_]+$`)

// Render writes the agent's config. The VM must be running (the
// placeholder is read from it), and the harness must not be.
func (r *Renderer) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	_ = created // every render rewrites the placeholder, created or not
	return r.render(ctx, s, p, r.fromVM(ctx, p))
}

// RenderWith renders with the placeholders the caller has (a dev
// container's, from the daemon's swap proxy), one for each of the plan's
// credentials, instead of those read from a VM.
func (r *Renderer) RenderWith(ctx context.Context, s *spec.Spec, p *spec.Plan, phs []string) error {
	return r.render(ctx, s, p, held(phs))
}

func held(phs []string) func(int) (string, error) {
	return func(i int) (string, error) {
		if i >= len(phs) {
			return "", nil
		}
		return phs[i], nil
	}
}

// Relogin gives the harness of an agent that runs, in its VM, the host
// logins p binds as they are now (harness.HostLogin.Relogin).
func (r *Renderer) Relogin(ctx context.Context, s *spec.Spec, p *spec.Plan) error {
	if r.Creds != nil {
		if err := r.Creds.Ensure(ctx, s, p); err != nil {
			return err
		}
	}
	return r.relogin(s, p, r.fromVM(ctx, p))
}

// ReloginWith is Relogin with the placeholders the caller has, as
// RenderWith.
func (r *Renderer) ReloginWith(_ context.Context, s *spec.Spec, p *spec.Plan, phs []string) error {
	return r.relogin(s, p, held(phs))
}

func (r *Renderer) relogin(s *spec.Spec, p *spec.Plan, placeholder func(int) (string, error)) error {
	a, err := s.Adapter()
	if err != nil || a.Auth().Host == nil || a.Auth().Host.Relogin == nil {
		return fmt.Errorf("%s takes up a login only as it starts", s.Harness)
	}
	root, err := OpenHome(p.HarnessHome)
	if err != nil {
		return err
	}
	defer root.Close()
	return a.Auth().Host.Relogin(Dir{root}, r.input(a, s, p, placeholder))
}

// input is what an adapter renders from. placeholder is the one of the
// plan's credential i.
func (r *Renderer) input(a harness.Adapter, s *spec.Spec, p *spec.Plan, placeholder func(int) (string, error)) harness.RenderInput {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	return harness.RenderInput{
		AuthMode:    p.AuthMode,
		Credentials: len(p.Credentials),
		Workdir:     s.Workdir(),
		Placeholder: func() (string, error) { return placeholder(0) },
		Login: func() (harness.LoginMeta, error) {
			m, _, err := creds.ReadMetaAt(loginStore(r.Home, a, p))
			return m, err
		},
		Logins: func() ([]harness.ReusedLogin, error) {
			var out []harness.ReusedLogin
			for i, c := range p.Credentials {
				if !c.HostLogin || c.Absent {
					continue
				}
				m, ok, err := creds.ReadMetaAt(creds.StoreAt(c.File, c.Account))
				if err != nil {
					return nil, err
				}
				if !ok {
					continue // nothing was projected
				}
				ph, err := placeholder(i)
				if err != nil {
					return nil, err
				}
				if ph != "" {
					out = append(out, harness.ReusedLogin{Account: c.Account, Placeholder: ph, Meta: m})
				}
			}
			return out, nil
		},
		Now: now(),
	}
}

func (r *Renderer) render(ctx context.Context, s *spec.Spec, p *spec.Plan, placeholder func(int) (string, error)) error {
	a, err := s.Adapter()
	if err != nil {
		return err
	}
	if p.HarnessHome == "" {
		return fmt.Errorf("the plan renders no %s config", a.Info().Short)
	}
	files := make([]harness.File, 0, len(p.Render))
	for _, f := range p.Render {
		rel, err := filepath.Rel(p.HarnessHome, f.Path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("rendered file %s is outside %s", f.Path, p.HarnessHome)
		}
		files = append(files, harness.File{Path: f.Path, Rel: filepath.ToSlash(rel), Purpose: f.Purpose, Content: f.Content, Merge: f.Merge})
	}
	if r.Creds != nil {
		if err := r.Creds.Ensure(ctx, s, p); err != nil {
			return fmt.Errorf("credentials: %w", err)
		}
		progress.From(ctx).Begin(progress.StepRender) // the rest is the render step
	}
	root, err := OpenHome(p.HarnessHome)
	if err != nil {
		return err
	}
	defer root.Close()
	if f := p.Runs; f != nil {
		bin, err := OpenHome(filepath.Dir(f.Path))
		if err != nil {
			return err
		}
		defer bin.Close()
		if err := sys.WriteAtomicIn(bin, filepath.Base(f.Path), []byte(f.Content), 0o755); err != nil {
			return err
		}
	}
	if r.Home != "" {
		if err := r.started(a, s, p); err != nil {
			return err
		}
	}
	return a.Render(Dir{root}, files, r.input(a, s, p, placeholder))
}

// started has the agent's hooks and its MCP server use the plugin that it's
// started with (plugins.Started).
func (r *Renderer) started(a harness.Adapter, s *spec.Spec, p *spec.Plan) error {
	state, err := OpenState(s.StateDir(r.Home))
	if err != nil {
		return err
	}
	defer state.Close()
	guest := ""
	if p.Isolation != spec.IsolationNone {
		guest = filepath.Join(r.Home, "guest")
	}
	return plugins.Started(state, r.Home, guest, spec.GuestMount, a)
}

// OpenHome makes a config home (0700, in a 0700 state dir) and opens it
// as a root. If the guest replaced it with a symlink, the link is
// removed: the host follows it into its own filesystem, never the
// guest's.
func OpenHome(dir string) (*os.Root, error) { return openIn(filepath.Dir(dir), filepath.Base(dir)) }

// OpenState opens an agent's state dir as OpenHome does a home in it. A
// subagent's is in what its main agent's sandbox can write to as well.
func OpenState(dir string) (*os.Root, error) { return openIn(dir, ".") }

func openIn(state, name string) (*os.Root, error) {
	root, rel := spec.StateRoot(state)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, err
	}
	sr, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	at := path.Join(rel, name)
	if at == "." {
		return sr, nil
	}
	defer sr.Close()
	if err := (Dir{sr}).MkdirAll(at); err != nil {
		return nil, err
	}
	return sr.OpenRoot(at)
}

// fromVM reads the placeholder of p's credential i from the agent's VM.
func (r *Renderer) fromVM(ctx context.Context, p *spec.Plan) func(int) (string, error) {
	return func(i int) (string, error) {
		if i >= len(p.Credentials) {
			return "", errors.New("no credential binding in the plan")
		}
		env := p.Credentials[i].Env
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
}

// Dir is a config home opened as a root (harness.Dir).
type Dir struct{ Root *os.Root }

var _ harness.Dir = Dir{}

func (d Dir) Read(rel string) ([]byte, bool, error) { return sys.ReadRegular(d.Root, rel) }

func (d Dir) Write(rel string, b []byte) error {
	if dir := path.Dir(rel); dir != "." {
		if err := d.MkdirAll(dir); err != nil {
			return err
		}
	}
	return sys.WriteAtomicIn(d.Root, rel, b, 0o600)
}

func (d Dir) Remove(rel string) error {
	if err := d.Root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d Dir) Rename(from, to string) error { return d.Root.Rename(from, to) }

// MkdirAll makes a dir path inside the root, replacing any non-dir in the
// way (a guest-planted symlink or file).
func (d Dir) MkdirAll(dir string) error {
	cur := ""
	for part := range strings.SplitSeq(dir, "/") {
		cur = path.Join(cur, part)
		if fi, err := d.Root.Lstat(cur); err == nil && !fi.IsDir() {
			if err := d.Root.Remove(cur); err != nil {
				return err
			}
		}
		if err := d.Root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// loginStore is where the plan's reused host login is (its first HostLogin
// credential's file; without one, the harness's one login).
func loginStore(home string, a harness.Adapter, p *spec.Plan) creds.Store {
	for _, c := range p.Credentials {
		if c.HostLogin {
			return creds.StoreAt(c.File, c.Account)
		}
	}
	return creds.StoreOf(home, a)
}
