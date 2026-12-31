package container

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/userns"
)

// Swapper is the swap proxy, as a dev container's render needs it
// (*swapproxy.Proxy).
type Swapper interface {
	BindRoutes(id, prefix, file string, routes []swapproxy.Route) (string, error)
	CAFile() string
	BundleFile() (string, error)
}

// Renderer renders the harness's config with placeholders from the swap
// proxy, one for each of the plan's credentials (*render.Renderer's
// RenderWith and ReloginWith). It fills the credentials first.
type Renderer interface {
	RenderWith(ctx context.Context, s *spec.Spec, p *spec.Plan, phs []string) error
	ReloginWith(ctx context.Context, s *spec.Spec, p *spec.Plan, phs []string) error
}

// Harness renders a dev container agent's harness: the swap proxy's CA
// and bundle into the trust folder the container mounts, the credential
// bound at the proxy, the harness's config with its placeholder, and the
// env file the launch sources.
type Harness struct {
	Home      string
	Config    Renderer
	Swap      func(ctx context.Context) (Swapper, error)
	LoginUsed func(harness string) // the agent relies on the daemon's login: keep it fresh
}

var (
	_ driver.Harness  = Harness{}
	_ driver.Relogger = Harness{}
)

// bind has the swap proxy swap in each of p's credentials, and returns
// their placeholders.
func bind(px Swapper, p *spec.Plan) ([]string, error) {
	phs := make([]string, len(p.Credentials))
	for i, c := range p.Credentials {
		var err error
		if phs[i], err = px.BindRoutes(filepath.Base(c.File), c.Prefix, c.File, swapproxy.RoutesOf(c.Hosts, c.Paths)); err != nil {
			return nil, err
		}
	}
	return phs, nil
}

// Relogin is driver.Relogger's.
func (h Harness) Relogin(ctx context.Context, s *spec.Spec, p *spec.Plan) error {
	if p.Container == nil || h.Swap == nil || h.Config == nil {
		return errors.New("not a dev container this daemon can give logins to")
	}
	px, err := h.Swap(ctx)
	if err != nil {
		return fmt.Errorf("the swap proxy: %w", err)
	}
	phs, err := bind(px, p)
	if err != nil {
		return err
	}
	if err := h.Config.ReloginWith(ctx, s, p, phs); err != nil {
		return err
	}
	if h.LoginUsed != nil {
		h.LoginUsed(s.LoginName())
	}
	if sh := p.Container.Shared; sh != nil {
		return userns.Share(p.HarnessHome, sh.UID, true)
	}
	return nil
}

func (h Harness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, _ bool) error {
	if p.Container == nil {
		return errors.New("not a dev container plan")
	}
	if h.Swap == nil || h.Config == nil {
		return errors.New("this daemon has no swap proxy for dev containers")
	}
	px, err := h.Swap(ctx)
	if err != nil {
		return fmt.Errorf("the swap proxy: %w", err)
	}
	if err := writeTrust(h.Home, px); err != nil {
		return fmt.Errorf("the swap proxy's CA for the container: %w", err)
	}
	phs, err := bind(px, p)
	if err != nil {
		return err
	}
	lines := []string{"# written by agentyard at each start: placeholders, never a credential"}
	for i, c := range p.Credentials {
		if c.InEnvFile {
			lines = append(lines, c.Env+"='"+phs[i]+"'")
		}
	}
	if err := h.Config.RenderWith(ctx, s, p, phs); err != nil {
		return err
	}
	if s.Auth.Mode != spec.AuthAPIKey && h.LoginUsed != nil {
		h.LoginUsed(s.LoginName())
	}
	// The state dir is the agent's to write too: never follow a link it left.
	root, err := render.OpenState(filepath.Dir(p.Container.EnvFile))
	if err != nil {
		return err
	}
	defer root.Close()
	if err := sys.WriteAtomicIn(root, filepath.Base(p.Container.EnvFile), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if sh := p.Container.Shared; sh != nil {
		// Rootless Docker: what was just written is this user's only.
		return userns.Share(filepath.Dir(p.Container.EnvFile), sh.UID, true)
	}
	return nil
}

// writeTrust copies the proxy's CA and trust bundle (never its key) into
// the folder every container mounts read-only.
func writeTrust(home string, px Swapper) error {
	dir := spec.ContainerTrustDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ca, err := os.ReadFile(px.CAFile())
	if err != nil {
		return err
	}
	if err := sys.WriteAtomic(filepath.Join(dir, "ca.pem"), ca, 0o644); err != nil {
		return err
	}
	bf, err := px.BundleFile()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(bf)
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(dir, "bundle.pem"), b, 0o644)
}
