package opencode_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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
	"slices"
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
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/testkit"
	_ "modernc.org/sqlite"
)

const (
	fakeRouterKey  = "sk-or-v1-FAKE-openrouter-key-for-the-it-0123456789"
	fakeGroq       = "gsk_FAKE-groq-key-for-the-it-0123456789"
	fakeZenAccess  = "FAKE-opencode-access-for-the-it-0123456789"
	fakeZenRefresh = "FAKE-opencode-refresh-for-the-it-0123456789"
	fakeZenOrg     = "org_it"
)

// TestITOpencodeLogins runs the real pinned OpenCode with no isolation and
// no model set in agentyard, reusing a FAKE host OpenCode with several
// logins, against a local TLS front playing every provider. It checks that:
//
//   - the agent's OpenCode is signed in to each of them, as placeholders, and
//     each one's requests have its own key swapped in;
//   - while it runs, the host's OpenCode key becomes a sign-in (the same
//     provider, another kind): its OpenCode has that one, and what it asks
//     the Console is answered, with nothing left of the sign-in before;
//   - one added on the host is there, one removed is gone;
//   - a login the user made inside the agent stays the active one, over a
//     change on the host and a restart, and goes when the user removes it;
//   - no placeholder reaches a provider, and no key or refresh token a file
//     of the agent's.
//
// AGENTYARD_IT_OPENCODE_BIN names the pinned opencode, AGENTYARD_IT_EXE a
// prebuilt agentyard; rex must be on PATH. It reads no real login.
func TestITOpencodeLogins(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_OPENCODE_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_OPENCODE_BIN names no opencode binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	const name = "smtest-ocl"
	home := testkit.ShortDir(t)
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

	// The user's own choice of model, in the project: agentyard names none.
	proj, _ := json.Marshal(map[string]any{"model": "openrouter/it/router-model", "providers": map[string]any{"openrouter": map[string]any{"models": map[string]any{
		"it/router-model": map[string]any{"cost": map[string]any{"input": 1, "output": 1}, "limit": map[string]any{"context": 100000, "output": 1000}}}}}})
	os.WriteFile(filepath.Join(ws, "opencode.json"), proj, 0o644)

	hostData := filepath.Join(home, "host-opencode", "opencode")
	os.MkdirAll(hostData, 0o700)
	host := hostStore{t, filepath.Join(hostData, "opencode.db")}
	host.make()
	host.add("zen", "opencode", "Personal", `{"type":"key","key":"`+fakeZenKey+`"}`)
	host.add("or1", "openrouter", "OpenRouter", `{"type":"key","key":"sk-or-v1-FAKE-an-older-one-0123456789"}`)
	host.add("or2", "openrouter", "OpenRouter 2", `{"type":"key","key":"`+fakeRouterKey+`"}`)
	host.add("own", "custom-llm", "Own", `{"type":"key","key":"FAKE-custom-key-0123456789"}`)
	t.Setenv(opencode.EnvLoginFile, hostData)

	mm := mockmodel.New(mockmodel.Script{Turns: []mockmodel.Turn{mockmodel.Say("pong one").On("ping-one")}, Default: mockmodel.Say("mock reply")})
	t.Cleanup(mm.Close)
	fr := newLoginFront(t, mm.URL())
	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: spec.SwapHosts(), RootCAs: fr.pool,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
		}})
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("projects:\n  %s: { path: %s, harness: opencode, isolation: none, permissions: skip }\n", name, ws)), home)
	if err != nil {
		t.Fatal(err)
	}
	rx := testkit.StartRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	srcs := map[string]creds.Source{opencode.Name: creds.Own(opencode.Adapter{}.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}
	hh := hostdrv.Harness{Creds: &creds.Projector{Home: home, Getenv: os.Getenv, Sources: srcs}, Config: &render.Renderer{Home: home},
		Swap: func(context.Context) (hostdrv.Swapper, error) { return px, nil }}
	var mu sync.Mutex
	var msgs []string
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rex.New(rex.WithServer(rx)), Audit: aud, Checkpoints: checkpoint.None{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: home, HostUser: "it",
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{}, HostLogins: creds.KnownLogins(home, srcs),
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				mu.Lock()
				msgs = append(msgs, e.Msg)
				mu.Unlock()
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
	go func() { // as the daemon does
		for ctx.Err() == nil {
			b.Refresh()
			time.Sleep(200 * time.Millisecond)
		}
	}()

	agentDB := opencode.DB(filepath.Join(home, "state", name))
	active := func() map[string]string { // provider: label and kind of its active login
		db, err := sql.Open("sqlite", "file:"+agentDB+"?mode=ro&_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		out := map[string]string{}
		rs, err := db.Query("SELECT integration_id, label, json_extract(value, '$.type'), value FROM credential WHERE active = 1")
		if err != nil {
			return out
		}
		defer rs.Close()
		for rs.Next() {
			var id, label, kind, value string
			rs.Scan(&id, &label, &kind, &value)
			out[id] = label + " " + kind
			if label == opencode.LoginLabel && !strings.Contains(value, "smph") {
				t.Errorf("%s isn't a placeholder", id)
			}
		}
		return out
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("not %s; the agent has %v\nfront:\n%s\nActivity:\n%s\nOpenCode:\n%s", what, active(), fr.log(), strings.Join(msgs, "\n"), ocLog(home, name))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	has := func(want map[string]string) func() bool {
		return func() bool { return fmt.Sprint(active()) == fmt.Sprint(want) }
	}
	up := func() {
		t.Helper()
		if err := b.Up(name); err != nil {
			t.Fatal(err)
		}
		until("idle", func() bool { l, _ := b.Live(ctx); return l[name].State == state.Idle })
	}

	// 1. Both, the active one of each; the one nobody can reuse is named.
	up()
	until("signed in to both", has(map[string]string{"opencode": "agentyard key", "openrouter": "agentyard key"}))
	mu.Lock()
	said := strings.Join(msgs, "\n")
	mu.Unlock()
	for _, want := range []string{"reusing the host OpenCode's OpenCode Zen (and Go) API key and OpenRouter API key", "not reused: custom-llm API key"} {
		if !strings.Contains(said, want) {
			t.Errorf("Activity doesn't say %q:\n%s", want, said)
		}
	}
	rd := rex.New(rex.WithServer(rx))
	id, _, _ := rd.FindSession(ctx, name)
	wins, _ := rd.Layout(ctx, id)
	blk := wins[0].Blocks[0]
	rd.Write(ctx, blk, "\x1b[200~ping-one\x1b[201~")
	time.Sleep(300 * time.Millisecond)
	rd.Write(ctx, blk, "\r")
	until("answered by OpenRouter", func() bool { return fr.saw("openrouter.ai", fakeRouterKey, "") })
	until("idle", func() bool { l, _ := b.Live(ctx); return l[name].State == state.Idle })
	if fr.saw("openrouter.ai", fakeZenKey, "") || fr.saw("opencode.ai", fakeRouterKey, "") {
		t.Errorf("one provider got the other's key:\n%s", fr.log())
	}

	// 2. The user signs in to OpenCode on the host: another kind, while the
	// agent runs. The key before ends at once.
	fr.revoke(fakeZenKey)
	host.add("zen2", "opencode", "OpenCode", fmt.Sprintf(`{"type":"oauth","methodID":"device","access":%q,"refresh":%q,"expires":%d,"metadata":{"orgID":%q,"orgName":"It"}}`,
		fakeZenAccess, fakeZenRefresh, time.Now().Add(time.Hour).UnixMilli(), fakeZenOrg))
	until("signed in anew", has(map[string]string{"opencode": "agentyard oauth", "openrouter": "agentyard key"}))
	until("answered by the Console", func() bool { return fr.saw("opencode.ai", fakeZenAccess, fakeZenOrg) })

	// 3. One removed, one added.
	host.remove("or1", "or2")
	host.add("groq", "groq", "Groq", `{"type":"key","key":"`+fakeGroq+`"}`)
	until("without OpenRouter, with Groq", has(map[string]string{"opencode": "agentyard oauth", "groq": "agentyard key"}))

	// One of them signed out inside the agent isn't put back as another comes.
	in := hostStore{t, agentDB}
	in.exec("DELETE FROM credential WHERE integration_id = 'groq'")
	host.add("ds", "deepseek", "DeepSeek", `{"type":"key","key":"sk-FAKE-deepseek-0123456789"}`)
	until("with DeepSeek, and Groq signed out", has(map[string]string{"opencode": "agentyard oauth", "deepseek": "agentyard key"}))

	// 4. The user's own login inside the agent stays, whatever happens on
	// the host, and goes with the user's word.
	in.add("mine", "groq", "Mine", `{"type":"key","key":"gsk_FAKE-the-agents-own-0123456789"}`)
	host.remove("groq")
	host.add("groq2", "groq", "Groq 2", `{"type":"key","key":"gsk_FAKE-another-groq-0123456789"}`)
	time.Sleep(5 * time.Second)
	mine := map[string]string{"deepseek": "agentyard key", "opencode": "agentyard oauth", "groq": "Mine key"}
	if !has(mine)() {
		t.Errorf("the agent's own login isn't active: %v", active())
	}
	b.Stop(name)
	until("stopped", func() bool { l, _ := b.Live(ctx); return l[name].State == state.Stopped })
	// The placeholder it had ends too, as with another home's swap proxy:
	// OpenCode asks the Console with it before the plugin has run, and that
	// refusal (SignedOut) mustn't stick.
	in.exec("UPDATE credential SET value = replace(value, 'smph', 'gone') WHERE label = ?", opencode.LoginLabel)
	n := fr.count()
	up()
	until("the agent's own login still, after a restart", has(mine))
	until("answered by the Console after a restart", func() bool { return fr.sawSince(n, "opencode.ai", fakeZenAccess, fakeZenOrg) })
	time.Sleep(3 * time.Second)
	if last := fr.last("opencode.ai"); last.status != http.StatusOK || last.token != fakeZenAccess {
		t.Errorf("the last thing the Console said is %d", last.status)
	}
	host.remove("groq2", "zen2", "zen", "ds")
	until("only the agent's own", has(map[string]string{"groq": "Mine key"}))

	b.Stop(name)
	fr.check(t)
	mu.Lock()
	t.Logf("Activity:\n%s\nfront:\n%s\nOpenCode:\n%s", strings.Join(msgs, "\n"), fr.log(), ocLog(home, name))
	mu.Unlock()
	filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, filepath.Dir(hostData)) || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		bs, _ := os.ReadFile(p)
		for _, s := range []string{fakeZenKey, fakeZenAccess, fakeZenRefresh, fakeRouterKey, fakeGroq, "FAKE-custom-key", "gsk_FAKE-another-groq"} {
			if bytes.Contains(bs, []byte(s)) && (s == fakeZenRefresh || s == "FAKE-custom-key" || !strings.HasPrefix(p, filepath.Join(home, "secrets"))) {
				t.Errorf("%s holds %.12s…", p, s)
			}
		}
		return nil
	})
}

