package cli

import (
	"context"
	"encoding/json"
	"github.com/guptap504/agentyard/internal/testpath"
	"github.com/guptap504/agentyard/internal/update"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
)

type a2aDaemon struct{ info *control.A2AInfo }

func (a2aDaemon) Live(context.Context) (map[string]registry.Live, error) { return nil, nil }
func (d a2aDaemon) Status(context.Context) (control.Status, error) {
	return control.Status{Daemon: &control.DaemonInfo{A2A: d.info, Build: update.BuildID()}}, nil
}

func (f *fixture) addA2A(t *testing.T, section string) {
	t.Helper()
	p := filepath.Join(f.home, ".agentyard/mesh.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, []byte("\n"+section)...), 0o600); err != nil {
		t.Fatal(err)
	}
}

const a2aSection = `a2a:
  listen: 127.0.0.1:7841
  clients:
    webtool: { peers: [backend] }
    ci: { peers: [backend, frontend], token: env:CI_A2A }
`

func TestA2AStatusOff(t *testing.T) {
	f := newFixture(t)
	if code := f.run("a2a", "status"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.err)
	}
	if out := f.out.String(); !strings.HasPrefix(out, "a2a: off") || !strings.Contains(out, "listen: 127.0.0.1:7841") {
		t.Errorf("status = %s", out)
	}
	if code := f.run("a2a", "token"); code != 1 || !strings.Contains(f.err.String(), "endpoint is off") {
		t.Errorf("token while off = %d %s", code, f.err)
	}
}

func TestA2AStatusAndToken(t *testing.T) {
	f := newFixture(t)
	f.addA2A(t, a2aSection)

	// No daemon yet.
	if code := f.run("a2a", "status"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.err)
	}
	out := f.out.String()
	for _, want := range []string{
		"a2a:      127.0.0.1:7841, not serving: the daemon isn't running",
		"token:    file ~/.agentyard/secrets/a2a-token (generated); agentyard a2a token prints it",
		"clients:  http:webtool → backend",
		"          http:ci → backend, frontend (own token: env CI_A2A)",
		"limits:   per client 60 requests/min (burst 20), 256 KiB bodies, 4 streams, 10 open tasks",
		"cors:     none",
		"http://127.0.0.1:7841/agents/backend",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	// token generates the default file once, and prints only the token.
	if code := f.run("a2a", "token"); code != 0 {
		t.Fatalf("token: %d %s", code, f.err)
	}
	tok := strings.TrimSpace(f.out.String())
	if !strings.HasPrefix(tok, "agentyard-a2a-") || !strings.Contains(f.err.String(), "generated the A2A token") {
		t.Errorf("token = %q, stderr %q", tok, f.err)
	}
	fi, err := os.Stat(filepath.Join(f.home, ".agentyard/secrets/a2a-token"))
	if err != nil || (testpath.UnixModes && fi.Mode().Perm() != 0o600) {
		t.Errorf("token file %v %v", fi, err)
	}
	f.run("a2a", "token")
	if strings.TrimSpace(f.out.String()) != tok || f.err.Len() != 0 {
		t.Errorf("second token = %q (stderr %q)", f.out, f.err)
	}
	// A client's own token.
	f.env.Getenv = func(k string) string { return map[string]string{"CI_A2A": "ci-tok"}[k] }
	if code := f.run("a2a", "token", "--client", "ci"); code != 0 || strings.TrimSpace(f.out.String()) != "ci-tok" {
		t.Errorf("ci token = %d %q %s", code, f.out, f.err)
	}
	if code := f.run("a2a", "token", "--client", "webtool"); code != 0 || strings.TrimSpace(f.out.String()) != tok {
		t.Errorf("webtool shares the endpoint token: %q", f.out)
	}
	if code := f.run("a2a", "token", "--client", "nobody"); code != 1 || !strings.Contains(f.err.String(), "clients: webtool, ci") {
		t.Errorf("unknown client = %d %s", code, f.err)
	}

	// With a daemon serving it.
	f.env.Dial = func(context.Context, string) (registry.Source, error) {
		return a2aDaemon{&control.A2AInfo{Listen: "127.0.0.1:7841", URL: "http://127.0.0.1:7841", Serving: true, Clients: []string{"http:webtool", "http:ci"}}}, nil
	}
	f.run("a2a", "status")
	if out := f.out.String(); !strings.HasPrefix(out, "a2a:      serving at http://127.0.0.1:7841 (A2A 1.0, JSON-RPC)") {
		t.Errorf("serving status = %s", out)
	}
	if code := f.run("a2a", "status", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var st map[string]any
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || st["serving"] != true || st["url"] != "http://127.0.0.1:7841" || len(st["clients"].([]any)) != 2 {
		t.Errorf("json = %s (%v)", f.out, err)
	}
	if strings.Contains(f.out.String(), tok) {
		t.Error("status printed the token")
	}
	// agentyard status has its line.
	f.run("status")
	if !strings.Contains(f.out.String(), "a2a:    serving at http://127.0.0.1:7841 (clients: http:webtool, http:ci; agentyard a2a status)") {
		t.Errorf("status = %s", f.out)
	}
	if code := f.run("a2a", "nope"); code != 2 {
		t.Errorf("unknown subcommand = %d", code)
	}
}
