package copilot_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/wire"
)

// fakeReal is the IT's stand-in for the host's GitHub token: never a
// real credential, but treated as one (it must never reach the agent).
const fakeReal = "gho_FAKEitHOSTtokenNOTREAL0123456789"

// TestITCopilotHost runs the real pinned Copilot CLI with no isolation, on
// this machine, through the whole subscription path with fake tokens:
// the host login (a file, AGENTYARD_COPILOT_LOGIN_FILE) is projected, the
// agent holds the swap proxy's placeholder, the real swap proxy swaps the
// token in on the Copilot API host and answers api.github.com's
// copilot_internal itself, and a local TLS front plays GitHub and the
// Copilot API (it unpacks Copilot's zstd bodies and passes chat requests to
// internal/harness/mockmodel). It checks:
//
//   - start → ready (Copilot's own OSC status: sessionStart comes later);
//   - a prompt typed into the pane → working → idle, and the brief (the
//     sessionStart hook's additionalContext) in the model's request;
//   - an a2a tool call reaching the broker (a2a_list_peers);
//   - a wait=true a2a_send_task held open (the agent waiting), past
//     Copilot's default 3-minute MCP timeout when AGENTYARD_IT_COPILOT_LONG
//     is set, its result reaching the model once the task is cancelled;
//   - the placeholder in the agent's environment, the token only at the
//     front, and api.github.com reached only for copilot_internal, from
//     the host.
//
// AGENTYARD_IT_COPILOT_BIN names the copilot binary (the pinned one),
// AGENTYARD_IT_EXE a prebuilt agentyard (else it's built); rex must be on
// PATH. Never run it with a real login: it needs none.
func TestITCopilotHost(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_COPILOT_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_COPILOT_BIN names no copilot binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	const name, lead = "smtest-coph", "smtest-coph-l"
	home, err := os.MkdirTemp("", "smtc-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	// Its package unpacked once, where the agent's launch looks (UserHome).
	warm := exec.Command(bin, "--version")
	warm.Env = append(os.Environ(), "COPILOT_AUTO_UPDATE=false", "COPILOT_HOME="+filepath.Join(home, "probe"), "COPILOT_CACHE_HOME="+filepath.Join(home, copilot.HostCache))
	if out, err := warm.Output(); err != nil || !strings.Contains(string(out), copilot.Version) {
		t.Fatalf("%s is %q (%v), not the pinned %s", bin, out, err, copilot.Version)
	}
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "copilot")); err != nil {
		t.Fatal(err)
	}
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if exe == "" {
		exe = filepath.Join(home, "agentyard")
		_, here, _, _ := runtime.Caller(0)
		build := exec.Command("go", "build", "-trimpath", "-o", exe, "./cmd/agentyard")
		build.Dir = filepath.Join(filepath.Dir(here), "..", "..", "..")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build agentyard: %v\n%s", err, out)
		}
	}
	prev := spec.HostLauncher
	spec.HostLauncher = exe
	t.Cleanup(func() { spec.HostLauncher = prev })

	long := os.Getenv("AGENTYARD_IT_COPILOT_LONG") != ""
	waitFor := 20 * time.Second
	if long {
		waitFor = 200 * time.Second // past Copilot's default 180 s per-request MCP timeout
	}
	mm := mockmodel.New(mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"peer": lead, "message": "hello lead", "wait": true}).On("long-please"),
		},
		Default: mockmodel.Say("mock reply"),
	})
	t.Cleanup(mm.Close)

	// The front: GitHub and the Copilot API, over TLS, for the swap proxy
	// and the daemon's answers (both dial it whatever the host).
	fr := newFront(t, mm.URL())
	// The host login, as Copilot's own sign-in would leave it.
	login := filepath.Join(home, "host-login")
	os.WriteFile(login, []byte(fakeReal+"\n"), 0o600)
	t.Setenv(copilot.EnvLoginFile, login)
	oldLookup := copilot.LookupClient
	copilot.LookupClient = fr.client
	t.Cleanup(func() { copilot.LookupClient = oldLookup })

	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: spec.SwapHosts(), RootCAs: fr.pool,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.ServeAnswers(px, home, fr.client); err != nil {
		t.Fatal(err)
	}

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: copilot, isolation: none, permissions: skip, model: claude-sonnet-4.6, auth: { copilot: { mode: reuse } } }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, lead, ws2, name, lead, lead, name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dumpLogs(t, home) })
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	a := copilot.Adapter{}
	hh := hostdrv.Harness{
		Creds: &creds.Projector{Home: home, Getenv: os.Getenv,
			Sources: map[string]creds.Source{copilot.Name: creds.Own(a.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}},
		Swap: func(context.Context) (hostdrv.Swapper, error) { return px, nil },
	}
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: noCheckpoints{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		LaunchArgv: func(argv []string) []string {
			if os.Getenv("AGENTYARD_IT_COPILOT_DEBUG") == "" {
				return argv
			}
			i := len(argv) - 1
			for i >= 0 && argv[i] != "--" {
				i--
			}
			if i < 0 || i+1 >= len(argv) {
				return argv
			}
			return append(append(slices.Clone(argv[:i+2]), "--log-level", "debug"), argv[i+2:]...)
		},
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s %v", e.Agent, e.Step, e.Status, e.Msg, e.Detail)
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Stop(name) })

	var seen []state.State
	live := func() state.State {
		l, _ := b.Live(ctx)
		st := l[name].State
		if len(seen) == 0 || seen[len(seen)-1] != st {
			seen = append(seen, st)
		}
		return st
	}
	block := func() string {
		id, ok, err := rd.FindSession(ctx, name)
		if err != nil || !ok {
			t.Fatalf("no session: %v", err)
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				return blk
			}
		}
		t.Fatal("no block")
		return ""
	}
	screen := func() string {
		c, err := rd.Capture(ctx, block())
		if err != nil {
			return "(no capture)"
		}
		return plain(c.VT)
	}
	waitState := func(want state.State, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for live() != want {
			if time.Now().After(deadline) {
				t.Fatalf("not %s after %s (states %v); screen:\n%s\nfront:\n%s", want, d, seen, screen(), fr.log())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	typeIn := func(text string) {
		t.Helper()
		blk := block()
		if err := rd.Write(ctx, blk, "\x1b[200~"+text+"\x1b[201~"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := rd.Write(ctx, blk, "\r"); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Start → ready, by Copilot's own status.
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 120*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)
	// Copilot loads its models after its first status: a prompt typed
	// before that stays in the box.
	itWait(t, 60*time.Second, func() bool { return fr.saw(copilot.APIIndividual, "/models") || fr.saw(copilot.APIIndividual, "/meta") })
	time.Sleep(2 * time.Second)

	// 2. A typed prompt → working → idle; the brief went in with it.
	seen = nil
	typeIn("ping-one")
	waitState(state.Working, 60*time.Second)
	waitState(state.Idle, 90*time.Second)
	wctx, wcancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = mm.Wait(wctx, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-one") })
	wcancel()
	if err != nil {
		t.Fatalf("ping-one never reached the model: %v; screen:\n%s", err, screen())
	}
	t.Logf("typed prompt: states %v", seen)
	var briefed bool
	for _, r := range mm.Requests() {
		if bytes.Contains(r.Body, []byte("agentyard brief")) && bytes.Contains(r.Body, []byte("agentyard-a2a_send_task")) {
			briefed = true
		}
	}
	if !briefed {
		t.Error("no model request carries the brief (in Copilot's tool names)")
	}

	// 3. An a2a tool call reaches the broker, and its result the model.
	typeIn("peers-please")
	wctx, wcancel = context.WithTimeout(ctx, 90*time.Second)
	r, err := mm.Wait(wctx, func(r mockmodel.Request) bool { return r.Turn == 2 })
	wcancel()
	if err != nil || !strings.Contains(fmt.Sprintf("%+v", r.ToolResults), lead) {
		for _, r := range mm.Requests() {
			t.Logf("request turn %d user %.60q tools %d results %+v", r.Turn, r.UserText, len(r.Tools), r.ToolResults)
		}
		t.Fatalf("no a2a_list_peers result naming %s reached the model: %v; screen:\n%s", lead, err, screen())
	}
	waitState(state.Idle, 60*time.Second)

	// 4. A wait=true send_task stays open: the agent stays in its turn.
	seen = nil
	typeIn("long-please")
	var task string
	deadline := time.Now().Add(90 * time.Second)
	for task == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no task from Copilot (states %v); screen:\n%s", seen, screen())
		}
		raw, _ := json.Marshal(wire.TaskIDParams{})
		res, err := b.Call(ctx, name, wire.MethodGetTask, raw, nil)
		if err == nil && strings.Contains(fmt.Sprint(res), "t-") {
			task = "t-1"
		}
		live()
		time.Sleep(200 * time.Millisecond)
	}
	waitState(state.Working, 60*time.Second) // in its turn while the call is open
	end := time.Now().Add(waitFor)
	for time.Now().Before(end) {
		if st := live(); st != state.Working {
			t.Fatalf("while the call is open: %s (states %v); screen:\n%s", st, seen, screen())
		}
		time.Sleep(time.Second)
	}
	raw, _ := json.Marshal(wire.TaskIDParams{TaskID: task})
	if _, err := b.Call(ctx, name, wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatalf("cancel %s: %v", task, err)
	}
	cancelled := time.Now()
	wctx, wcancel = context.WithTimeout(ctx, 90*time.Second)
	r, err = mm.Wait(wctx, func(r mockmodel.Request) bool {
		return r.Time.After(cancelled) && r.Turn != mockmodel.TurnSide && strings.Contains(r.UserText+fmt.Sprintf("%+v", r.ToolResults), task)
	})
	wcancel()
	if err != nil {
		t.Fatalf("the long call's result never reached the model: %v (states %v); screen:\n%s", err, seen, screen())
	}
	if strings.Contains(fmt.Sprintf("%+v", r.ToolResults), "timed out") {
		t.Errorf("the call timed out in Copilot: %+v", r.ToolResults)
	}
	t.Logf("long call (%s) result: %.300s", waitFor, fmt.Sprintf("%+v", r.ToolResults))
	waitState(state.Idle, 60*time.Second)

	// 5. Credentials: the placeholder in the agent, the token only where
	// it belongs.
	sp, _ := spec.Resolve(mesh, name)
	envFile := filepath.Join(sp.StateDir(home), "")
	var ph string
	filepath.Walk(envFile, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), fakeReal) {
				t.Errorf("%s holds the host token", p)
			}
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, copilot.TokenEnv+"="); ok {
					ph = strings.Trim(v, "'")
				}
			}
		}
		return nil
	})
	if !strings.HasPrefix(ph, "gho_smph") {
		t.Errorf("the agent's %s is %q, not the swap proxy's placeholder", copilot.TokenEnv, ph)
	}
	fr.check(t, ph)
	// Copilot asked its own GitHub host (COPILOT_GH_HOST), which the
	// proxy answered from GitHub on the host: api.github.com itself is
	// never intercepted (Copilot doesn't trust the front's certificate,
	// so a request it made there wouldn't have got through).
	if !fr.saw(copilot.GitHubAPI, "/copilot_internal/user") {
		t.Errorf("GitHub was never asked for the account on the host:\n%s", fr.log())
	}
	var sawTools bool
	for _, r := range mm.Requests() {
		if slices.ContainsFunc(r.Tools, func(s string) bool { return strings.Contains(s, "a2a_send_task") }) {
			sawTools = true
		}
	}
	if !sawTools {
		t.Error("the model never saw agentyard's tools")
	}
	entries, _ := aud.Query(ctx, audit.Filter{Agent: name})
	var kinds []string
	for _, e := range entries {
		k := e.Kind
		if ev, ok := e.Detail["event"].(string); ok {
			k += ":" + ev
		}
		kinds = append(kinds, k)
	}
	t.Logf("audit: %v", kinds)
}

