package opencode_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

const (
	fakeZenKey = "sk-FAKE-opencode-key-for-the-free-it-0123456789"
	freeModel  = "opencode/it-model-free-of-charge"
	paidModel  = "opencode/it-model-paid"
)

// TestITOpencodeFree runs the real pinned OpenCode as an agent is run, with
// a FAKE OpenCode key of a fake host OpenCode, through the real swap proxy
// (and, for a VM, the daemon's guest answers) to a local TLS front playing
// opencode.ai. As the service does, the front refuses the free model to a
// client whose TLS isn't OpenCode's own. It checks that, in one session:
//
//   - a paid model's request has the key swapped in, a free one's is
//     signed out, on OpenCode's own TLS, whichever comes first;
//   - neither the placeholder nor, on a free request, the key gets there;
//   - with no way past, OpenCode says agentyard's reason, and nothing went
//     to the service opened;
//   - with no login on the host, or another provider's alone, the free
//     model works all the same.
//
// AGENTYARD_IT_OPENCODE_BIN names the pinned opencode. It reads no real
// login.
func TestITOpencodeFree(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_OPENCODE_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_OPENCODE_BIN names no opencode binary (or Windows: no live test)")
	}
	type turn struct{ model, say, want string }
	mixed := []turn{{paidModel, "ping-one", "pong one"}, {freeModel, "ping-two", "pong two"}, {paidModel, "ping-three", "pong three"}}
	refused := []turn{{freeModel, "ping-two", "agentyard couldn't pass this free model's request on"}}
	for _, c := range []struct {
		name     string
		signedIn bool
		other    bool // to another provider
		// way is what the plugin gets as Input.UnopenedProxy.
		way      func(t *testing.T, px *swapproxy.Proxy, dial swapproxy.DialFunc) string
		unopened []string
		turns    []turn
	}{
		{"unisolated", true, true, nil, []string{"opencode.ai"}, mixed},
		{"vm", true, false, guestAnswers, nil, mixed},
		{"no way past", true, false, nil, nil, refused},
		{"no way past in a vm", true, false, func(t *testing.T, _ *swapproxy.Proxy, dial swapproxy.DialFunc) string {
			return guestAnswersFor(t, "another-harness", dial)
		}, []string{"opencode.ai"}, refused},
		{"no login", false, false, nil, []string{"opencode.ai"}, []turn{{freeModel, "ping-two", "pong two"}}},
		{"another provider's", false, true, nil, []string{"opencode.ai"}, []turn{{freeModel, "ping-two", "pong two"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			mm := mockmodel.New(mockmodel.Script{Turns: []mockmodel.Turn{
				mockmodel.Say("pong one").On("ping-one"), mockmodel.Say("pong two").On("ping-two"), mockmodel.Say("pong three").On("ping-three"),
			}, Default: mockmodel.Say("mock reply")})
			t.Cleanup(mm.Close)
			fr := newZenFront(t, mm.URL())
			home := t.TempDir()
			ws := filepath.Join(home, "ws")
			os.MkdirAll(ws, 0o755)
			model := func(in float64) map[string]any {
				return map[string]any{"cost": map[string]any{"input": in, "output": in}, "limit": map[string]any{"context": 100000, "output": 1000}}
			}
			proj, _ := json.Marshal(map[string]any{"providers": map[string]any{"opencode": map[string]any{"models": map[string]any{
				strings.TrimPrefix(freeModel, "opencode/"): model(0), strings.TrimPrefix(paidModel, "opencode/"): model(1)}}}})
			os.WriteFile(filepath.Join(ws, "opencode.json"), proj, 0o644)

			hostData := filepath.Join(home, "host-opencode", "opencode")
			os.MkdirAll(hostData, 0o700)
			store := hostStore{t, filepath.Join(hostData, "opencode.db")}
			if c.signedIn || c.other {
				store.make()
			}
			if c.signedIn {
				store.add("zen", "opencode", "key", `{"type":"key","key":"`+fakeZenKey+`"}`)
			}
			if c.other {
				store.add("groq", "groq", "key", `{"type":"key","key":"`+fakeGroq+`"}`)
			}
			t.Setenv(opencode.EnvLoginFile, hostData)
			dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
			}
			px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: spec.SwapHosts(), RootCAs: fr.pool, Dial: dial,
				UnopenedUser: harness.UnopenedUser, Unopened: c.unopened})
			if err != nil {
				t.Fatal(err)
			}

			mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("projects:\n  it: { path: %s, harness: opencode, isolation: none, permissions: skip, model: %s }\n", ws, freeModel)), home)
			if err != nil {
				t.Fatal(err)
			}
			s, err := spec.Resolve(mesh, "it")
			if err != nil {
				t.Fatal(err)
			}
			srcs := map[string]creds.Source{opencode.Name: creds.Own(opencode.Adapter{}.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}
			p, err := spec.PlanSpawn(s, spec.Env{Dir: home, TZ: "UTC", Isolation: spec.IsolationNone, HostExe: "/usr/bin/true", UserHome: home, HostLogins: creds.HostLoginsOf(srcs)})
			if err != nil {
				t.Fatal(err)
			}
			hh := hostdrv.Harness{Creds: &creds.Projector{Home: home, Getenv: os.Getenv, Sources: srcs}, Config: &render.Renderer{Home: home},
				Swap: func(context.Context) (hostdrv.Swapper, error) { return px, nil }}
			if err := hh.Render(t.Context(), s, p, false); err != nil {
				t.Fatal(err)
			}
			if c.way != nil {
				i := slices.IndexFunc(p.Render, func(f spec.RenderedFile) bool { return strings.HasSuffix(f.Path, ".js") })
				js, _ := os.ReadFile(p.Render[i].Path)
				const none = "const UNOPENED = \"\"\n"
				if !bytes.Contains(js, []byte(none)) {
					t.Fatal("no UNOPENED in the plugin")
				}
				os.WriteFile(p.Render[i].Path, bytes.Replace(js, []byte(none), []byte(fmt.Sprintf("const UNOPENED = %q\n", c.way(t, px, dial))), 1), 0o600)
			}

			// The launch's own environment, over nothing of this account's.
			env := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb"}
			for _, a := range p.Rex.NewWindow.Argv {
				if regexp.MustCompile(`^[A-Z][A-Z0-9_]*=`).MatchString(a) {
					env = append(env, a)
				}
			}
			ca := filepath.Join(home, "both.pem")
			swapCA, _ := os.ReadFile(px.CAFile())
			os.WriteFile(ca, append(swapCA, fr.pem...), 0o600)
			script := `export NODE_EXTRA_CA_CERTS="$1"; shift; exec "$@"`
			if p.HostEnv != "" {
				script = `set -a; . "` + p.HostEnv + `"; ` + script
			} else { // straight to the service: the front, here
				env = append(env, "HTTPS_PROXY="+plainTunnel(t, fr.addr))
			}
			if (c.signedIn || c.other) != (p.HostEnv != "") {
				t.Fatalf("env file %q, signed in %v", p.HostEnv, c.signedIn)
			}

			for i, tn := range c.turns {
				args := []string{"-c", script, "sh", ca, bin, "run", "--standalone", "--model", tn.model}
				if i > 0 {
					args = append(args, "--continue")
				}
				ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
				cmd := exec.CommandContext(ctx, "/bin/sh", append(args, tn.say)...)
				cmd.Dir, cmd.Env = ws, env
				out, err := cmd.CombinedOutput()
				cancel()
				if !strings.Contains(string(out), tn.want) {
					t.Errorf("%s on %s: %v\n%s\nfront:\n%s", tn.say, tn.model, err, out, fr.log())
				}
			}
			fr.check(t, c.signedIn)
			t.Logf("front:\n%s", fr.log())
		})
	}
}

