package opencode_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

// The fake host sign-in: a ChatGPT one, as OpenCode's own sign-in would
// leave it in its database.
const (
	fakeAccess  = "eyJFAKE-chatgpt-access-for-the-it-0123456789"
	fakeRefresh = "FAKE-chatgpt-refresh-for-the-it-0123456789"
	itModel     = "gpt-5.6-sol"
)

// TestITOpencodeReuse runs the real pinned OpenCode with no isolation,
// reusing a FAKE ChatGPT sign-in of a fake host OpenCode (its database at
// AGENTYARD_OPENCODE_LOGIN_FILE), through a real swap proxy to a local
// TLS front playing api.openai.com (and auth.openai.com, to see any
// refresh) in front of internal/harness/mockmodel. It checks:
//
//   - the agent's OpenCode is signed in by agentyard's plugin with the
//     placeholder (its own database), never the token or refresh token;
//   - the model's requests reach the front with the fake access token
//     swapped in, and the placeholder never does;
//   - a 401 from the provider: the turn fails, said as the reused login
//     refused; no refresh reaches the token endpoint (OpenCode thinks its
//     copy never expires and it has no refresh token);
//   - the host's store is unchanged byte for byte, and the refresh token
//     is in nothing under agentyard's home or the agent's state dir.
//
// AGENTYARD_IT_OPENCODE_BIN names the pinned opencode, AGENTYARD_IT_EXE a
// prebuilt agentyard (else it's built); rex must be on PATH. It reads no
// real login and must never run with one.
func TestITOpencodeReuse(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_OPENCODE_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_OPENCODE_BIN names no opencode binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	if out, err := exec.Command(bin, "--version").Output(); err != nil || strings.TrimSpace(string(out)) != "opencode v"+opencode.Version {
		t.Fatalf("%s is %q (%v), not the pinned OpenCode %s", bin, out, err, opencode.Version)
	}
	const name = "smtest-ocr"
	home, err := os.MkdirTemp("", "smor-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !t.Failed() || os.Getenv("AGENTYARD_IT_KEEP") == "" {
			os.RemoveAll(home)
		}
	})
	ws := filepath.Join(home, "ws")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "opencode")); err != nil {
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

	// The fake host OpenCode's data dir, outside agentyard's home.
	hostData := filepath.Join(home, "host-opencode", "opencode")
	os.MkdirAll(hostData, 0o700)
	hostDB := filepath.Join(hostData, "opencode.db")
	writeHostDB(t, hostDB, fmt.Sprintf(`{"type":"oauth","methodID":"chatgpt-token-sharing","refresh":%q,"access":%q,"expires":%d,"metadata":{"clientID":"app_FAKE_IT","scopes":["openid"],"email":"it@example.com"}}`,
		fakeRefresh, fakeAccess, time.Now().Add(3*time.Hour).UnixMilli()))
	hostSum := sum(t, hostDB)
	t.Setenv(opencode.EnvLoginFile, hostData)

	mm := mockmodel.New(mockmodel.Script{
		Turns:   []mockmodel.Turn{mockmodel.Say("pong one").On("ping-one")},
		Default: mockmodel.Say("mock reply"),
	})
	t.Cleanup(mm.Close)
	fr := newOCFront(t, mm.URL())
	// The swap proxy also takes auth.openai.com here, to the front: so a
	// refresh would be seen (a real one sends it to OpenAI untouched).
	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: append(spec.SwapHosts(), "auth.openai.com"), RootCAs: fr.pool,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
		}})
	if err != nil {
		t.Fatal(err)
	}

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: opencode, isolation: none, permissions: skip, model: openai/%s }
`, name, ws, itModel)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	rx := testkit.StartRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx))
	a := opencode.Adapter{}
	srcs := map[string]creds.Source{opencode.Name: creds.Own(a.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}
	hh := hostdrv.Harness{
		Creds:  &creds.Projector{Home: home, Getenv: os.Getenv, Sources: srcs},
		Config: &render.Renderer{Home: home}, // as the daemon's: its credentials are filled first, by Creds
		Swap:   func(context.Context) (hostdrv.Swapper, error) { return px, nil },
	}
	var progressMu sync.Mutex
	var msgs []string
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: checkpoint.None{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		HostLogins: creds.HostLoginsOf(srcs),
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s %v", e.Agent, e.Step, e.Status, e.Msg, e.Detail)
				progressMu.Lock()
				msgs = append(msgs, e.Msg)
				progressMu.Unlock()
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
			return err.Error()
		}
		var lines []string
		for _, l := range screen.Text(c.VT, c.Rows) {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n")
	}
	waitState := func(want state.State, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for live() != want {
			if time.Now().After(deadline) {
				t.Fatalf("not %s after %s (states %v); screen:\n%s\nfront:\n%s", want, d, seen, screen(), fr.log())
			}
			time.Sleep(50 * time.Millisecond)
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

	// 1. Start → ready, signed in with the placeholder.
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 120*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)
	progressMu.Lock()
	said := strings.Join(msgs, "\n")
	progressMu.Unlock()
	if !strings.Contains(said, "reusing the host OpenCode's ChatGPT sign-in (it@example.com)") {
		t.Errorf("activity doesn't say which login:\n%s", said)
	}
	agentDB := opencode.DB(filepath.Join(home, "state", name))
	if st, err := os.Stat(filepath.Dir(agentDB)); err != nil || !st.IsDir() {
		agentDB = findDB(t, home)
	}
	rows := credRows(t, agentDB)
	t.Logf("agent's credentials: %s", rows)
	if !strings.Contains(rows, `"label":"agentyard"`) || !strings.Contains(rows, "smph") || strings.Contains(rows, fakeAccess) || strings.Contains(rows, fakeRefresh) ||
		!strings.Contains(rows, `"methodID":"chatgpt-token-sharing"`) || !strings.Contains(rows, `"refresh":""`) {
		t.Errorf("the agent's own login isn't the placeholder sign-in: %s", rows)
	}

	// 2. A prompt: the model gets the fake access token, swapped in.
	seen = nil
	typeIn("ping-one")
	if _, err := mm.Wait(ctx, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-one") }); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 60*time.Second)
	var swapped bool
	for _, r := range mm.Requests() {
		swapped = swapped || r.Auth.Is(fakeAccess)
		if strings.Contains(r.Auth.Prefix, "smph") {
			t.Errorf("the placeholder reached the model")
		}
	}
	if !swapped {
		t.Errorf("no model request had the token swapped in:\n%s", fr.log())
	}

	// 3. The provider refuses it: the turn fails, said so; no refresh.
	fr.refuse(true)
	seen = nil
	typeIn("ping-two")
	deadline := time.Now().Add(90 * time.Second)
	for live() != state.Error && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("after a 401: states %v; screen:\n%s", seen, screen())
	entries, _ := aud.Query(ctx, audit.Filter{Agent: name})
	var refused bool
	for _, e := range entries {
		if r, _ := e.Detail["reason"].(string); strings.Contains(r, opencode.Refused) {
			refused = true
		}
	}
	if !refused {
		t.Errorf("no audit entry says the reused login was refused (states %v)", seen)
	}
	fr.refuse(false)
	if fr.saw("auth.openai.com") {
		t.Errorf("OpenCode asked the token endpoint:\n%s", fr.log())
	}
	fr.check(t)

	// 4. The host's store untouched; the refresh token nowhere of ours.
	b.Stop(name)
	if sum(t, hostDB) != hostSum {
		t.Error("the host's OpenCode database changed")
	}
	filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, filepath.Dir(hostData)) || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		bs, _ := os.ReadFile(p)
		if bytes.Contains(bs, []byte(fakeRefresh)) {
			t.Errorf("%s holds the refresh token", p)
		}
		if bytes.Contains(bs, []byte(fakeAccess)) && filepath.Base(p) != opencode.TokenFile+".openai" {
			t.Errorf("%s holds the access token", p)
		}
		return nil
	})
	t.Logf("front:\n%s", fr.log())
}

func writeHostDB(t *testing.T, path, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		"PRAGMA journal_mode=WAL",
		"CREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO credential VALUES ('cred_it', 'openai', 'ChatGPT', ?, NULL, NULL, 1, 1, 1)", value); err != nil {
		t.Fatal(err)
	}
}

func sum(t *testing.T, path string) [32]byte {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func findDB(t *testing.T, home string) string {
	var found string
	filepath.WalkDir(filepath.Join(home, "state"), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "opencode.db" {
			found = p
		}
		return nil
	})
	if found == "" {
		t.Fatal("no agent database")
	}
	return found
}

// credRows are the agent's credential rows, as JSON lines.
func credRows(t *testing.T, path string) string {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query("SELECT integration_id, label, value FROM credential")
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var id, label, value string
		rs.Scan(&id, &label, &value)
		out = append(out, fmt.Sprintf(`{"integration":%q,"label":%q,"value":%s}`, id, label, value))
	}
	return strings.Join(out, "\n")
}

// ocFront plays api.openai.com and auth.openai.com over TLS.
type ocFront struct {
	addr    string
	pool    *x509.CertPool
	mu      sync.Mutex
	reqs    []frontReq
	refused bool
}

type frontReq struct{ host, path, auth string }

func (f *ocFront) refuse(on bool) { f.mu.Lock(); f.refused = on; f.mu.Unlock() }

func (f *ocFront) saw(host string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if r.host == host {
			return true
		}
	}
	return false
}

func (f *ocFront) log() string {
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

// check: every request to the API had the token swapped in.
func (f *ocFront) check(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if strings.Contains(r.auth, "smph") || r.host == "api.openai.com" && r.auth != "Bearer "+fakeAccess {
			t.Errorf("%s%s had %.20q", r.host, r.path, r.auth)
		}
	}
}

func newOCFront(t *testing.T, model string) *ocFront {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "it front"}, DNSNames: []string{"api.openai.com", "auth.openai.com", "chatgpt.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	f := &ocFront{pool: x509.NewCertPool()}
	f.pool.AddCert(cert)
	mu, _ := url.Parse(model)
	toModel := httputil.NewSingleHostReverseProxy(mu)
	dec, _ := zstd.NewReader(nil)
	t.Cleanup(dec.Close)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, frontReq{host, r.URL.Path, r.Header.Get("Authorization")})
		refused := f.refused
		f.mu.Unlock()
		if host != "api.openai.com" || refused || r.Header.Get("Authorization") != "Bearer "+fakeAccess {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`)
			return
		}
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"models": []any{map[string]any{"slug": itModel, "visibility": "list", "supported_in_api": true}}})
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") == "zstd" {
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
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.addr = srv.Listener.Addr().String()
	return f
}