// front plays GitHub (api.github.com) and the Copilot API over TLS.
type front struct {
	addr   string
	pool   *x509.CertPool
	client *http.Client // reaches it whatever the host (the daemon's)
	mu     sync.Mutex
	reqs   []frontReq
}

type frontReq struct{ host, path, auth string }

func (f *front) saw(host, path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.reqs, func(r frontReq) bool { return r.host == host && r.path == path })
}

func (f *front) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, r := range f.reqs {
		a := r.auth
		if len(a) > 16 {
			a = a[:16] + "…"
		}
		fmt.Fprintf(&b, "%s %s %s\n", r.host, r.path, a)
	}
	return b.String()
}

// check: every request had the token swapped in (never the placeholder),
// and GitHub was asked only about copilot_internal.
func (f *front) check(t *testing.T, ph string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var api int
	for _, r := range f.reqs {
		if ph != "" && strings.Contains(r.auth, ph) || strings.Contains(r.auth, "smph") {
			t.Errorf("a placeholder reached %s%s", r.host, r.path)
		}
		switch r.host {
		case copilot.GitHubAPI:
			if !strings.HasPrefix(r.path, "/copilot_internal/") {
				t.Errorf("GitHub was asked for %s", r.path)
			}
		case copilot.APIIndividual:
			if r.auth == "Bearer "+fakeReal {
				api++
			}
		}
	}
	if api == 0 {
		t.Errorf("no Copilot API request had the token swapped in:\n%s", f.logLocked())
	}
}