// guestAnswers is the daemon's side of a VM's relay, at a port of its own.
func guestAnswers(t *testing.T, _ *swapproxy.Proxy, dial swapproxy.DialFunc) string {
	return guestAnswersFor(t, opencode.Name, dial)
}

func guestAnswersFor(t *testing.T, harness string, dial swapproxy.DialFunc) string {
	g := daemon.NewGuestAnswers(t.Context(), slog.New(slog.NewTextHandler(t.Output(), nil)), nil, func(string) (string, string, bool) { return harness, "", true })
	g.Unopened = func(string) []string { return spec.UnopenedHostsOf(harness) }
	g.Dial = dial
	return listen(t, func(c net.Conn) { g.Serve("vm", c) })
}

// plainTunnel is a proxy that isn't agentyard's.
func plainTunnel(t *testing.T, addr string) string {
	return listen(t, func(c net.Conn) {
		defer c.Close()
		b := make([]byte, 4096)
		if n, err := c.Read(b); err != nil || !bytes.HasPrefix(b[:n], []byte("CONNECT ")) {
			return
		}
		up, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		defer up.Close()
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		go io.Copy(up, c)
		io.Copy(c, up)
	})
}

func listen(t *testing.T, serve func(net.Conn)) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return "http://" + ln.Addr().String()
}