// ocLog is what the agent's OpenCode logged of its logins.
func ocLog(home, name string) string {
	var out []string
	filepath.WalkDir(filepath.Join(home, "state", name), func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".log") {
			b, _ := os.ReadFile(p)
			for l := range strings.SplitSeq(string(b), "\n") {
				if strings.Contains(l, "provider config") || strings.Contains(l, "SignedOut") || strings.Contains(l, "plugin") && strings.Contains(l, "ERROR") {
					out = append(out, l)
				}
			}
		}
		return nil
	})
	return strings.Join(out, "\n")
}

// hostStore is a fake OpenCode's login store.
type hostStore struct {
	t    *testing.T
	path string
}

func (s hostStore) exec(q string, args ...any) {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+s.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s hostStore) make() {
	s.exec("PRAGMA journal_mode=WAL")
	s.exec("CREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)")
}

// add makes a login, its provider's active one from now on.
func (s hostStore) add(id, provider, label, value string) {
	s.t.Helper()
	now := time.Now().UnixMilli()
	s.exec("UPDATE credential SET active = NULL WHERE integration_id = ?", provider)
	s.exec("INSERT INTO credential (id, integration_id, label, value, active, time_created, time_updated) VALUES (?, ?, ?, ?, 1, ?, ?)", id, provider, label, value, now, now)
}