func (f *front) logLocked() string {
	var b strings.Builder
	for _, r := range f.reqs {
		fmt.Fprintf(&b, "%s %s\n", r.host, r.path)
	}
	return b.String()
}

func newFront(t *testing.T, model string) *front {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	hosts := append([]string{copilot.GitHubAPI}, copilot.APIHosts...)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "it front"}, DNSNames: hosts,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	f := &front{pool: x509.NewCertPool()}
	f.pool.AddCert(cert)
	api := copilotAPI(model)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, frontReq{host, r.URL.Path, r.Header.Get("Authorization")})
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+fakeReal {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		js := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
		switch p := r.URL.Path; {
		case host == copilot.GitHubAPI && p == "/copilot_internal/user":
			js(account())
		case host == copilot.GitHubAPI && strings.HasSuffix(p, "/team_customizations"):
			js(map[string]any{"customizations": []any{}})
		case host == copilot.GitHubAPI:
			http.NotFound(w, r)
		default:
			api.ServeHTTP(w, r)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.addr = srv.Listener.Addr().String()
	f.client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: f.pool},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, f.addr)
		}}}
	return f
}

// copilotAPI is the Copilot API's stand-in: the mock model at model for
// chats (Copilot's zstd bodies unpacked), and its catalog.
func copilotAPI(model string) http.Handler {
	mu, _ := url.Parse(model)
	toModel := httputil.NewSingleHostReverseProxy(mu)
	dec, _ := zstd.NewReader(nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/chat/completions"):
			body, err := io.ReadAll(r.Body)
			if err == nil && r.Header.Get("Content-Encoding") == "zstd" {
				if body, err = dec.DecodeAll(body, nil); err != nil {
					http.Error(w, "bad zstd", http.StatusBadRequest)
					return
				}
				r.Header.Del("Content-Encoding")
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			r.Header.Set("Content-Length", fmt.Sprint(len(body)))
			r.Host = mu.Host
			toModel.ServeHTTP(w, r)
		case p == "/models":
			js(models())
		case p == "/meta":
			js(map[string]any{"models": models()})
		case strings.HasSuffix(p, "/enabled"):
			js(map[string]any{"enabled": false})
		default:
			http.NotFound(w, r)
		}
	})
}