// zenFront plays opencode.ai over TLS, and every other host as not found.
type zenFront struct {
	addr string
	pool *x509.CertPool
	pem  []byte
	mu   sync.Mutex
	reqs []zenReq
}

type zenReq struct {
	path, model, auth string
	ours              bool // agentyard's TLS (Go's), not OpenCode's
	leak              string
}

func (f *zenFront) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, r := range f.reqs {
		fmt.Fprintf(&b, "%s model=%q auth=%.14q agentyard's TLS=%v\n", r.path, r.model, r.auth, r.ours)
	}
	return b.String()
}

func (f *zenFront) check(t *testing.T, signedIn bool) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		switch "opencode/" + r.model {
		case freeModel:
			if r.ours || r.auth != "Bearer public" {
				t.Errorf("a free model's request: agentyard's TLS %v, auth %.14q", r.ours, r.auth)
			}
		case paidModel:
			if !r.ours || r.auth != "Bearer "+fakeZenKey {
				t.Errorf("a paid model's request: agentyard's TLS %v, auth %.14q", r.ours, r.auth)
			}
		}
		if r.leak != "" {
			t.Errorf("%s: %s", r.path, r.leak)
		}
	}
}

func newZenFront(t *testing.T, model string) *zenFront {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "it zen front"}, DNSNames: []string{"opencode.ai", "models.dev"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	f := &zenFront{pool: x509.NewCertPool(), pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
	f.pool.AddCert(cert)
	mu, _ := url.Parse(model)
	toModel := httputil.NewSingleHostReverseProxy(mu)

	// Whose TLS a connection is, by its hello, as the service tells.
	hello := func(h *tls.ClientHelloInfo) string { return fmt.Sprint(h.CipherSuites, h.SupportedCurves) }
	var hellos sync.Map // remote address: hello
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, _ := hellos.Load(r.RemoteAddr)
		g, _ := hellos.Load("go")
		if r.URL.Path == "/hello" {
			hellos.Store("go", h)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if zr, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
			body, _ = io.ReadAll(zr)
			r.Header.Del("Content-Encoding")
		}
		var m struct{ Model string }
		json.Unmarshal(body, &m)
		q := zenReq{path: r.Host + r.URL.Path, model: m.Model, auth: r.Header.Get("Authorization"), ours: h == g}
		all := fmt.Sprint(r.Header, r.URL, string(body))
		if strings.Contains(all, "smph") {
			q.leak = "the placeholder got to the service"
		} else if !q.ours && strings.Contains(all, fakeZenKey) {
			q.leak = "the key came from OpenCode itself"
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, q)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case m.Model == "":
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{}`)
		case "opencode/"+m.Model == freeModel && q.ours:
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"type":"FreeUsageLimitError","message":"Free usage limit reached"}}`)
		default:
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			r.URL.Path, r.Host = strings.TrimPrefix(r.URL.Path, "/inference/openai"), mu.Host
			toModel.ServeHTTP(w, r)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			hellos.Store(h.Conn.RemoteAddr().String(), hello(h))
			return nil, nil
		}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.addr = srv.Listener.Addr().String()
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.pool, ServerName: "opencode.ai"}}}
	res, err := c.Get("https://" + f.addr + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return f
}
