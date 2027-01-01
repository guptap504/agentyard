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

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/sys"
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
	out, err := sys.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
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
	// Config renders an adapter's files with the placeholders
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

// Renderer renders a plan's harness config with placeholders, one for each
// of its credentials.
type Renderer interface {
	RenderWith(ctx context.Context, s *spec.Spec, p *spec.Plan, phs []string) error
	ReloginWith(ctx context.Context, s *spec.Spec, p *spec.Plan, phs []string) error
}

// Swapper is the swap proxy (*swapproxy.Proxy).
type Swapper interface {
	BindRoutes(id, prefix, file string, routes []swapproxy.Route) (string, error)
	URL() string
	CAFile() string
	BundleFile() (string, error)
}

var (
	_ driver.Harness  = Harness{}
	_ driver.Relogger = Harness{}
)

// Relogin is driver.Relogger's.
func (h Harness) Relogin(ctx context.Context, s *spec.Spec, p *spec.Plan) error {
	if h.Creds == nil || h.Swap == nil || h.Config == nil || p.HostEnv == "" && len(p.Credentials) > 0 {
		return errors.New("this daemon has no swap proxy for an unisolated agent's credentials")
	}
	phs := make([]string, len(p.Credentials))
	px, err := h.Swap(ctx)
	if err != nil {
		return fmt.Errorf("the swap proxy: %w", err)
	}
	if err := bind(px, p, phs); err != nil {
		return err
	}
	if err := h.Creds.Ensure(ctx, s, p); err != nil {
		return err
	}
	if h.LoginUsed != nil {
		h.LoginUsed(s.LoginName())
	}
	return h.Config.ReloginWith(ctx, s, p, phs)
}

// bind has the swap proxy swap in each of p's credentials, and puts their
// placeholders in phs.
func bind(px Swapper, p *spec.Plan, phs []string) error {
	for i, c := range p.Credentials {
		ph, err := px.BindRoutes(filepath.Base(c.File), c.Prefix, c.File, swapproxy.RoutesOf(c.Hosts, c.Paths))
		if err != nil {
			return err
		}
		phs[i] = ph
	}
	return nil
}

func (h Harness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, _ bool) error {
	login := slices.ContainsFunc(p.Render, func(f spec.RenderedFile) bool { return f.Merge == harness.MergeLogin })
	if login && h.Config == nil {
		return errors.New("this daemon can't render a harness login file for an unisolated agent")
	}
	if !login {
		for _, f := range p.Render {
			content := f.Content
			if f.Merge == harness.MergeTop || f.Merge == harness.MergeDeep {
				var err error
				if content, err = mergeInto(f.Path, content, f.Merge == harness.MergeDeep); err != nil {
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
			return h.Config.RenderWith(ctx, s, p, nil)
		}
		return nil
	}
	lines, phs, err := h.swapEnv(ctx, s, p)
	if err != nil {
		return err
	}
	if login {
		if err := h.Config.RenderWith(ctx, s, p, phs); err != nil {
			return err
		}
	}
	return writePrivate(p.HostEnv, strings.Join(lines, "\n")+"\n")
}

// swapEnv is the env file's lines: the proxy, then each credential's
// placeholder (phs).
func (h Harness) swapEnv(ctx context.Context, s *spec.Spec, p *spec.Plan) (lines, phs []string, err error) {
	lines = []string{"# written by agentyard at each start: placeholders, never a credential"}
	if h.Creds == nil || h.Swap == nil {
		return nil, nil, errors.New("this daemon has no swap proxy for an unisolated agent's credentials")
	}
	if err := h.Creds.Ensure(ctx, s, p); err != nil {
		return nil, nil, err
	}
	if s.Auth.Mode == spec.AuthReuse && h.LoginUsed != nil {
		h.LoginUsed(s.LoginName())
	}
	px, err := h.Swap(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("the swap proxy: %w", err)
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
	phs = make([]string, len(p.Credentials))
	if err := bind(px, p, phs); err != nil {
		return nil, nil, err
	}
	for i, c := range p.Credentials {
		lines = append(lines, c.Env+"="+shq(phs[i]))
	}
	return lines, phs, nil
}

// mergeInto is content's top-level keys over those of the JSON object at
// path (the harness's own state, which it writes back), the rest kept. A
// file that's missing or isn't a JSON object is replaced. deep: objects in
// both are merged likewise.
func mergeInto(path, content string, deep bool) (string, error) {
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
	mergeKeys(cur, ours, deep)
	out, err := json.MarshalIndent(cur, "", "  ")
	return string(out) + "\n", err
}

func mergeKeys(cur, ours map[string]json.RawMessage, deep bool) {
	for k, v := range ours {
		var a, b map[string]json.RawMessage
		if deep && json.Unmarshal(cur[k], &a) == nil && json.Unmarshal(v, &b) == nil && a != nil && b != nil {
			mergeKeys(a, b, true)
			if m, err := json.Marshal(a); err == nil {
				v = m
			}
		}
		cur[k] = v
	}
}

// stripLineComments drops whole lines that are // comments (the header a
// harness may write in its JSON).
func stripLineComments(b []byte) []byte {
	var out [][]byte
	for l := range bytes.SplitSeq(b, []byte("\n")) {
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
