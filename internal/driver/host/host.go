// Package host is the backend for machines with no sandbox: the agent runs
// on the host itself, as the user, without isolation (setup's
// SandboxNone). It fills the broker's VM, Templates and Harness slots so
// the spawn path stays one path: there's no VM to make (it always
// "exists" and runs), no template to build (the machine's own toolchain),
// and the harness config is written as the plan rendered it (a file whose
// merge rule is harness.MergeTop joins what's there by its top-level
// keys).
package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

// Name is the one "machine" every unisolated agent runs on.
const Name = spec.HostMachine

// VM is the host as an always-running machine.
type VM struct{}

var _ driver.VM = VM{}

// loopbackNoProxy is an unisolated agent's NO_PROXY: this machine only.
const loopbackNoProxy = "localhost,127.0.0.1,::1"

func (VM) Machine(_ context.Context, name string) (driver.Machine, error) {
	return driver.Machine{Name: name, Exists: true, Running: true}, nil
}

func (VM) Create(context.Context, []string) error { return nil }
func (VM) Start(context.Context, string) error    { return nil }
func (VM) Stop(context.Context, string) error     { return nil }
func (VM) Delete(context.Context, string) error   { return nil }

// Exec runs argv on the host (the broker writes badges to the harness's
// tty with it).
func (VM) Exec(ctx context.Context, _ string, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	out, err := proc.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

// Templates has nothing to build: the machine's own toolchain is used.
type Templates struct{}

var _ driver.Templates = Templates{}

func (Templates) Have(context.Context, spec.TemplatePlan) (bool, error) { return true, nil }
func (Templates) Build(context.Context, spec.TemplatePlan) error        { return nil }

// Harness writes the plan's rendered files as they are (private to the
// user). When the plan binds credentials (the account has no login of the
// harness of its own, or the spec forwards one or names a key), it fills them as
// a VM agent's are (Creds) and binds each at the swap proxy: the harness
// gets a placeholder, from the env file the launch sources. A plan with a
// login file (harness.MergeLogin: the harness reads its login from a file
// in its config home, not a variable) is rendered by its adapter instead
// (Config), with the placeholder, merging into what the harness keeps
// there.
type Harness struct {
	Creds Credentials
	// Config renders an adapter's files with a placeholder
	// (*render.Renderer's RenderWith, with no Creds of its own: they are
	// filled here first).
	Config Renderer
	Swap   func(ctx context.Context) (Swapper, error)
	// LoginUsed: an agent now relies on the daemon's host login, so keep
	// it fresh (the refresh loop).
	LoginUsed func(harness string)
}

// Credentials fills a plan's credential files (*creds.Projector).
type Credentials interface {
	Ensure(ctx context.Context, s *spec.Spec, p *spec.Plan) error
}

// Renderer renders a plan's harness config with a placeholder.
type Renderer interface {
	RenderWith(ctx context.Context, s *spec.Spec, p *spec.Plan, ph string) error
}

// Swapper is the swap proxy (*swapproxy.Proxy).
type Swapper interface {
	BindRoutes(id, prefix, file string, routes []swapproxy.Route) (string, error)
	URL() string
	CAFile() string
	BundleFile() (string, error)
}

var _ driver.Harness = Harness{}

func (h Harness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, _ bool) error {
	login := slices.ContainsFunc(p.Render, func(f spec.RenderedFile) bool { return f.Merge == harness.MergeLogin })
	if login && h.Config == nil {
		return errors.New("this daemon can't render a harness login file for an unisolated agent")
	}
	if !login {
		for _, f := range p.Render {
			content := f.Content
			if f.Merge == harness.MergeTop {
				var err error
				if content, err = mergeTop(f.Path, content); err != nil {
					return err
				}
			}
			if err := writePrivate(f.Path, content); err != nil {
				return err
			}
		}
	}
	if p.HostEnv == "" {
		if login {
			return h.Config.RenderWith(ctx, s, p, "")
		}
		return nil
	}
	lines, ph, err := h.swapEnv(ctx, s, p)
	if err != nil {
		return err
	}
	if login {
		if err := h.Config.RenderWith(ctx, s, p, ph); err != nil {
			return err
		}
	}
	return writePrivate(p.HostEnv, strings.Join(lines, "\n")+"\n")
}

// swapEnv is the env file's lines: the proxy, then each credential's
// placeholder (ph is the first's). With no login to reuse or forward (and
// none asked for by name), it's empty, and the harness asks for its own
// login in its window.
func (h Harness) swapEnv(ctx context.Context, s *spec.Spec, p *spec.Plan) (lines []string, ph string, err error) {
	lines = []string{"# written by agentyard at each start: placeholders, never a credential"}
	if h.Creds == nil || h.Swap == nil {
		return nil, "", errors.New("this daemon has no swap proxy for an unisolated agent's credentials")
	}
	if err := h.Creds.Ensure(ctx, s, p); err != nil {
		if errors.Is(err, creds.ErrNoLogin) && s.Auth.Mode == spec.AuthReuse && !s.Auth.Forward {
			if a, ok := harness.Get(s.Harness); ok && a.Auth().Host != nil && a.Auth().Host.Text.NoHostLogin != "" {
				progress.From(ctx).Warn(progress.StepCreds, fmt.Sprintf(a.Auth().Host.Text.NoHostLogin, err.Error()), map[string]any{"kind": "login"})
				return lines, "", nil
			}
		}
		return nil, "", err
	}
	if s.Auth.Mode == spec.AuthReuse && h.LoginUsed != nil {
		h.LoginUsed(s.Harness)
	}
	px, err := h.Swap(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("the swap proxy: %w", err)
	}
	// Every runtime's way to the proxy and to trusting its CA (the set
	// agent-sandbox.nix and nono settle on): Node's own fetch follows the
	// proxy variables only with NODE_USE_ENV_PROXY (Node 24+); OpenSSL,
	// curl, Python and Go read the bundle, which keeps the usual roots.
	// NO_PROXY is this machine's loopback only, as in a container
	// (spec/container.go): the user's own could let a harness API host
	// skip the swap, and with none a Node harness sent plain HTTP to a
	// local server (a dev server, a local model) through the proxy, which
	// takes only CONNECT and answered 405.
	lines = append(lines,
		"HTTPS_PROXY="+shq(px.URL()), "https_proxy="+shq(px.URL()),
		"NODE_USE_ENV_PROXY=1",
		"NODE_EXTRA_CA_CERTS="+shq(px.CAFile()),
		"NO_PROXY="+shq(loopbackNoProxy), "no_proxy="+shq(loopbackNoProxy),
		"unset HTTP_PROXY http_proxy ALL_PROXY all_proxy")
	if b, err := px.BundleFile(); err == nil {
		for _, v := range []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE"} {
			lines = append(lines, v+"="+shq(b))
		}
	}
	if len(p.HostUnset) > 0 {
		lines = append(lines, "unset "+strings.Join(p.HostUnset, " "))
	}
	for i, c := range p.Credentials {
		bound, err := px.BindRoutes(filepath.Base(c.File), c.Prefix, c.File, swapproxy.RoutesOf(c.Hosts, c.Paths))
		if err != nil {
			return nil, "", err
		}
		if i == 0 {
			ph = bound
		}
		lines = append(lines, c.Env+"="+shq(bound))
	}
	return lines, ph, nil
}

// mergeTop is content's top-level keys over those of the JSON object at
// path (the harness's own state, which it writes back), the rest kept. A
// file that's missing or isn't a JSON object is replaced.
func mergeTop(path, content string) (string, error) {
	var ours map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &ours); err != nil {
		return "", fmt.Errorf("planned %s isn't a JSON object: %v", filepath.Base(path), err)
	}
	cur := map[string]json.RawMessage{}
	if b, err := os.ReadFile(path); err == nil {
		// A harness may write JSON with comments: what doesn't parse is
		// replaced (as the harness would).
		if json.Unmarshal(bytes.TrimSpace(stripLineComments(b)), &cur) != nil || cur == nil {
			cur = map[string]json.RawMessage{}
		}
	}
	for k, v := range ours {
		cur[k] = v
	}
	out, err := json.MarshalIndent(cur, "", "  ")
	return string(out) + "\n", err
}

// stripLineComments drops whole lines that are // comments (the header a
// harness may write in its JSON).
func stripLineComments(b []byte) []byte {
	var out [][]byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(bytes.TrimSpace(l), []byte("//")) {
			out = append(out, l)
		}
	}
	return bytes.Join(out, []byte("\n"))
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func writePrivate(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