// account is copilot_internal/user's answer for an individual plan (the
// fields the Copilot CLI looks at, as a spike's mock gave them).
func account() map[string]any {
	quota := func(id string, unlimited bool, n int) map[string]any {
		return map[string]any{"entitlement": n, "overage_count": 0, "overage_permitted": false, "percent_remaining": 100,
			"quota_id": id, "quota_remaining": n, "remaining": n, "unlimited": unlimited}
	}
	return map[string]any{
		"login": "fakeuser", "id": 12345, "chat_enabled": true, "copilot_plan": "individual",
		"access_type_sku": "monthly_subscriber", "analytics_tracking_id": "00000000000000000000000000000000",
		"assigned_date": "2026-01-01T00:00:00Z", "can_signup_for_limited": false,
		"organization_login_list": []any{}, "organization_list": []any{}, "is_mcp_enabled": true,
		"restricted_telemetry": false, "codex_agent_enabled": false, "token_based_billing": false,
		"endpoints": map[string]string{
			"api": "https://" + copilot.APIIndividual, "origin-tracker": "https://origin-tracker.individual.githubcopilot.com",
			"proxy": "https://proxy.individual.githubcopilot.com", "telemetry": "https://telemetry.individual.githubcopilot.com",
		},
		"quota_reset_date": "2027-01-01",
		"quota_snapshots": map[string]any{
			"chat": quota("chat", true, 0), "completions": quota("completions", true, 0), "premium_interactions": quota("premium_interactions", false, 300),
		},
	}
}