func (s hostStore) remove(ids ...string) {
	s.t.Helper()
	for _, id := range ids {
		s.exec("DELETE FROM credential WHERE id = ?", id)
	}
}

// loginFront plays every provider over TLS: a key that isn't one of its
// provider's gets the service's own 401.
type loginFront struct {
	addr    string
	pool    *x509.CertPool
	mu      sync.Mutex
	reqs    []loginReq
	revoked []string
}

type loginReq struct {
	host, path, token, org string
	status                 int
	leak                   bool
}

func (f *loginFront) revoke(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, token)
}

func (f *loginFront) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.reqs) }

// saw: a request to host with token (and org) was answered well.
func (f *loginFront) saw(host, token, org string) bool { return f.sawSince(0, host, token, org) }

func (f *loginFront) sawSince(n int, host, token, org string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.reqs[n:], func(r loginReq) bool {
		return r.host == host && r.token == token && r.org == org && r.status == http.StatusOK
	})
}

// last is the last request to host.
func (f *loginFront) last(host string) (last loginReq) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if r.host == host {
			last = r
		}
	}
	return last
}

func (f *loginFront) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, r := range f.reqs {
		fmt.Fprintf(&b, "%d %s%s %.18s org=%q\n", r.status, r.host, r.path, r.token, r.org)
	}
	return b.String()
}