// models is the Copilot API's model catalog, one mock model.
func models() map[string]any {
	model := func(id, vendor string) map[string]any {
		return map[string]any{
			"id": id, "name": id, "object": "model", "vendor": vendor, "version": id, "preview": false,
			"model_picker_enabled": true, "is_chat_default": id == "gpt-4.1", "is_chat_fallback": false,
			"policy":              map[string]any{"state": "enabled", "terms": ""},
			"supported_endpoints": []string{"/chat/completions"},
			"capabilities": map[string]any{"family": id, "type": "chat", "object": "model_capabilities", "tokenizer": "o200k_base",
				"limits":   map[string]any{"max_context_window_tokens": 128000, "max_output_tokens": 16000, "max_prompt_tokens": 100000},
				"supports": map[string]any{"streaming": true, "tool_calls": true, "parallel_tool_calls": true, "vision": false, "structured_outputs": true}},
			"billing": map[string]any{"is_premium": false, "multiplier": 0},
		}
	}
	return map[string]any{"data": []any{model("gpt-4.1", "Azure OpenAI"), model(itModel, "Anthropic")}, "object": "list"}
}

// itModel is the model the IT agent is set to: Copilot 1.0.129 refuses
// gpt-4.1 (Model "gpt-4.1" is not available) even when the catalog has it.
const itModel = "claude-sonnet-4.6"

// dumpLogs logs the warnings and errors in Copilot's own logs under home,
// when the test failed.
func dumpLogs(t *testing.T, home string) {
	if !t.Failed() {
		return
	}
	logs, _ := filepath.Glob(filepath.Join(home, "state", "*", "*", "logs", "*.log"))
	more, _ := filepath.Glob(filepath.Join(home, "state", "*", "logs", "*.log"))
	if os.Getenv("AGENTYARD_IT_KEEP_LOGS") != "" {
		ev, _ := filepath.Glob(filepath.Join(home, "state", "*", "copilot", "session-state", "*", "events.jsonl"))
		more = append(more, ev...)
	}
	for _, l := range append(logs, more...) {
		b, _ := os.ReadFile(l)
		if keep := os.Getenv("AGENTYARD_IT_KEEP_LOGS"); keep != "" {
			os.WriteFile(filepath.Join(keep, filepath.Base(l)), b, 0o600)
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "[ERROR]") || strings.Contains(line, "[WARNING]") || strings.Contains(strings.ToLower(line), "model") {
				t.Logf("%s: %.400s", filepath.Base(l), line)
			}
		}
	}
}

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

type itRex struct{ addr string }

func startITRex(t *testing.T) itRex {
	t.Helper()
	dir, err := os.MkdirTemp("", "smtr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() }) })
	itWait(t, 10*time.Second, func() bool {
		out, _ := exec.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		return strings.Contains(string(out), "instance_id")
	})
	return itRex{addr: addr}
}

func itWait(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s", d)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// plain strips escape sequences from a VT capture, for logs.
func plain(vt string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(vt))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		rs := []rune(sc.Text())
		var out []rune
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b {
				j := i + 1
				if j < len(rs) && rs[j] == '[' {
					for j++; j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e); j++ {
					}
				} else if j < len(rs) && rs[j] == ']' {
					for ; j < len(rs) && rs[j] != 0x07; j++ {
					}
				}
				i = j
				continue
			}
			out = append(out, rs[i])
		}
		b.WriteString(strings.TrimRight(string(out), " ") + "\n")
	}
	return b.String()
}