func (f *loginFront) check(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if r.leak {
			t.Errorf("a placeholder got to %s%s", r.host, r.path)
		}
	}
}

func newLoginFront(t *testing.T, model string) *loginFront {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "it login front"}, DNSNames: spec.SwapHosts(),
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	f := &loginFront{pool: x509.NewCertPool()}
	f.pool.AddCert(cert)
	mu, _ := url.Parse(model)
	toModel := httputil.NewSingleHostReverseProxy(mu)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := loginReq{host: strings.TrimSuffix(r.Host, ":443"), path: r.URL.Path, token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			org: cmp.Or(r.Header.Get("X-Org-Id"), r.Header.Get("X-Opencode-Org-Id")), status: http.StatusOK, leak: strings.Contains(fmt.Sprint(r.Header, r.URL, string(body)), "smph")}
		good := map[string][]string{"opencode.ai": {fakeZenKey, fakeZenAccess}, "openrouter.ai": {fakeRouterKey}, "api.groq.com": {fakeGroq}}[q.host]
		f.mu.Lock()
		switch {
		case !slices.Contains(good, q.token) || slices.Contains(f.revoked, q.token):
			q.status = http.StatusUnauthorized
		case strings.HasSuffix(q.path, "/usage"):
			q.status = http.StatusForbidden // no Go plan
		case q.host == "opencode.ai" && !strings.HasSuffix(q.path, "/v2/config"):
			q.status = http.StatusNotFound
		}
		f.reqs = append(f.reqs, q)
		f.mu.Unlock()
		if q.status == http.StatusOK && strings.HasSuffix(q.path, "/chat/completions") || strings.HasSuffix(q.path, "/responses") {
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			r.URL.Path, r.Host = "/v1/"+q.path[strings.LastIndex(q.path, "/v1/")+4:], mu.Host
			toModel.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(q.status)
		switch q.status {
		case http.StatusUnauthorized:
			io.WriteString(w, `{"_tag":"Unauthorized"}`)
		default:
			io.WriteString(w, `{"config":{}}`)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.addr = srv.Listener.Addr().String()
	return f
}
